#!/usr/bin/env bash
# Build K2ctl.app (Qt 6, universal x86_64 + arm64) on a Mac and zip it.
#
#   tools/package-macos.sh              -> dist/K2ctl-<ver>-macos.zip
#   tools/package-macos.sh --install    also replace /Applications/K2ctl.app and start it
#
# Needs (no Homebrew, no sudo):
#   Qt 6 for macOS in ~/.local/Qt/<ver>/macos (aqtinstall in ~/.local/Qt/venv, qtbase only)
#   cmake and ninja from that venv (pip install cmake ninja)
#   Xcode command line tools
# Runs at nice 19 with two compile jobs: an 8 GB Mac stays usable.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/.local/Qt/venv/bin:$PATH"
QT="${QT:-$HOME/.local/Qt/6.8.3/macos}"
VER="$(sed -n 's/^project(K2ctl VERSION \([0-9.]*\).*/\1/p' tray/CMakeLists.txt)"
B=tray/build/macos
mkdir -p "$B" dist
N="nice -n 19"

# The SDK must have a complete libc++. On this Mac the Command Line Tools' own include/c++/v1 is a
# stale leftover, so take the newest SDK that has <utility> and <locale.h> and point clang straight
# at its headers (SDK=... overrides).
if [ -z "${SDK:-}" ]; then
  for s in $(ls -d /Library/Developer/CommandLineTools/SDKs/MacOSX1*.*.sdk 2>/dev/null | sort -rV); do
    [ -f "$s/usr/include/c++/v1/utility" ] && [ -f "$s/usr/include/c++/v1/locale.h" ] && { SDK="$s"; break; }
  done
fi
[ -n "${SDK:-}" ] || { echo "no macOS SDK with libc++ headers found" >&2; exit 1; }
echo "SDK: $SDK"
configure() {
  $N cmake -S tray -B "$B" -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_PREFIX_PATH="$QT" \
    -DCMAKE_OSX_ARCHITECTURES="x86_64;arm64" -DCMAKE_OSX_DEPLOYMENT_TARGET=12.0 \
    -DCMAKE_OSX_SYSROOT="$SDK" -DCMAKE_CXX_FLAGS="-nostdinc++ -isystem $SDK/usr/include/c++/v1" >/dev/null
}

# icon: the repo's own artwork (assets/k2ctl-icon-1024.png), scaled by sips into an iconset,
# iconutil makes the .icns; the configure below picks it up (CMakeLists looks for it there).
# Rebuilt when the artwork is newer than the .icns.
ICON=assets/k2ctl-icon-1024.png
if [ ! -f "$B/K2ctl.icns" ] || [ "$ICON" -nt "$B/K2ctl.icns" ]; then
  IS="$B/K2ctl.iconset"
  rm -rf "$IS"; mkdir -p "$IS"
  for s in 16 32 128 256 512; do
    sips -z $s $s "$ICON" --out "$IS/icon_${s}x${s}.png" >/dev/null
    sips -z $((s * 2)) $((s * 2)) "$ICON" --out "$IS/icon_${s}x${s}@2x.png" >/dev/null
  done
  iconutil -c icns -o "$B/K2ctl.icns" "$IS"
fi
configure
$N cmake --build "$B" -j 2

APP="$B/K2ctl.app"
$N "$QT/bin/macdeployqt" "$APP" -always-overwrite >/dev/null
# only the plugins the app uses
rm -rf "$APP/Contents/PlugIns/sqldrivers" "$APP/Contents/PlugIns/permissions"
xattr -cr "$APP"
# Ad-hoc by default. K2CTL_SIGN_ID="<name of a code-signing identity in the login keychain>" keeps
# one signature across builds (the Keychain then stops asking again for anything K2ctl stores there).
codesign --force --deep --sign "${K2CTL_SIGN_ID:--}" "$APP"
codesign --verify --deep "$APP"
ZIP="dist/K2ctl-$VER-macos.zip"
rm -f "$ZIP"
ditto -c -k --keepParent "$APP" "$ZIP"
lipo -info "$APP/Contents/MacOS/K2ctl"
ls -la "$ZIP"

for arg in "$@"; do
  case "$arg" in
    --install)
      # quit (and stop launchd from restarting it mid-copy), replace, start again, check it runs
      AGENT="$HOME/Library/LaunchAgents/com.falcontechnix.K2ctl.plist"
      launchctl bootout "gui/$(id -u)/com.falcontechnix.K2ctl" 2>/dev/null || true
      pkill -f "/Applications/K2ctl.app/Contents/MacOS/K2ctl" 2>/dev/null || true
      for _ in 1 2 3 4 5; do pgrep -f "/Applications/K2ctl.app/Contents/MacOS/K2ctl" >/dev/null || break; sleep 1; done
      rm -rf /Applications/K2ctl.app
      ditto "$APP" /Applications/K2ctl.app
      echo "installed /Applications/K2ctl.app"
      if [ -f "$AGENT" ]; then
        launchctl bootstrap "gui/$(id -u)" "$AGENT" 2>/dev/null || open /Applications/K2ctl.app
      else
        open /Applications/K2ctl.app
      fi
      for _ in $(seq 1 20); do pgrep -f "/Applications/K2ctl.app/Contents/MacOS/K2ctl" >/dev/null && break; sleep 1; done
      if pid="$(pgrep -f "/Applications/K2ctl.app/Contents/MacOS/K2ctl" | head -1)"; then
        echo "K2ctl is running again (pid $pid)"
      else
        echo "K2ctl did not start; run: open /Applications/K2ctl.app" >&2
        exit 1
      fi ;;
  esac
done
