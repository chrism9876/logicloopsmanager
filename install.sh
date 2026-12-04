#!/bin/zsh
# Installs the logiccontentmanager LaunchDaemon.
#
#   sudo ./install.sh [-library "/path/to/Logic Pro Library.bundle"]
#
# Copies the binary and logiclibrary.tar.zst to /usr/local/logiccontentmanager/,
# installs the LaunchDaemon plist, and (re)starts the daemon.
set -euo pipefail

SRC="${0:A:h}"
INSTALL_DIR="/usr/local/logiccontentmanager"
LABEL="com.logiccontentmanager"
PLIST="/Library/LaunchDaemons/${LABEL}.plist"
LIBRARY="/Users/Shared/Logic Pro Library.bundle"

while (( $# )); do
  case "$1" in
    -library|--library) LIBRARY="$2"; shift 2 ;;
    *) print -u2 "Unknown argument: $1"; exit 2 ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  print -u2 "Run with sudo: sudo $0 $*"
  exit 1
fi

BINARY="$SRC/build/logiccontentmanager"
[[ -f "$BINARY" ]] || BINARY="$SRC/logiccontentmanager"
for f in "$BINARY" "$SRC/logiclibrary.tar.zst" "$SRC/${LABEL}.plist"; do
  if [[ ! -f "$f" ]]; then
    print -u2 "Missing $f (run ./build.sh first to build the binary)"
    exit 1
  fi
done

# Stop a running copy before replacing its files.
/bin/launchctl bootout "system/${LABEL}" 2>/dev/null || true

/bin/mkdir -p "$INSTALL_DIR"
/usr/bin/install -m 755 -o root -g wheel "$BINARY" "$INSTALL_DIR/logiccontentmanager"
/usr/bin/install -m 644 -o root -g wheel "$SRC/logiclibrary.tar.zst" "$INSTALL_DIR/logiclibrary.tar.zst"
/usr/bin/xattr -c "$INSTALL_DIR/logiccontentmanager" 2>/dev/null || true

/usr/bin/install -m 644 -o root -g wheel "$SRC/${LABEL}.plist" "$PLIST"
/usr/bin/plutil -replace ProgramArguments -json "$(/usr/bin/printf '["%s","-library","%s","-archive","%s"]' \
  "$INSTALL_DIR/logiccontentmanager" "$LIBRARY" "$INSTALL_DIR/logiclibrary.tar.zst")" "$PLIST"
/usr/bin/plutil -lint "$PLIST" >/dev/null

/bin/launchctl bootstrap system "$PLIST"
/bin/launchctl enable "system/${LABEL}"

echo "Installed ${LABEL} (library: $LIBRARY)"
echo "Log: /var/log/logiccontentmanager.log"
