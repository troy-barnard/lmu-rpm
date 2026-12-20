#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT_DIR="$(dirname "${BASH_SOURCE[0]}")"
BRIDGE_SCRIPT="$ROOT_DIR/scripts/run-moza-rpm.sh"
SETUP_SCRIPT="$ROOT_DIR/scripts/setup-moza-rpm.sh"
RESET_SCRIPT="$ROOT_DIR/scripts/reset-runtime.sh"
LOG_DIR="$ROOT_DIR/logs"
mkdir -p "$LOG_DIR"
LOG_FILE="$LOG_DIR/moza-rpm-launch.log"
STATUS_LOG_FILE="$LOG_DIR/moza-rpm-status.log"
STATUS_GUI_ERROR_LOG="$LOG_DIR/moza-rpm-status-gui.log"
STATUS_GUI_PY="$ROOT_DIR/scripts/status-gui.py"
CONTROL_FILE="$ROOT_DIR/config/moza-rpm-control.env"
mkdir -p "$(dirname "$CONTROL_FILE")"

# Load configuration from secrets.json
source "$SCRIPT_DIR/read-secrets.sh" 2>/dev/null || {
  echo "Error: Could not load secrets.json configuration." >&2
  echo "Please copy example.secrets.json to secrets.json and customize it." >&2
  exit 1
}

# Allow overrides via environment variables
APP_ID="${STEAM_APP_ID:-$STEAM_APP_ID}"
START_DELAY="${MOZA_BRIDGE_START_DELAY:-$BRIDGE_START_DELAY}"
STATUS_GUI_ENABLED="${MOZA_STATUS_GUI:-1}"
AUTO_SETUP_ON_LAUNCH="${MOZA_AUTO_SETUP:-1}"
AUTO_RESET_ON_LAUNCH="${MOZA_AUTO_RESET_ON_LAUNCH:-1}"
NO_BRIDGE="${MOZA_NO_BRIDGE:-0}"
# Game to bridge: lmu, ac or acevo. Defaults to the game matching the Steam app ID that Steam
# passes in (SteamAppId); MOZA_GAME overrides it.
case "$APP_ID" in
  244210)  DETECTED_GAME=ac ;;
  3058630) DETECTED_GAME=acevo ;;
  *)       DETECTED_GAME=lmu ;;
esac
GAME="${MOZA_GAME:-$DETECTED_GAME}"
# Match the game's Windows process only: wine command lines use backslash paths, while the
# Steam/Proton wrapper args (including this launcher's) use forward slashes and would match
# forever, preventing the exit watcher from ever seeing the game as gone.
case "$GAME" in
  ac)    GAME_PROCESS_REGEX='[\\]acs\.exe' ;;
  acevo) GAME_PROCESS_REGEX='[\\]AssettoCorsaEVO\.exe' ;;
  *)     GAME=lmu; GAME_PROCESS_REGEX='[\\](Le Mans Ultimate|LeMansUltimate)\.exe' ;;
esac
SETUP_RETRY_COUNT="${MOZA_SETUP_RETRY_COUNT:-8}"
SETUP_RETRY_DELAY="${MOZA_SETUP_RETRY_DELAY:-2}"
BRIDGE_CONNECT_TIMEOUT="${MOZA_BRIDGE_CONNECT_TIMEOUT:-45}"
BRIDGE_RESTART_ON_CONNECT_FAIL="${MOZA_BRIDGE_RESTART_ON_CONNECT_FAIL:-1}"
REQUIRE_RPM_SAMPLE="${MOZA_REQUIRE_RPM_SAMPLE:-1}"
FORCE_RPM_COLORS_ON_BOOT="${MOZA_FORCE_RPM_COLORS:-1}"
FORCE_BUTTON_COLORS_ON_BOOT="${MOZA_FORCE_BUTTON_COLORS:-0}"
MENU_FORCE_BUTTON_COLORS_ON_IDLE="${MOZA_MENU_FORCE_BUTTON_COLORS:-0}"
IDLE_LED_WRITES="${MOZA_IDLE_LED_WRITES:-0}"
ENABLE_BUTTON_COLOR_OVERRIDES="${MOZA_ENABLE_BUTTON_COLOR_OVERRIDES:-0}"
RPM_SCALE_DEFAULT="${MOZA_RPM_SCALE:-1.00}"
RPM_BRIGHTNESS_DEFAULT="${MOZA_RPM_BRIGHTNESS:-1.00}"
RPM_FILL_START_DEFAULT="${MOZA_RPM_FILL_START:-65.0}"
RPM_FILL_END_DEFAULT="${MOZA_RPM_FILL_END:-93.0}"

BRIDGE_PID=""
STATUS_GUI_PID=""
BRIDGE_LOG_OFFSET=0
BRIDGE_STATUS_OFFSET=0

status_line() {
  if [ "$#" -eq 0 ]; then
    return
  fi

  local level="INFO"
  local message
  if [ "$#" -ge 2 ]; then
    level="$1"
    shift
    message="$*"
  else
    message="$1"
  fi

  printf '[%s] [%s] %s\n' "$(date '+%H:%M:%S')" "$level" "$message" >>"$STATUS_LOG_FILE"
}

start_status_gui() {
  if [ "$STATUS_GUI_ENABLED" != "1" ]; then
    status_line "WARN" "Status window disabled (MOZA_STATUS_GUI=$STATUS_GUI_ENABLED)."
    return
  fi

  if [ -z "${DISPLAY:-}" ] && [ -z "${WAYLAND_DISPLAY:-}" ]; then
    status_line "WARN" "Status window disabled: no GUI display detected."
    return
  fi

  : >"$STATUS_GUI_ERROR_LOG"

  if command -v python3 >/dev/null 2>&1 && [ -f "$STATUS_GUI_PY" ]; then
    setsid python3 "$STATUS_GUI_PY" "$STATUS_LOG_FILE" "$CONTROL_FILE" >>"$STATUS_GUI_ERROR_LOG" 2>&1 &
  elif command -v zenity >/dev/null 2>&1; then
    # Fallback path if Python/Tk is not available.
    setsid bash -c "tail -n +1 -f '$STATUS_LOG_FILE' | zenity --title='LMU RPM Bridge Status' --text-info" >>"$STATUS_GUI_ERROR_LOG" 2>&1 &
  else
    status_line "WARN" "Status window disabled: python3/Tk and zenity unavailable."
    return
  fi

  STATUS_GUI_PID=$!

  sleep 1
  if [ -n "$STATUS_GUI_PID" ] && kill -0 "$STATUS_GUI_PID" 2>/dev/null; then
    status_line "SUCCESS" "Status window started (PID $STATUS_GUI_PID)."
  else
    status_line "ERROR" "Status window failed to start. Check moza-rpm-status-gui.log."
  fi
}

initialize_control_file() {
  if [ -f "$CONTROL_FILE" ]; then
    return
  fi

  {
    printf 'RPM_SCALE=%s\n' "$RPM_SCALE_DEFAULT"
    printf 'BRIGHTNESS=%s\n' "$RPM_BRIGHTNESS_DEFAULT"
    printf 'FILL_START_PERCENT=%s\n' "$RPM_FILL_START_DEFAULT"
    printf 'FILL_END_PERCENT=%s\n' "$RPM_FILL_END_DEFAULT"
    printf 'OVERRIDE_RPM_COLORS=%s\n' "$FORCE_RPM_COLORS_ON_BOOT"
    printf 'ENABLE_BUTTON_OVERRIDES=%s\n' "$ENABLE_BUTTON_COLOR_OVERRIDES"
    printf 'FORCE_BUTTON_COLORS=%s\n' "$FORCE_BUTTON_COLORS_ON_BOOT"
    printf 'MENU_FORCE_BUTTON_COLORS=%s\n' "$MENU_FORCE_BUTTON_COLORS_ON_IDLE"
    printf 'IDLE_LED_WRITES=%s\n' "$IDLE_LED_WRITES"
  } >"$CONTROL_FILE"
}

normalize_bool() {
  local raw="${1:-}"
  local fallback="${2:-0}"

  case "${raw,,}" in
    1|true|yes|on)
      echo "1"
      ;;
    0|false|no|off)
      echo "0"
      ;;
    *)
      echo "$fallback"
      ;;
  esac
}

load_control_file_overrides() {
  if [ ! -f "$CONTROL_FILE" ]; then
    return
  fi

  while IFS='=' read -r raw_key raw_value || [ -n "${raw_key:-}" ]; do
    local key value
    key="${raw_key#${raw_key%%[![:space:]]*}}"
    key="${key%${key##*[![:space:]]}}"
    value="${raw_value#${raw_value%%[![:space:]]*}}"
    value="${value%${value##*[![:space:]]}}"

    if [ -z "$key" ] || [[ "$key" = \#* ]]; then
      continue
    fi

    case "$key" in
      RPM_SCALE)
        RPM_SCALE_DEFAULT="$value"
        ;;
      BRIGHTNESS)
        RPM_BRIGHTNESS_DEFAULT="$value"
        ;;
      FILL_START_PERCENT)
        RPM_FILL_START_DEFAULT="$value"
        ;;
      FILL_END_PERCENT)
        RPM_FILL_END_DEFAULT="$value"
        ;;
      OVERRIDE_RPM_COLORS)
        FORCE_RPM_COLORS_ON_BOOT="$(normalize_bool "$value" "$FORCE_RPM_COLORS_ON_BOOT")"
        ;;
      ENABLE_BUTTON_OVERRIDES)
        ENABLE_BUTTON_COLOR_OVERRIDES="$(normalize_bool "$value" "$ENABLE_BUTTON_COLOR_OVERRIDES")"
        ;;
      FORCE_BUTTON_COLORS)
        FORCE_BUTTON_COLORS_ON_BOOT="$(normalize_bool "$value" "$FORCE_BUTTON_COLORS_ON_BOOT")"
        ;;
      MENU_FORCE_BUTTON_COLORS)
        MENU_FORCE_BUTTON_COLORS_ON_IDLE="$(normalize_bool "$value" "$MENU_FORCE_BUTTON_COLORS_ON_IDLE")"
        ;;
      IDLE_LED_WRITES)
        IDLE_LED_WRITES="$(normalize_bool "$value" "$IDLE_LED_WRITES")"
        ;;
    esac
  done <"$CONTROL_FILE"
}

cleanup() {
  status_line "WARN" "Cleanup triggered. Stopping helper processes."

  if [ -n "$BRIDGE_PID" ] && kill -0 "$BRIDGE_PID" 2>/dev/null; then
    # Terminate the full bridge process group so proton/wine children do not linger.
    kill -TERM -- "-$BRIDGE_PID" >/dev/null 2>&1 || true
    sleep 1
    kill -KILL -- "-$BRIDGE_PID" >/dev/null 2>&1 || true
    status_line "INFO" "Bridge process group stopped."
  fi

  # Proton/wine children can detach from the bridge process group; they would keep the
  # wineserver (and therefore Steam's "running" state) alive after LMU exits.
  pkill -TERM -f 'moza-rpm\.exe' >/dev/null 2>&1 || true
  sleep 1
  pkill -KILL -f 'moza-rpm\.exe' >/dev/null 2>&1 || true

  # The GUI was launched with setsid (separate session), so kill by pattern instead.
  pkill -f "python3.*status-gui.py" >/dev/null 2>&1 || true
}
GAME_PID=""
forward_signal() {
  if [ -n "$GAME_PID" ] && kill -0 "$GAME_PID" 2>/dev/null; then
    kill -TERM "$GAME_PID" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT
trap forward_signal INT TERM

stop_bridge_process_group() {
  if [ -n "$BRIDGE_PID" ] && kill -0 "$BRIDGE_PID" 2>/dev/null; then
    kill -TERM -- "-$BRIDGE_PID" >/dev/null 2>&1 || true
    sleep 1
    kill -KILL -- "-$BRIDGE_PID" >/dev/null 2>&1 || true
  fi
}

# Last-resort shutdown of the game's Proton prefix when helpers keep wineserver alive.
# Derives the Proton install and prefix from the Steam launch command and environment.
stop_prefix_wineserver() {
  local arg proton_bin="" wineserver_bin
  for arg in "$@"; do
    if [[ "$arg" == */proton ]]; then
      proton_bin="$arg"
    fi
  done
  [ -n "$proton_bin" ] && [ -n "${STEAM_COMPAT_DATA_PATH:-}" ] || return 0

  wineserver_bin="$(dirname "$proton_bin")/files/bin/wineserver"
  [ -x "$wineserver_bin" ] || return 0
  WINEPREFIX="$STEAM_COMPAT_DATA_PATH/pfx" "$wineserver_bin" -k >/dev/null 2>&1 || true
}

# Returns success once the LMU Windows process is visible inside the Proton prefix.
# This is the startup gate that prevents the bridge from racing the game process.
is_lmu_process_visible() {
  pgrep -f "Le Mans Ultimate\\.exe|LeMansUltimate\\.exe|start_protected_game" >/dev/null 2>&1
}

# Wait until LMU is visible, but stop after a bounded timeout so launcher startup
# does not block forever if the app never appears.
wait_for_lmu_process_visible() {
  local timeout_seconds="${1:-0}"
  local elapsed=0

  while ! is_lmu_process_visible; do
    if [ $((elapsed % 5)) -eq 0 ]; then
      status_line "DEBUG" "Still waiting for LMU process (${elapsed}s of ${timeout_seconds}s)..."
      ps aux | grep -E "steam|proton|reaper" | grep -v grep >> "$LOG_FILE" || true
    fi
    
    if [ "$timeout_seconds" -gt 0 ] && [ "$elapsed" -ge "$timeout_seconds" ]; then
      status_line "ERROR" "LMU process did not appear within ${timeout_seconds}s"
      return 1
    fi
    sleep 1
    elapsed=$((elapsed + 1))
  done

  return 0
}

# Launch the bridge in a child process after the configured delay; this keeps the
# launcher responsive while the game starts and allows us to retry cleanly when
# the shared-memory map is not ready yet.
start_bridge_process() {
  BRIDGE_LOG_OFFSET=$(wc -c <"$LOG_FILE" 2>/dev/null || echo 0)
  BRIDGE_STATUS_OFFSET=$BRIDGE_LOG_OFFSET
  # Wait for the real game process (past the Easy Anti-Cheat bootstrap) before the delay starts;
  # touching the prefix while EAC is still starting can kill the launch. The [L] bracket keeps
  # pgrep from matching this command line itself.
  setsid bash -c "for _ in \$(seq 1 300); do pgrep -f '$GAME_PROCESS_REGEX' >/dev/null && break; sleep 1; done; sleep '$START_DELAY'; ${GAME_PROTON_BIN:+PROTON_BIN='$GAME_PROTON_BIN'} MOZA_GAME='$GAME' STEAM_APP_ID='$APP_ID' MOZA_FORCE_RPM_COLORS='$FORCE_RPM_COLORS_ON_BOOT' MOZA_FORCE_BUTTON_COLORS='$FORCE_BUTTON_COLORS_ON_BOOT' MOZA_MENU_FORCE_BUTTON_COLORS='$MENU_FORCE_BUTTON_COLORS_ON_IDLE' MOZA_IDLE_LED_WRITES='$IDLE_LED_WRITES' MOZA_ENABLE_BUTTON_COLOR_OVERRIDES='$ENABLE_BUTTON_COLOR_OVERRIDES' MOZA_RPM_SCALE='$RPM_SCALE_DEFAULT' MOZA_RPM_BRIGHTNESS='$RPM_BRIGHTNESS_DEFAULT' MOZA_RPM_FILL_START='$RPM_FILL_START_DEFAULT' MOZA_RPM_FILL_END='$RPM_FILL_END_DEFAULT' MOZA_CONTROL_FILE='$CONTROL_FILE' '$BRIDGE_SCRIPT' >>'$LOG_FILE' 2>&1" &
  BRIDGE_PID=$!
  status_line "INFO" "Bridge process group started (PID $BRIDGE_PID)."
}

bridge_connected_since_start() {
  local start_byte=$((BRIDGE_LOG_OFFSET + 1))
  if [ ! -f "$LOG_FILE" ]; then
    return 1
  fi

  if [ "$REQUIRE_RPM_SAMPLE" = "1" ]; then
    tail -c +"$start_byte" "$LOG_FILE" 2>/dev/null | grep -Eq "RPM telemetry active\."
  else
    tail -c +"$start_byte" "$LOG_FILE" 2>/dev/null | grep -Eq "Connected!|Connected to .* native shared memory"
  fi
}

wait_for_bridge_connection() {
  local elapsed=0
  while [ "$elapsed" -lt "$BRIDGE_CONNECT_TIMEOUT" ]; do
    if [ -n "$BRIDGE_PID" ] && ! kill -0 "$BRIDGE_PID" 2>/dev/null; then
      status_line "ERROR" "Bridge process exited before telemetry connection."
      return 1
    fi

    if bridge_connected_since_start; then
      status_line "SUCCESS" "Bridge telemetry connection established."
      return 0
    fi

    sleep 1
    elapsed=$((elapsed + 1))
  done

  status_line "ERROR" "Bridge telemetry connection timed out after ${BRIDGE_CONNECT_TIMEOUT}s."
  return 1
}

pump_bridge_status_from_log() {
  if [ ! -f "$LOG_FILE" ]; then
    return
  fi

  local current_size
  current_size=$(wc -c <"$LOG_FILE" 2>/dev/null || echo 0)
  if [ "$current_size" -lt "$BRIDGE_STATUS_OFFSET" ]; then
    BRIDGE_STATUS_OFFSET=0
  fi
  if [ "$current_size" -eq "$BRIDGE_STATUS_OFFSET" ]; then
    return
  fi

  local start_byte=$((BRIDGE_STATUS_OFFSET + 1))
  while IFS= read -r line; do
    case "$line" in
      "RPM telemetry sample:"*)
        status_line "INFO" "$line"
        ;;
      "RPM telemetry active."*)
        status_line "SUCCESS" "$line"
        ;;
      "Brake telemetry API sample:"*)
        status_line "INFO" "$line"
        ;;
      "Brake telemetry sample:"*)
        status_line "INFO" "$line"
        ;;
      "Brake probe:"*)
        status_line "INFO" "$line"
        ;;
    esac
  done < <(tail -c +"$start_byte" "$LOG_FILE" 2>/dev/null || true)

  BRIDGE_STATUS_OFFSET=$current_size
}

main() {
  if [ "$#" -eq 0 ]; then
    echo "No LMU launch command was provided." >&2
    echo "Use this script from Steam launch options with %command%." >&2
    exit 1
  fi

  # Log the exact arguments we received for debugging
  {
    echo "=== LAUNCHER DEBUG INFO ==="
    echo "Number of arguments: $#"
    for i in $(seq 1 $#); do
      arg="${!i}"
      echo "Arg $i length=${#arg}: [$arg]"
    done
    echo "=== END DEBUG INFO ==="
  } >> "$LOG_FILE"

  # Reset the status log before any launcher activity so the user sees a clean, ordered
  # startup sequence when LMU and the bridge are launched together from Steam.
  : >"$STATUS_LOG_FILE"
  initialize_control_file
  load_control_file_overrides
  status_line "INFO" "Launcher started (APP_ID=$APP_ID, bridge delay=${START_DELAY}s)."
  status_line "INFO" "LMU launch command: $*"
  status_line "INFO" "LED config: force_rpm_colors=$FORCE_RPM_COLORS_ON_BOOT force_button_colors=$FORCE_BUTTON_COLORS_ON_BOOT menu_force_button_colors=$MENU_FORCE_BUTTON_COLORS_ON_IDLE idle_led_writes=$IDLE_LED_WRITES enable_button_color_overrides=$ENABLE_BUTTON_COLOR_OVERRIDES"
  status_line "INFO" "Control defaults: rpm_scale=$RPM_SCALE_DEFAULT brightness=$RPM_BRIGHTNESS_DEFAULT fill_start=$RPM_FILL_START_DEFAULT fill_end=$RPM_FILL_END_DEFAULT control_file=$CONTROL_FILE"

  if [ "$AUTO_RESET_ON_LAUNCH" = "1" ]; then
    status_line "INFO" "Running runtime reset preflight."
    if "$RESET_SCRIPT" >>"$LOG_FILE" 2>&1; then
      status_line "SUCCESS" "Runtime reset preflight completed."
    else
      status_line "ERROR" "Runtime reset preflight failed. Continuing launch; see moza-rpm-launch.log."
    fi
  else
    status_line "WARN" "Runtime reset preflight disabled (MOZA_AUTO_RESET_ON_LAUNCH=$AUTO_RESET_ON_LAUNCH)."
  fi

  if [ "$AUTO_SETUP_ON_LAUNCH" = "1" ]; then
    status_line "INFO" "Running COM1 preflight setup."
    setup_ok=0
    attempt=1
    while [ "$attempt" -le "$SETUP_RETRY_COUNT" ]; do
      if STEAM_APP_ID="$APP_ID" "$SETUP_SCRIPT" >>"$LOG_FILE" 2>&1; then
        setup_ok=1
        status_line "SUCCESS" "COM1 preflight setup completed (attempt $attempt/$SETUP_RETRY_COUNT)."
        break
      fi

      status_line "WARN" "COM1 preflight setup attempt $attempt/$SETUP_RETRY_COUNT failed; retrying in ${SETUP_RETRY_DELAY}s."
      attempt=$((attempt + 1))
      sleep "$SETUP_RETRY_DELAY"
    done

    if [ "$setup_ok" -ne 1 ]; then
      status_line "ERROR" "COM1 preflight setup failed after $SETUP_RETRY_COUNT attempts. Continuing launch; see moza-rpm-launch.log."
    fi
  else
    status_line "WARN" "COM1 preflight setup disabled (MOZA_AUTO_SETUP=$AUTO_SETUP_ON_LAUNCH)."
  fi

  # Start the GUI after preflight steps so reset/setup activity cannot interfere with it.
  start_status_gui

  if [ "$NO_BRIDGE" = "1" ]; then
    status_line "WARN" "Bridge disabled (MOZA_NO_BRIDGE=1); launching LMU only."
  else
    # Run the bridge with the same Proton build the game uses; a different build in the same
    # prefix can modify it and break Easy Anti-Cheat.
    GAME_PROTON_BIN=""
    for arg in "$@"; do
      if [[ "$arg" == */proton ]]; then
        GAME_PROTON_BIN="$arg"
      fi
    done
    status_line "INFO" "Bridge Proton: ${GAME_PROTON_BIN:-<from secrets.json>}"
    status_line "INFO" "Bridge launch scheduled after ${START_DELAY}s."
    start_bridge_process
  fi

  {
    echo "=== STEAM/PROTON ENV ==="
    env | grep -Ei 'steam|proton|app|compat' || true
    echo "=== END STEAM/PROTON ENV ==="
  } >>"$LOG_FILE" 2>&1

  status_line "INFO" "About to launch LMU with Steam wrapper..."
  if [ "$#" -eq 0 ]; then
    status_line "ERROR" "No LMU launch command was provided; expected Steam %command% payload."
    exit 1
  fi

  # Guard against manual debug invocations that pass a bare option instead of a real
  # executable path. Steam's real %command% starts with the wrapper executable path.
  if [[ "${1:-}" == -* ]] && [[ "${1:-}" != /* ]]; then
    status_line "ERROR" "LMU launch command does not begin with a real executable path: ${1:-<missing>}."
    exit 2
  fi

  # Run the real Steam wrapper as a child (not exec) so this launcher survives until LMU
  # exits and the EXIT trap can stop the bridge; otherwise the bridge keeps the Proton
  # wineserver alive and Steam reports the game as still running.
  "$@" >>"$LOG_FILE" 2>&1 &
  GAME_PID=$!

  # Proton's wrapper only exits once the prefix's wineserver exits, and wineserver stays
  # alive while moza-rpm.exe is running in the same prefix. So the bridge must be stopped
  # as soon as the LMU game process itself is gone, not when the wrapper exits.
  local seen_lmu=0 gone_ticks=0 grace_ticks=0
  while kill -0 "$GAME_PID" 2>/dev/null; do
    if pgrep -f "$GAME_PROCESS_REGEX" >/dev/null 2>&1; then
      if [ "$seen_lmu" -eq 0 ]; then
        status_line "INFO" "Game process detected: $(pgrep -af "$GAME_PROCESS_REGEX" | head -n 1 | cut -c1-200)"
      fi
      seen_lmu=1
      gone_ticks=0
    elif [ "$seen_lmu" -eq 1 ]; then
      gone_ticks=$((gone_ticks + 1))
    fi

    if [ "$gone_ticks" -ge 3 ]; then
      if [ "$gone_ticks" -eq 3 ]; then
        status_line "INFO" "Game process exited; stopping bridge so Proton can shut down."
        stop_bridge_process_group
        pkill -TERM -f 'moza-rpm\.exe' >/dev/null 2>&1 || true
      fi
      grace_ticks=$((grace_ticks + 1))
      if [ "$grace_ticks" -ge 15 ] && [ $((grace_ticks % 15)) -eq 0 ]; then
        status_line "WARN" "Proton still running after LMU exit; killing prefix wineserver."
        stop_prefix_wineserver "$@"
      fi
      gone_ticks=$((gone_ticks + 1))
    fi
    sleep 1
  done

  local game_status=0
  wait "$GAME_PID" || game_status=$?
  status_line "INFO" "LMU has exited (status $game_status)."
  exit "$game_status"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
