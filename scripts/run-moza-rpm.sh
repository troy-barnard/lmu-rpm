#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT_DIR="$(dirname "${BASH_SOURCE[0]}")"

# Load configuration from secrets.json
source "$SCRIPT_DIR/read-secrets.sh" 2>/dev/null || {
  echo "Error: Could not load secrets.json configuration." >&2
  exit 1
}

# Allow override via environment variable
APP_ID="${STEAM_APP_ID:-$STEAM_APP_ID}"

# MOZA_CMD selects which ./cmd/<name> program to build and run (default: the bridge).
CMD_NAME="${MOZA_CMD:-moza-rpm}"
BINARY="$ROOT_DIR/build/${CMD_NAME}.exe"

# The bridge is cross-compiled to a Windows executable so it can run inside the game's Proton prefix.
needs_rebuild() {
  local binary="$1"

  if [ ! -f "$binary" ]; then
    return 0
  fi

  if [ "$ROOT_DIR/go.mod" -nt "$binary" ] || [ "$ROOT_DIR/go.sum" -nt "$binary" ]; then
    return 0
  fi

  if find "$ROOT_DIR/cmd" "$ROOT_DIR/internal" -type f -name '*.go' -newer "$binary" | grep -q .; then
    return 0
  fi

  return 1
}

build_binary() {
  if ! command -v go >/dev/null 2>&1; then
    echo "Go toolchain not found; install it to build moza-rpm.exe." >&2
    exit 3
  fi
  mkdir -p "$ROOT_DIR/build"
  (cd "$ROOT_DIR" && GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$BINARY" "./cmd/${CMD_NAME}")
}

# Determine prefix path from Steam library paths
PREFIX=""
for steam_lib in "${STEAM_LIBRARY_PATHS_ARRAY[@]}"; do
  candidate="$steam_lib/steamapps/compatdata/${APP_ID}/pfx"
  if [ -d "$candidate" ]; then
    PREFIX="$candidate"
    break
  fi
done

resolve_proton_bin() {
  if [ -n "${PROTON_BIN:-}" ]; then
    echo "$PROTON_BIN"
    return
  fi

  local candidates=("${PROTON_INSTALL_PATHS_ARRAY[@]}")

  local candidate
  for candidate in "${candidates[@]}"; do
    if [ -x "$candidate" ]; then
      echo "$candidate"
      return
    fi
  done

  echo ""
}

resolve_wine_tools() {
  local proton_bin="$1"
  local proton_dir
  proton_dir="$(dirname "$proton_bin")"

  local wine_bin="${proton_dir}/../files/bin/wine"
  local wineserver_bin="${proton_dir}/../files/bin/wineserver"

  if [ ! -x "$wine_bin" ] || [ ! -x "$wineserver_bin" ]; then
    wine_bin="${proton_dir}/files/bin/wine"
    wineserver_bin="${proton_dir}/files/bin/wineserver"
  fi

  if [ ! -x "$wine_bin" ] || [ ! -x "$wineserver_bin" ]; then
    return 1
  fi

  printf '%s\n%s\n' "$wine_bin" "$wineserver_bin"
}

if [ -z "$PREFIX" ] || [ ! -d "$PREFIX" ]; then
  echo "Proton prefix not found for app $APP_ID" >&2
  echo "Launch Le Mans Ultimate once in Steam before running this script." >&2
  echo "Searched paths: ${STEAM_LIBRARY_PATHS}" >&2
  exit 2
fi

if needs_rebuild "$BINARY"; then
  build_binary
fi

PROTON_BIN="$(resolve_proton_bin)"
if [ ! -x "$PROTON_BIN" ]; then
  echo "Could not find a Proton runtime binary to use for launching the bridge." >&2
  echo "Set PROTON_BIN to the runtime LMU uses in Steam launch options." >&2
  exit 4
fi

if ! mapfile -t WINE_TOOLS < <(resolve_wine_tools "$PROTON_BIN"); then
  echo "Could not find matching wine/wineserver binaries for: $PROTON_BIN" >&2
  exit 5
fi
WINE_BIN="${WINE_TOOLS[0]}"
WINESERVER_BIN="${WINE_TOOLS[1]}"

PROTON_CMD="${PROTON_CMD:-run}"
if [ -n "${PROTON_BIN:-}" ] && [ "$PROTON_CMD" = run ]; then
  PROTON_CMD=runinprefix
fi

STEAM_ROOT="${STEAM_LIBRARY_PATHS_ARRAY[0]}"
# Prefer the values Steam passed to the launcher so the bridge sees the prefix exactly as the game does.
STEAM_COMPAT_DATA_PATH="${STEAM_COMPAT_DATA_PATH:-${STEAM_ROOT}/steamapps/compatdata/${APP_ID}}"
STEAM_COMPAT_CLIENT_INSTALL_PATH="${STEAM_COMPAT_CLIENT_INSTALL_PATH:-${STEAM_ROOT}/steamapps}"
STEAM_APP_ID="$APP_ID"
export STEAM_ROOT STEAM_COMPAT_DATA_PATH STEAM_COMPAT_CLIENT_INSTALL_PATH STEAM_APP_ID
export WINE="$WINE_BIN" WINESERVER="$WINESERVER_BIN"

cd "$ROOT_DIR"
WINEPREFIX="$PREFIX" "$PROTON_BIN" "$PROTON_CMD" "$BINARY"
