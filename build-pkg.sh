#!/bin/zsh
# Builds build/LogicContentManager-<version>.pkg containing:
#   /usr/local/logiccontentmanager/logiccontentmanager   (universal binary)
#   /usr/local/logiccontentmanager/logiclibrary.tar.zst
#   /Library/LaunchDaemons/com.logiccontentmanager.plist
# The package's scripts stop any running copy and (re)start the daemon.
#
#   ./build-pkg.sh [-version 1.2.0] [-sign "Developer ID Installer: Name (TEAMID)"]
set -euo pipefail
cd "${0:A:h}"

VERSION="$(date +%Y.%m.%d.%H%M)"
SIGN=""
while (( $# )); do
  case "$1" in
    -version|--version) VERSION="$2"; shift 2 ;;
    -sign|--sign) SIGN="$2"; shift 2 ;;
    *) print -u2 "Unknown argument: $1"; exit 2 ;;
  esac
done

./build.sh

ROOT="build/pkgroot"
rm -rf "$ROOT"
/usr/bin/install -d -m 755 "$ROOT/usr/local/logiccontentmanager" "$ROOT/Library/LaunchDaemons"
/usr/bin/install -m 755 build/logiccontentmanager "$ROOT/usr/local/logiccontentmanager/logiccontentmanager"
/usr/bin/install -m 644 logiclibrary.tar.zst "$ROOT/usr/local/logiccontentmanager/logiclibrary.tar.zst"
/usr/bin/install -m 644 com.logiccontentmanager.plist "$ROOT/Library/LaunchDaemons/com.logiccontentmanager.plist"
/usr/bin/plutil -lint "$ROOT/Library/LaunchDaemons/com.logiccontentmanager.plist" >/dev/null
/usr/bin/xattr -rc "$ROOT"

OUT="build/LogicContentManager-${VERSION}.pkg"
args=(--root "$ROOT" --scripts pkg/scripts --identifier com.logiccontentmanager
      --version "$VERSION" --install-location / --ownership recommended)
[[ -n "$SIGN" ]] && args+=(--sign "$SIGN")
/usr/bin/pkgbuild "${args[@]}" "$OUT"
rm -rf "$ROOT"
echo "Built $OUT"
