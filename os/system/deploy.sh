#!/bin/bash
# Copy an openk2 bundle to the K2 over SSH and run `openk2 install` there.
#   os/system/deploy.sh [options] [printer-ip]      (default: K2_IP from deploy/local.env)
# Options:
#   --bundle DIR       use this built bundle (bin/openk2, etc/openk2.init, ...) as is
#   --bundle-only DIR  only assemble a bundle into DIR on this machine, no SSH
#   --dry-run          run install on the printer with OPENK2_DRYRUN=1 (prints, changes nothing)
# Without --bundle, a bundle is assembled from os/system plus any built binaries found in
# $OPENK2_BUILD (default os/build), os/core/bin, os/screen/build and os/media/build (ARM ELF only,
# plain name or -armv7 / -linux-armv7), plus the optional Klipper includes from os/core/klipper and
# os/media/klipper (copied only; `openk2 klipper-enable` puts them in use).
# install never switches. Run `openk2 switch` on the printer yourself when ready.
# Needs root SSH on the printer. Export K2_ROOT_PW to avoid the prompts (uses sshpass).
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
# shellcheck source=/dev/null
[ -f "$REPO/deploy/local.env" ] && . "$REPO/deploy/local.env"

BUNDLE="" BUNDLE_ONLY="" DRY=0 IP=""
while [ $# -gt 0 ]; do
  case "$1" in
    --bundle) BUNDLE="$2"; shift 2 ;;
    --bundle-only) BUNDLE_ONLY="$2"; shift 2 ;;
    --dry-run) DRY=1; shift ;;
    -h|--help) sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) echo "unknown option $1" >&2; exit 2 ;;
    *) IP="$1"; shift ;;
  esac
done

# first_arm NAME DIR...: the first ARM ELF build of NAME found (plain, -armv7 or -linux-armv7).
first_arm() {
  local name="$1" d f
  shift
  for d in "$@"; do
    for f in "$d/$name-linux-armv7" "$d/$name-armv7" "$d/$name"; do
      [ -f "$f" ] || continue
      if command -v file >/dev/null 2>&1 && ! file -b "$f" | grep -q 'ELF 32-bit.*ARM'; then
        continue
      fi
      echo "$f"
      return 0
    done
  done
  return 1
}

assemble() {
  local out="$1" build="${OPENK2_BUILD:-$REPO/os/build}" name f
  mkdir -p "$out/bin" "$out/etc" "$out/klipper"
  install -m 755 "$HERE/openk2" "$out/bin/openk2"
  install -m 644 "$HERE/openk2.init" "$out/etc/openk2.init"
  install -m 644 "$HERE/openk2.conf.example" "$out/etc/openk2.conf.example"
  install -m 644 "$HERE/61-openk2-camera" "$out/etc/61-openk2-camera"
  for name in k2core k2screen k2cam; do
    if f=$(first_arm "$name" "$build" "$REPO/os/core/bin" "$REPO/os/screen/build/arm" "$REPO/os/screen/build" "$REPO/os/media/build"); then
      install -m 755 "$f" "$out/bin/$name"
      echo "  + $name from ${f#"$REPO"/}"
    fi
  done
  for f in "$REPO"/os/core/klipper/*.cfg "$REPO"/os/media/klipper/*.cfg; do
    [ -f "$f" ] || continue
    install -m 644 "$f" "$out/klipper/${f##*/}"
    echo "  + klipper/${f##*/}"
  done
  # k2screen's images: share/currency/<iso>/*.png (coins and notes) and share/brand/*.png (the
  # k2ctl icon at 32, 64 and 128 px, copies of assets/k2ctl-icon-*.png)
  for name in currency brand; do
    [ -d "$REPO/os/screen/assets/$name" ] || continue
    rm -rf "$out/share/$name"
    mkdir -p "$out/share"
    COPYFILE_DISABLE=1 cp -R "$REPO/os/screen/assets/$name" "$out/share/$name"
    find "$out/share" -name '._*' -delete
    echo "  + share/$name ($(find "$out/share/$name" -name '*.png' | wc -l | tr -d ' ') images)"
  done
  echo "built $(date '+%Y-%m-%d %H:%M:%S') from k2ctl $(git -C "$REPO" describe --always --dirty 2>/dev/null || echo unknown)" > "$out/VERSION"
}

if [ -n "$BUNDLE_ONLY" ]; then
  rm -rf "$BUNDLE_ONLY"
  echo "==> assembling bundle in $BUNDLE_ONLY"
  assemble "$BUNDLE_ONLY"
  exit 0
fi

IP="${IP:-${K2_IP:-}}"
[ -n "$IP" ] || { echo "printer IP needed: pass it, or set K2_IP in deploy/local.env" >&2; exit 2; }

if [ -z "$BUNDLE" ]; then
  BUNDLE="$(mktemp -d "${TMPDIR:-/tmp}/openk2-bundle.XXXXXX")"
  trap 'rm -rf "$BUNDLE"' EXIT
  echo "==> assembling bundle"
  assemble "$BUNDLE"
fi
if [ ! -f "$BUNDLE/bin/openk2" ] || [ ! -f "$BUNDLE/etc/openk2.init" ]; then
  echo "$BUNDLE is not an openk2 bundle" >&2
  exit 1
fi
sh -n "$BUNDLE/bin/openk2" || { echo "bin/openk2 has a syntax error" >&2; exit 1; }

SSH=(ssh -o StrictHostKeyChecking=accept-new -o ConnectTimeout=8)
SCP=(scp -O -o StrictHostKeyChecking=accept-new)
if [ -n "${K2_ROOT_PW:-}" ]; then
  SSH=(sshpass -p "$K2_ROOT_PW" "${SSH[@]}")
  SCP=(sshpass -p "$K2_ROOT_PW" "${SCP[@]}")
fi

STAGE=/tmp/openk2-bundle
echo "==> $IP: staging bundle in $STAGE"
"${SSH[@]}" "root@$IP" "rm -rf $STAGE && mkdir -p $STAGE"
# macOS: keep AppleDouble files out of the copy.
PARTS=("$BUNDLE/bin" "$BUNDLE/etc")
[ -d "$BUNDLE/klipper" ] && PARTS+=("$BUNDLE/klipper")
[ -d "$BUNDLE/share" ] && PARTS+=("$BUNDLE/share")
COPYFILE_DISABLE=1 "${SCP[@]}" -r "${PARTS[@]}" "root@$IP:$STAGE/"
[ -f "$BUNDLE/VERSION" ] && "${SCP[@]}" "$BUNDLE/VERSION" "root@$IP:$STAGE/VERSION"

echo "==> running openk2 install on the printer"
ENVP=""
[ "$DRY" = 1 ] && ENVP="OPENK2_DRYRUN=1 "
set +e
"${SSH[@]}" "root@$IP" "${ENVP}sh $STAGE/bin/openk2 install $STAGE"
rc=$?
set -e
"${SSH[@]}" "root@$IP" "rm -rf $STAGE" || true
if [ $rc -ne 0 ]; then
  echo "openk2 install failed (exit $rc). Log: ssh root@$IP 'tail -50 /mnt/UDISK/openk2/log/openk2.log'" >&2
  exit $rc
fi
[ "$DRY" = 1 ] && exit 0
"${SSH[@]}" "root@$IP" "/usr/sbin/openk2 status" || true
echo "installed. To switch: ssh root@$IP 'openk2 switch'   To go back: ssh root@$IP 'openk2 revert'"
