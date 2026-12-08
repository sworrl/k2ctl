#!/usr/bin/env bash
set -euo pipefail

# Build a Creality K2 SWUpdate A/B rootfs-only OTA image (.img) + SHA256 + manifest.json.
# Kernel, U-Boot, SPL, and env partitions are never modified.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

VERSION=""
BASE_ROOTFS=""
PULL_FROM=""
BIN_DIR=""
OUT_DIR=""
MIN_VERSION=""
RELEASE_URL_BASE="https://github.com/sworrl/k2ctl/releases/download"
MAX_ROOTFS_BYTES=314572800 # 307,200 KiB = mmcblk0p6 / mmcblk0p7 exact size

usage() {
    cat >&2 <<EOF
usage: $0 --version VER (--base-rootfs FILE | --pull-from root@HOST) --bin-dir DIR --out-dir DIR [--min-version VER] [--url-base URL]
EOF
    exit 2
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --version) VERSION="$2"; shift 2 ;;
        --base-rootfs) BASE_ROOTFS="$2"; shift 2 ;;
        --pull-from) PULL_FROM="$2"; shift 2 ;;
        --bin-dir) BIN_DIR="$2"; shift 2 ;;
        --out-dir) OUT_DIR="$2"; shift 2 ;;
        --min-version) MIN_VERSION="$2"; shift 2 ;;
        --url-base) RELEASE_URL_BASE="$2"; shift 2 ;;
        -h|--help) usage ;;
        *) echo "unknown option: $1" >&2; usage ;;
    esac
done

[[ -n "$VERSION" ]] || usage
[[ -n "$BIN_DIR" ]] || usage
[[ -n "$OUT_DIR" ]] || usage
[[ -n "$BASE_ROOTFS" || -n "$PULL_FROM" ]] || usage

for cmd in unsquashfs mksquashfs cpio sha256sum stat; do
    command -v "$cmd" >/dev/null 2>&1 || { echo "missing tool: $cmd" >&2; exit 1; }
done

mkdir -p "$OUT_DIR"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/openk2-ota-${VERSION}-XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

if [[ -n "$PULL_FROM" ]]; then
    BASE_ROOTFS="$WORK/base-rootfs.sqsh"
    ACTIVE_PART=$(ssh -o BatchMode=yes -o ConnectTimeout=5 "$PULL_FROM" "fw_printenv -n root_partition 2>/dev/null || echo rootfsA")
    ACTIVE_PART="${ACTIVE_PART//$'\r'/}"
    echo "pulling read-only base rootfs ($ACTIVE_PART) from $PULL_FROM..."
    ssh -o BatchMode=yes "$PULL_FROM" "dd if=/dev/by-name/$ACTIVE_PART bs=1M 2>/dev/null" > "$BASE_ROOTFS"
fi

[[ -f "$BASE_ROOTFS" ]] || { echo "base rootfs not found: $BASE_ROOTFS" >&2; exit 1; }

UNPACK="$WORK/squashfs-root"
echo "unpacking base rootfs..."
if command -v fakeroot >/dev/null 2>&1; then
    FR_STATE="$WORK/fakeroot.state"
    fakeroot -s "$FR_STATE" -- unsquashfs -d "$UNPACK" "$BASE_ROOTFS" >/dev/null
    RUN_FS=(fakeroot -i "$FR_STATE" -s "$FR_STATE" --)
else
    unsquashfs -no-xattrs -d "$UNPACK" "$BASE_ROOTFS" >/dev/null || true
    RUN_FS=()
fi

echo "staging OpenK2 binaries into /usr/lib/openk2/bin..."
mkdir -p "$UNPACK/usr/lib/openk2/bin" "$UNPACK/etc/init.d" "$UNPACK/usr/sbin"
for b in k2core k2cam k2ctl k2screen openk2; do
    src="$BIN_DIR/$b"
    [[ -x "$src" ]] || { echo "missing binary: $src" >&2; exit 1; }
    install -m 0755 "$src" "$UNPACK/usr/lib/openk2/bin/$b"
done

ln -sf /usr/lib/openk2/bin/openk2 "$UNPACK/usr/sbin/openk2"
install -m 0755 "$REPO_ROOT/os/system/openk2.init" "$UNPACK/etc/init.d/openk2"
install -m 0755 "$REPO_ROOT/deploy/k2ctl.init" "$UNPACK/etc/init.d/k2ctl"
printf '%s\n' "$VERSION" > "$UNPACK/etc/openk2-version"
chmod 0644 "$UNPACK/etc/openk2-version"

echo "packing squashfs rootfs (gzip, 256 KiB blocks)..."
"${RUN_FS[@]}" mksquashfs "$UNPACK" "$WORK/rootfs" -comp gzip -b 262144 -noappend -all-root >/dev/null

ROOTFS_BYTES=$(stat -c '%s' "$WORK/rootfs")
echo "packed rootfs size: $ROOTFS_BYTES bytes (limit $MAX_ROOTFS_BYTES bytes)"
if [[ "$ROOTFS_BYTES" -gt "$MAX_ROOTFS_BYTES" ]]; then
    echo "error: rootfs size $ROOTFS_BYTES exceeds partition limit $MAX_ROOTFS_BYTES" >&2
    exit 1
fi

ROOTFS_SHA256=$(sha256sum "$WORK/rootfs" | awk '{print $1}')

cat > "$WORK/sw-description" <<EOF
software =
{
	version = "$VERSION";
	description = "OpenK2 Firmware $VERSION (rootfs A/B)";
	stable : {
		now_A_next_B : {
			images : (
				{
					filename = "rootfs";
					device = "/dev/by-name/rootfsB";
					sha256 = "$ROOTFS_SHA256";
				}
			);
			bootenv : (
				{ name = "boot_partition"; value = "bootB"; },
				{ name = "root_partition"; value = "rootfsB"; },
				{ name = "swu_next"; value = "reboot"; },
				{ name = "swu_mode"; value = ""; },
				{ name = "version"; value = "$VERSION"; }
			);
		};
		now_B_next_A : {
			images : (
				{
					filename = "rootfs";
					device = "/dev/by-name/rootfsA";
					sha256 = "$ROOTFS_SHA256";
				}
			);
			bootenv : (
				{ name = "boot_partition"; value = "bootA"; },
				{ name = "root_partition"; value = "rootfsA"; },
				{ name = "swu_next"; value = "reboot"; },
				{ name = "swu_mode"; value = ""; },
				{ name = "version"; value = "$VERSION"; }
			);
		};
	};
}
EOF

IMG_NAME="openk2-${VERSION}.img"
IMG_PATH="$OUT_DIR/$IMG_NAME"
echo "creating SWUpdate image $IMG_PATH..."
(
    cd "$WORK"
    printf 'sw-description\nrootfs\n' | cpio -ov -H crc > "$IMG_PATH"
)

IMG_SHA256=$(sha256sum "$IMG_PATH" | awk '{print $1}')
IMG_BYTES=$(stat -c '%s' "$IMG_PATH")
printf '%s  %s\n' "$IMG_SHA256" "$IMG_NAME" > "$OUT_DIR/${IMG_NAME}.sha256"

PUBLISHED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
MIN_VER_JSON="null"
if [[ -n "$MIN_VERSION" ]]; then
    MIN_VER_JSON="\"$MIN_VERSION\""
fi

cat > "$OUT_DIR/manifest.json" <<EOF
{
  "version": "$VERSION",
  "img_url": "${RELEASE_URL_BASE}/v${VERSION}/${IMG_NAME}",
  "sha256": "$IMG_SHA256",
  "notes": "OpenK2 v${VERSION} Rust stack with A/B rootfs OTA.",
  "min_version": $MIN_VER_JSON,
  "published_at": "$PUBLISHED_AT",
  "size_bytes": $IMG_BYTES
}
EOF

echo "done: $IMG_PATH ($IMG_BYTES bytes, sha256=$IMG_SHA256)"
