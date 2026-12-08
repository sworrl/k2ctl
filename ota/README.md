# OpenK2 A/B OTA Image Builder

Builds rootfs-only SWUpdate `.img` packages (`openk2-<version>.img`) for the Creality K2 without modifying `uboot`, `bootA`, `bootB`, SPL, or persistent `/mnt/UDISK` data.

## Partition layout on K2

- `bootA` (`mmcblk0p4`) / `rootfsA` (`mmcblk0p6`, 300 MiB SquashFS)
- `bootB` (`mmcblk0p5`) / `rootfsB` (`mmcblk0p7`, 300 MiB SquashFS)
- `UDISK` (`mmcblk0p14`, user prints, configs, TLS certs, profiles)

## Build an OTA image

```sh
./ota/build-ota.sh \
  --version 0.2.0 \
  --pull-from root@192.168.13.215 \
  --bin-dir /path/to/armv7-unknown-linux-musleabihf/release \
  --out-dir /tmp/openk2-ota
```

Outputs:
- `openk2-<version>.img` (`cpio` CRC archive containing `sw-description` and `rootfs`)
- `openk2-<version>.img.sha256`
- `manifest.json` (ready for GitHub Releases alongside the `.img` and `.sha256`)

## Verify and apply on printer

Read-only image check (safe anytime):

```sh
swupdate -c -v -i /mnt/UDISK/openk2/ota/openk2-0.2.0.img
```

Flash inactive slot (only when printer is idle and all heaters are off):

```sh
openk2 ota apply --path /mnt/UDISK/openk2/ota/openk2-0.2.0.img --yes
```

On boot, `/etc/init.d/openk2` runs `openk2 ota verify-boot` in the background to confirm Moonraker, Klipper, `k2core`, and `k2ctl` come up cleanly; after 3 failed attempts it automatically switches U-Boot back to the previous slot and reboots.
