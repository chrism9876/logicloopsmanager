#!/bin/zsh
# Removes the logiccontentmanager LaunchDaemon and its files.
# The shared library bundle itself is left in place.
set -euo pipefail

LABEL="com.logiccontentmanager"
if [[ $EUID -ne 0 ]]; then
  print -u2 "Run with sudo: sudo $0"
  exit 1
fi

/bin/launchctl bootout "system/${LABEL}" 2>/dev/null || true
/bin/rm -f "/Library/LaunchDaemons/${LABEL}.plist"
/bin/rm -rf /usr/local/logiccontentmanager
echo "Uninstalled ${LABEL}"
