#!/bin/bash
# Debug script to see exactly what Steam is passing to the launcher.

{
  echo "===== ARGUMENTS ====="
  echo "Number of args: $#"
  for i in "$@"; do
    echo "Arg: [$i]"
  done

  echo ""
  echo "===== RELEVANT ENVIRONMENT ====="
  printenv | sort | grep -Ei 'steam|proton|compat|app|moza|wine' || true

  echo ""
  echo "===== KEY PATHS ====="
  for v in \
    STEAMROOT \
    STEAM_HOME \
    STEAM_COMPAT_DATA_PATH \
    STEAM_COMPAT_CLIENT_INSTALL_PATH \
    STEAM_APP_ID \
    PROTON_BIN \
    WINEPREFIX \
    WINE \
    WINESERVER; do
    printf '%s=%s\n' "$v" "${!v:-<unset>}"
  done

  echo ""
  echo "===== COMMAND PATHS ====="
  command -v steam || true
  command -v proton || true
  command -v wine || true
} > /tmp/steam-launcher-debug.log 2>&1

# Now call the real launcher.
set -x
/home/troy/Documents/SimRacing/lmu-rpm/scripts/launch-lmu-with-rpm.sh "$@"
