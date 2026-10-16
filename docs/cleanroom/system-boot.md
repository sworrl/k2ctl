# K2 system layer: boot, storage, updates, board firmware

Clean-room behavioral spec for the Linux system layer of the Creality K2 (model F021, board
`CR0CN200400C10`). It covers boot order, partitions, the local firmware update path, the MCU
firmware inventory and flashing rules, the hardware map as seen from software, system config, and
access. Rules for this folder are in [README.md](README.md).

Unit observed: hostname `K2-3EA5`, system version `1.1.7.0` (previous `1.1.6.7`), uptime 8 days.
All facts were observed on 2026-10-15 unless the tag says otherwise. Evidence tags are listed at the
end (E1, E2, ...). "Inferred" marks anything not seen directly.

## Contents

1. [Overview](#1-overview)
2. [Boot sequence](#2-boot-sequence)
3. [Storage and partitions](#3-storage-and-partitions)
4. [Firmware updates (local path)](#4-firmware-updates-local-path)
5. [Board firmware and MCUs](#5-board-firmware-and-mcus)
6. [Hardware map](#6-hardware-map)
7. [System configuration](#7-system-configuration)
8. [Access and security findings](#8-access-and-security-findings)
9. [Non-stock changes we made](#9-non-stock-changes-we-made)
10. [What a replacement system image must provide](#10-what-a-replacement-system-image-must-provide)
11. [Open questions](#11-open-questions)
12. [Evidence](#12-evidence)

---

## 1. Overview

| Item | Value | Evidence |
|---|---|---|
| SoC | Allwinner T113-i (`sun8iw20p1`), 2 x Cortex-A7, 512 MB DRAM | E3, E14 |
| OS | OpenWrt 21.02-SNAPSHOT on Allwinner Tina 5.0, glibc, busybox. Build tag `tina.112052.20260911` | E1 |
| Kernel | Linux 5.4.61 armv7l, SMP PREEMPT, built 2026-09-09 | E1 |
| Bootloader | U-Boot 2018.07 (Allwinner), built 2026-09-10 | E3 |
| Storage | eMMC `mmcblk0`, about 7.3 GiB, GPT, 14 partitions | E2 |
| Root | squashfs (read-only) plus ext4 overlay on `rootfs_data` | E2 |
| User data | ext4 `UDISK` at `/mnt/UDISK`, 6.1 GB, mounted `sync` | E2 |
| Init | procd (PID 1), `/etc/rc.d` S/K links, `rc.common` scripts | E4 |
| Update | swupdate 2019.11.0, A/B slots for kernel and rootfs | E8, E9 |
| Display | MIPI panel `st7701_9bit_mipi_tjc_480_800`, touch drivers `gt9xxnew_ts` and `tlsc6x` | E3, E15 |

The system has three layers that matter for a rebuild:

1. **OpenWrt base.** Stock scripts: sysfixtime, boot, system, sysctl, log, fstab, dropbear, network,
   cron, dbus, nginx, led, gpio_switch, done, sysntpd, umount.
2. **Allwinner/Tina additions.** swupdate and its scripts, adbd over USB gadget and TCP, tee-supplicant,
   `boot-play` boot animation, A/B env handling.
3. **Creality additions.** mcu_update, board_init, klipper_mcu, klipper, moonraker, device_manager,
   refresh_device_status, wipe_data, webrtc, mdns, app (the eight closed daemons), plus helper scripts
   in `/usr/bin` (`get_sn_mac.sh`, `mcu_reset.sh`, `usb_host_5v.sh`, camera power scripts) and the
   `keybox` secure-storage reader.

---

## 2. Boot sequence

### 2.1 Chain before init (E3, E9, E14)

1. Boot ROM loads boot0 and U-Boot (not inspected).
2. U-Boot reads its environment from `/dev/by-name/env` (redundant copy in `env-redund`, 128 KiB
   each, offset 0). `bootdelay=0`.
3. U-Boot reads the Android-format boot image (magic `ANDROID!`, name `sun8i_arm`) from the partition
   named by env `boot_partition` (`bootA` now) and boots it.
4. Kernel command line observed: `console=ttyS0,115200`, `loglevel=0`, `root=/dev/mmcblk0p6`
   (rootfsA), `init=/init`, `rdinit=/rdinit`, `cma=16M`, a `partitions=` list (name@device pairs),
   `snum`, `mac_addr`, `wifi_mac`, `bt_mac`, `specialstr` (values not recorded), `gpt=1`,
   `androidboot.hardware=sun8iw20p1`, `lcm_id=...`, `androidboot.dramsize=512`.
5. Inferred: U-Boot builds `root=` from env `root_partition`. The env still carries a stale
   `mmc_root=/dev/mmcblk0p5` and `bootcmd=run setargs_nand boot_normal`, which do not match the
   observed command line, so the real arg building happens in Allwinner U-Boot code.
6. procd starts, runs `/etc/inittab`: `::sysinit:/etc/init.d/rcS S boot`, shutdown runs
   `rcS K shutdown`, and `askfirst /bin/login` on `ttyS0` and `tty1`.

### 2.2 Init scripts in start order (E4, E5)

procd runs the `S` links in `/etc/rc.d` in ascending number, then by name inside one number. Scripts
with `USE_PROCD=1` register a service with procd. Several Creality scripts do their work inline in
`start_service` (mcu_update, board_init, refresh_device_status), so they block the sequence until done
(inferred from script structure). The `DEPEND=` lines are Tina metadata. Whether procd enforces them
is an open question. The order below is the S-number order, which is what was observed to work.

| Order | Script | What it does | Declared DEPEND | Stock? |
|---|---|---|---|---|
| S00 | sysfixtime | Sets system clock from `/dev/rtc0`. If that fails, sets the clock to the newest mtime found under `/etc`. Stop: writes clock back to RTC. | none | OpenWrt |
| S01 | play | Runs `/sbin/boot-play boot`: plays `/usr/res/boot-play/boot.mp3` via `/sbin/music-play` and draws a boot animation on `/dev/fb0` until `/tmp/load_done` exists. Skipped when `pcba_test=1`. Stop plays poweroff. | none | Tina/Creality |
| S10 | boot | Creates `/var` dirs and `/tmp/resolv.conf`. Mounts debugfs, bpffs, pstore. Builds `/dev/by-name/*` symlinks from the `partitions=` kernel arg. Checks factory flag `stress_test` (if 1: clears it and creates `/tmp/.stress_test`). Runs `kmodloader`, `wifi detect`, `config_generate`, applies `/etc/uci-defaults`, `reload_config`. Creates `/dev/root`. Has a dual "app" partition mount routine with env `appAB_now/appAB_next/applimit/appcount`, unused here because there is no `app` partition. | none | OpenWrt + Tina |
| S10 | hostname | If `/etc/hostname` equals the ROM copy, sets hostname to `<model-name>-<last 4 hex of wifi MAC>`. Model map: CR-K1 to K1, CR-K1 Max to K1Max, F008 to K2Plus, F012 to K2Pro, F021 to K2, F025 to M300, GS-04 to GS04, Z2 to Z2. Writes `/etc/hostname` and UCI. Otherwise syncs UCI to `/etc/hostname`. | system | Creality |
| S10 | system | Applies UCI `system`: hostname, timezone (`/tmp/TZ` or `/tmp/localtime` from zonename), `hwclock --systz`. | boot | OpenWrt |
| S11 | sysctl | Applies `/etc/sysctl.d/*.conf` and `/etc/sysctl.conf`. The memory-based defaults block is disabled. | none | OpenWrt (edited) |
| S12 | log | Starts `logd -S 64` (64 KiB ring) and `logread -f -F /var/log/messages -S 512`. Remote syslog only if UCI sets `log_ip` (not set). | none | OpenWrt |
| S13 | fstab | `block mount` per UCI fstab. Mounts `/overlay` and `/mnt/UDISK`, and SD card or USB disk if present. | boot | OpenWrt |
| S13 | mcu_update | Probes and, when needed, flashes the MCU boards. Writes `/tmp/mcu_update.log` and `/tmp/.mcu_version`. Full rules in section 5. Took about 18 s on the observed boot, most of it the RS-485 bus scan. | boot | Creality |
| S15 | device_manager | Starts `/usr/bin/device_manager`: ubus objects `udisk`, `camera`, `laser`, `ethernet`, `usb_keyboard`, `usb_rfid`. Also the trigger for factory reset (sends `all` to `/var/run/wipe.sock`) and factory test flags. | fstab | Creality |
| S16 | refresh_device_status | One-shot. Pushes current state to device_manager over ubus: USB disk mounted at `/mnt/exUDISK`, laser module at `/dev/serial/by-id/creality-laser` (unless `/tmp/.laser_updating`), and camera online if the timelapse PID in `/var/run/main_timelapse.pid` is alive. | device_manager | Creality |
| S19 | dropbear | SSH server, port 22, from UCI `dropbear`. Generates missing host keys (ed25519, ecdsa, rsa) in `/etc/dropbear`. | fstab, mcu_update | OpenWrt |
| S20 | board_init | Runs `usb_host_5v.sh enable` and `mcu_reset.sh enable` (GPIO setup, section 6.2). Stop disables both, which powers off the MCU rail and USB ports. | device_manager | Creality |
| S20 | network | Starts `netifd`. | boot | OpenWrt |
| S50 | cron | Starts `crond` only if `/etc/crontabs/` is non-empty. It is empty, so crond does not run. | none | OpenWrt |
| S50 | tee-supplicant | Starts `/usr/sbin/tee-supplicant`. Not running on this unit (no `/dev/tee*`, see 6.6). | fstab | Tina |
| S54 | klipper_mcu | Starts `klipper_mcu -r` (Klipper Linux host MCU, realtime). Creates `/tmp/klipper_host_mcu` (symlink to a pty). Skipped if `/tmp/.stress_test` or `pcba_test=1`. | fstab, mcu_update | Creality build of Klipper |
| S55 | klipper | Restarts klipper_mcu if running. Creates `/mnt/UDISK/printer_data/{config,logs,gcodes}`. Syncs stock config and gcodes (section 3.4). Starts `taskset 0x2 klippy.py printer.cfg -l klippy.log -a /tmp/klippy_uds` with `HOME=/mnt/UDISK`, pidfile `/var/run/klippy.pid`. Then `klipper_watcher.sh` waits up to 30 s for the pidfile and sets klippy `oom_score_adj` to -500. Factory test mode: touches `/tmp/creality/factory_test` and does not start. | fstab, mcu_update | Creality |
| S56 | moonraker | Starts Moonraker (`/usr/share/moonraker-env/bin/python moonraker.py -c /usr/share/moonraker/moonraker.conf -l /mnt/UDISK/printer_data/logs/moonraker.log`), `HOME=/mnt/UDISK`. Skipped if `pcba_test=1`. | fstab, mcu_update | Open source, Creality config |
| S60 | dbus | System dbus daemon. | none | OpenWrt |
| S80 | adbd | Sets up a USB gadget (configfs, FunctionFS `adb`) and starts `/bin/adbd -D` with OOM adj -17. Also listens on TCP `0.0.0.0:5037` (section 8). | none | Tina |
| S80 | nginx | Starts nginx with `/etc/nginx/nginx.conf` (UCI mode off). Serves Fluidd on port 4408 and proxies Moonraker. | none | OpenWrt + Creality config |
| S94 | gpio_switch | Applies UCI `gpio_switch` sections. There are none, so it does nothing. | none | OpenWrt |
| S95 | done | `mount_root done`, deletes `/sysupgrade.tgz`, runs `/etc/rc.local` (empty), sets diag LED state "done". | fstab, nativepower, mtp, adbd | OpenWrt |
| S96 | led | Applies UCI `led` sections. There are none. Only `sys-led` exists. | none | OpenWrt |
| S96 | wipe_data | Starts `/usr/bin/wipe_data` in the background. It listens on unix socket `/var/run/wipe.sock` and performs factory reset on request (section 3.5). | none | Creality |
| S97 | webrtc | Reads the device id from `get_sn_mac.sh sn` (exits if it is all zeros). Reads `user_info.deploy_setting` from `/mnt/UDISK/creality/userdata/config/system_config.json` and maps it to a server index (0 to 0, 1 to 1, 2 to 2, 3 to 3, 4 to 4, 5 to 0, 6 to 5, else 0). Env `SERVER_NUM` overrides. Starts `/usr/bin/webrtc <device-id> <index>`. Observed index: 2. | fstab | Creality |
| S98 | sysntpd | busybox `ntpd -n -N` with servers from UCI (section 7.2). | none | OpenWrt |
| S99 | app | Creates frontend download dirs and symlinks under `/usr/share/frontend/downloads`. Starts, each as its own procd instance with `HOME=/root`: master-server, audio-server, wifi-server, app-server, display-server, upgrade-server, web-server, Monitor (all `/usr/bin`). Stress-test mode runs `factory_stress_test.sh` instead. Stop is `killall -9` of each. | fstab, mcu_update | Creality |
| S99 | k2ctl | Ours. See section 9. | none | Not stock |
| S99 | mdns | `/usr/bin/mdns --service _Creality-<device-id>._udp.local --port 5353 --hostname <hostname>`. | fstab | Creality |
| S99 | S99swupdate_autorun | Runs `/sbin/swupdate_cmd.sh` with no arguments. Does nothing unless env `swu_mode` is set (section 4). | done | Tina |

Processes not started by any init script: `cam_app`, `webrtc_local`, `log_main`, `wpa_supplicant`,
`udhcpc`. Inferred: cam_app and webrtc_local come from the USB camera hotplug path
(`/etc/hotplug.d/usb/60-v4l` calls `/usr/bin/auto_uvc.sh`), wpa_supplicant and udhcpc from
wifi-server, log_main from one of the app daemons. (E6, E16)

### 2.3 Shutdown order (E4)

K links run in ascending number at shutdown: K01 app, K10 gpio_switch, K10 k2ctl, K50 dropbear,
K89 log, K90 device_manager, mcu_update, mdns, network, sysfixtime (writes RTC), umount (sync and
`umount -a`), K95 board_init (MCU power off, USB power off), K97 webrtc, K98 boot, play (poweroff
sound), K99 adbd.

### 2.4 Mode flags that change boot (E5, E11)

| Flag | Source | Effect |
|---|---|---|
| `pcba_test=1` | keybox item `pcba_test` | No boot sound, no klipper_mcu, no moonraker. Klipper config replaced by `factory_printer.cfg`. `/tmp/creality/factory_test` created. |
| `stress_test=1` | keybox item `stress_test` | Cleared at boot and `/tmp/.stress_test` created. Klipper and klipper_mcu skipped. app runs `factory_stress_test.sh` and touches `/tmp/load_done`. |
| `structure_version` | keybox item `struct_ver` | Picks config dir variant and RS-485 baud (F008 only). |
| `model`, `board` | keybox items | Select firmware dir, Klipper config dir, gcode dir, hostname prefix. |

`get_sn_mac.sh <sn|mac|model|board|pcba_test|machine_sn|structure_version|stress_test>` is the single
accessor. It calls `/usr/bin/keybox -r <item>`. Serial must be 14 hex chars, else it returns
`00000000000000`. MAC must be 12 hex chars, else it falls back to `/mnt/UDISK/macaddr.txt`, else a
random MAC with prefix `d03110`. (E11)

---

## 3. Storage and partitions

### 3.1 Partition table (E2, E13)

eMMC `mmcblk0`, 7,636,800 KiB. Names come from the `partitions=` kernel arg, linked at boot into
`/dev/by-name`.

| # | Name | Size | Content (from first 64 bytes or mount) | Written by OTA? |
|---|---|---|---|---|
| p1 | boot-resource | 8 MiB | FAT16 volume (boot logo and resources, inferred) | No |
| p2 | env | 1 MiB | U-Boot env (CRC + `key=value\0` list), 128 KiB used | Variables only |
| p3 | env-redund | 1 MiB | Redundant U-Boot env | Variables only |
| p4 | bootA | 16 MiB | Android boot image (`ANDROID!`), kernel + ramdisk | Yes, when target is A |
| p5 | bootB | 16 MiB | Android boot image | Yes, when target is B |
| p6 | rootfsA | 300 MiB | squashfs (`hsqs`), current root | Yes, when target is A |
| p7 | rootfsB | 300 MiB | squashfs, previous system (1.1.6.7, inferred from env `old_version`) | Yes, when target is B |
| p8 | dsp0 | 1 MiB | 32-bit ELF, machine 0x5e (Xtensa, the HiFi4 DSP). Remoteproc `dsp_rproc` reports offline. | No |
| p9 | private | 16 MiB | Not read. Inferred: factory data (secure storage for keybox items). | No |
| p10 | rootfs_data | 256 MiB | ext4, mounted at `/overlay` (upper dir of `/`) | No |
| p11 | rvA | 32 MiB | 64-bit ELF, machine 0xf3 (RISC-V). Inferred: firmware for the T113-i C906 core. | No (not in sw-description) |
| p12 | rvB | 32 MiB | Same header as rvA | No |
| p13 | rv_data | 64 MiB | First 64 bytes zero | No |
| p14 | UDISK | 6.2 GiB | ext4, mounted `/mnt/UDISK` with `rw,sync` | No |

`/dev/by-name/boot`, `boot-res` and `app` do not exist on this unit, so the UCI fstab entries for
`/boot` and `/boot-res` never mount. (E2, E15)

### 3.2 Mounts (E2)

| Mount | Device | Type | Notes |
|---|---|---|---|
| `/rom` | rootfsA | squashfs ro | 137 MB, 100% full |
| `/overlay` | rootfs_data | ext4 rw | 3.9 MB used of 240 MB |
| `/` | overlayfs | lower `/rom`, upper `/overlay/upper` | |
| `/tmp` | tmpfs | 244 MB | volatile, holds MCU logs and sockets |
| `/dev` | tmpfs 512K | | |
| `/mnt/UDISK` | UDISK | ext4 `rw,sync` | 2.4 GB used |
| `/dev/usb-ffs/adb` | functionfs | | ADB gadget |
| `/mnt/SDCARD` | mmcblk1 or mmcblk1p1 | auto | Configured, no card present |
| `/mnt/exUDISK` | sda or sda1 | auto | Configured, USB stick |

### 3.3 What lives where (E2, E7, E15)

| Path | Partition | Contents |
|---|---|---|
| `/usr/share/klipper` | rootfs | Klipper host, stock configs per model, MCU firmware in `fw/` |
| `/usr/share/moonraker`, `moonraker-env`, `klippy-env` | rootfs | Moonraker and Python venvs |
| `/etc/config`, `/etc/dropbear`, `/root/.ssh` | overlay | UCI, SSH host keys, authorized keys |
| `/mnt/UDISK/printer_data/{config,logs,gcodes}` | UDISK | Klipper config, klippy and moonraker logs, gcode files |
| `/mnt/UDISK/creality/userdata/{config,log,delay_image}` | UDISK | Creality daemon config (`system_config.json`), daemon logs, timelapse |
| `/mnt/UDISK/creality/upgrade/` | UDISK | Downloaded OTA images (mode 0700) |
| `/mnt/UDISK/creality/local_gcode/humbnail` | UDISK | Thumbnails |
| `/mnt/UDISK/swupdate.log` | UDISK | Last swupdate run |
| `/mnt/UDISK/{ai_image,ai_upload,layers_image,timelapse}` | UDISK | Camera and AI data |
| `/mnt/UDISK/machine_production_info` | UDISK | Factory data, kept by factory reset |
| `/mnt/UDISK/k2ctl` | UDISK | Ours |

### 3.4 What survives a firmware update (E8, E9, E10, E17)

The OTA writes only `boot<X>`, `rootfs<X>` and the U-Boot image. Everything else stays.

| Area | After OTA | Notes |
|---|---|---|
| UDISK | Kept | Includes printer_data, logs, upgrade images |
| Overlay (`rootfs_data`) | Kept | Observed: overlay files dated 2026-09-09/10 still active after the 2026-09-25 OTA to 1.1.7.0. Any file in the overlay keeps shadowing the new ROM file of the same path. |
| U-Boot env | Kept, except variables the update sets | |
| private, rv*, dsp0, boot-resource | Not touched | |
| U-Boot itself | Rewritten every OTA | Single copy, not A/B |

Klipper config folder. This is not done by the OTA. It is done by `/etc/init.d/klipper` on every Klipper
start, which in practice means the first boot after an OTA. Observed rules:

1. Config dir is chosen from model and board: F021 on `CR0CN200400C10` uses
   `/usr/share/klipper/config/F021_CR0CN200400C10`. Gcode dir `F021`.
2. If `printer.cfg` is missing or empty: copy all stock `*.cfg` files.
3. If `printer.cfg` exists and `printer_params.cfg` exists: copy only missing `sensorless.cfg`,
   `gcode_macro.cfg`, `box.cfg`. User edits to existing files are kept.
4. If `printer.cfg` exists but `printer_params.cfg` does not: overwrite every stock file except
   `printer.cfg`.
5. Then compare the `Version:` value in the first lines of stock and user `printer.cfg` (dots and `v`
   removed, compared as integers, missing = `000`). If different: rotate backups
   `printer.cfg.1` to `printer.cfg.5`, then write stock `printer.cfg` followed by the user's
   `SAVE_CONFIG` block (from the `SAVE_CONFIG` marker to the end of file). Any other user line in
   `printer.cfg`, such as an added `[include]`, is lost in that case.
6. Always `rsync -a` stock gcodes from `/usr/share/klipper/gcodes/F021/` into `printer_data/gcodes/`.

Current state: user and stock `printer.cfg` both say `Version: v1.1.260206`. So rule 5 did not fire on
the 1.1.7.0 update, and our extra `[include material_guard.cfg]` line survived. Inferred: an OTA that
bumps the `Version:` header will drop it. This differs from the earlier note that "updates keep extra
include lines". It only holds while the header version stays the same.

The `printer-YYYYMMDD_HHMMSS.cfg` files in the config folder are Klipper's own `SAVE_CONFIG` backups,
not part of this logic.

### 3.5 Factory reset (E12)

From strings in `/usr/bin/wipe_data` and `/usr/bin/device_manager` (inferred sequence): device_manager
sends `all` to `/var/run/wipe.sock`. wipe_data then stops klipper, app, device_manager, mdns and some
services not present on the K2 (`app3_0`, `cx_ai_middleware`), stops camera via `auto_uvc.sh`, runs
`swapoff -a`, deletes `system_config.json`, deletes everything in `/mnt/UDISK` except
`creality/` and `machine_production_info/`, deletes `ai_image`, `timelapse`, `lost+found`, deletes
`/overlay/upper/*`, syncs, power-cycles the MCU via `mcu_reset.sh`, and runs `reboot -f`.
Effect: overlay wiped (removes our k2ctl init, bind shim and SSH keys), Klipper config deleted and
recreated from stock on next boot.

---

## 4. Firmware updates (local path)

The cloud fetch is covered in [network-cloud.md](network-cloud.md) (upgrade-server). This section starts
when an image file is on disk.

### 4.1 Image file (E8, E10, E32)

| Property | Value |
|---|---|
| Location | `/mnt/UDISK/creality/upgrade/` |
| Name pattern | `<board>_R_<YYYYMMDDHHMM>_ota_img_V<version>.img`, for example `CR0CN200400C10_R_202609111634_ota_img_V1.1.7.0.img` |
| Size | About 148 to 150 MB |
| Container | Standard swupdate `.swu` (cpio "newc with CRC", magic `070702`) with a different extension |
| Members, in order | `sw-description` (libconfig text, about 3.2 KB), `uboot` (1.28 MB), `kernel` (5.2 MB), `rootfs` (143.5 MB), `cpio_item_md5` (text, MD5 per member) |
| Version | `software.version`, for example `1.1.7.0`. Description `Firmware update for T113 Project` |
| Signature | None. There is no `sw-description.sig` member. swupdate is started without a key argument. The swupdate binary has CMS strings but the observed install ran unsigned and succeeded. |
| Integrity | cpio per-member checksum, logged as `checksum ... VERIFIED`. `cpio_item_md5` is "not required" for swupdate. Inferred: upgrade-server checks it. |
| Encryption | None observed. The binary carries AES key-file support strings. |
| Hardware check | None. `/etc/hwrevision` does not exist. Only the file name carries the board id. |
| Old images | Kept. Both 1.1.6.7 and 1.1.7.0 images were on disk (about 300 MB). |

### 4.2 sw-description layout (E10)

One software set, `stable`, with selectable modes:

| Mode | Images | Env set after install |
|---|---|---|
| `now_A_next_B` | `kernel` raw to `/dev/by-name/bootB`, `rootfs` raw to `/dev/by-name/rootfsB` (both streamed), `uboot` via handler `awuboot` | `boot_partition=bootB`, `root_partition=rootfsB`, `swu_next=reboot`, `version=<new>`, `swu_mode=` (empty) |
| `now_B_next_A` | Same, targets bootA and rootfsA | `boot_partition=bootA`, `root_partition=rootfsA`, others the same |

A `boot0` image entry is present but commented out. A top-level `bootenv` clears `swu_param`,
`swu_software`, `swu_mode` and `swu_version` when swupdate is called without `-e`. The local script also
knows a mode `upgrade_recovery` and `upgrade_system`, which this image does not contain.

### 4.3 Install flow (E8, E9, E10)

1. Caller (inferred: upgrade-server) runs `/etc/ota_bin/local_ota_update.sh <image>`.
2. That script reads env `boot_partition`:
   - `bootA`: runs `swupdate_cmd.sh -i <image> -e stable,now_A_next_B`.
   - `bootB`: runs it with `stable,now_B_next_A`.
   - `boot` (single-system layout with recovery): copies the image to `/mnt/SDCARD/OTA/`, copies
     `/usr/bin/app_ota_cfg_update.sh` to UDISK if present, and runs `stable,upgrade_recovery`. Not
     applicable to this unit.
   - anything else: prints `unknown current system!` and exits 1.
3. `/sbin/swupdate_cmd.sh` with arguments:
   - Deletes `/mnt/UDISK/swupdate.log` unless running in recovery.
   - Splits the arguments into `swu_param` (everything except `-e ...`), `swu_software` and `swu_mode`
     (the two halves of the `-e` value) and writes them to the U-Boot env in one `fw_setenv -s` call.
4. It then runs its loop (also used at boot with no arguments):
   - Reads `swu_param`, `swu_software`, `swu_mode`, `swu_version` from env.
   - If `swu_mode` is empty: prints `no swupdate_cmd to run` and returns. This is the normal boot case.
   - Outside initramfs, copies env `version` to `old_version`.
   - Runs `swupdate -v [-N <swu_version>] <swu_param> -e <software>,<mode>`, appending to
     `/mnt/UDISK/swupdate.log`. `-N` (no downgrade) is only added when `swu_version` is set. It was not
     set, so downgrades are allowed (inferred).
   - On failure: retries, up to 3 retries.
   - On success, if `swu_next=reboot`: clears `swu_next`. Prints `ota update ok`. The script comments
     say this exact string is what upgrade-server looks for. It does not reboot itself in normal mode.
     It does `reboot -f` only when the new boot target is `recovery`.
5. The reboot comes from the caller (inferred). U-Boot then boots the other slot.
6. Recovery-only script `/sbin/swupdate_auto_update.sh` writes
   `/mnt/UDISK/creality/upgrade/upgrade_script_status.json` (fields `version`, `type`
   `linux_local_ota`, `status` 1 ok or 2 failed, `board`, `target_sys_version`, `old_sys_version`,
   `image_path`, `result_msg`) and sets `boot_partition=boot` on failure. It is not used on A/B units.
   The status file was absent here.

Observed log of the 2026-09-25 update: mode `now_B_next_A`, images to bootA and rootfsA, uboot via
awuboot, `SWUPDATE successful`, and the line `#### update failed 0` (exit status 0, despite the
wording). (E9)

### 4.4 Env after the last update (E8)

`board=CR0CN200400C10`, `version=1.1.7.0`, `old_version=1.1.6.7`, `boot_partition=bootA`,
`root_partition=rootfsA`, `swu_software=stable`, `swu_param=-i <path to 1.1.7.0 image>`, `swu_mode`
empty, `swu_next` empty.

### 4.5 A/B behavior summary

- Kernel and rootfs are A/B. U-Boot is not. Overlay and UDISK are shared by both slots.
- No boot counter or automatic fallback variables were seen in the env (no `bootcount`,
  `upgrade_available`, `bootlimit`). Inferred: a bad new slot does not roll back by itself.
- Rolling back by hand would mean setting `boot_partition` and `root_partition` to the old slot. Not
  tested (read-only job).

---

## 5. Board firmware and MCUs

### 5.1 MCU map

| MCU (name used) | Klipper section | Connection | Chip | Klipper app version (klippy.log) | Bootloader/firmware id (mcu_update) | Firmware file used | Flashed by |
|---|---|---|---|---|---|---|---|
| Mainboard `mcu0` | `[mcu]` | `/dev/ttyS2`, 230400 baud, `restart_method: command` | GD32F303RET6 (`MCU=gd32f303xe`, 120 MHz). Board id `CR4FN200338C15` in printer.cfg header | `1.1.0.48-312-gcd5c2b81-dirty-20241227_092331`, 111 commands | `mcu0_120_G32-mcu0_001_000` | `fw/F012/mcu0_120_G32-mcu0_001_000.bin` (30,948 B) | mcu_update via `mcu_util` |
| Toolhead `noz0` | `[mcu nozzle_mcu]` | `/dev/ttyS3`, 230400 | GD32F303CBT6 (`MCU=gd32f303xb`, 120 MHz). Board id `CR1FN200338C15` | `1.1.0.48-293-g493f9a0f-dirty-20241220_143931`, 111 commands | `noz0_130_G30-noz0_021_000` | `fw/F012/noz0_130_G30-noz0_021_000.bin` (30,872 B) | mcu_update via `mcu_util` |
| Extruder motor driver | none (reached through noz0) | Transparent mode over `/dev/ttyS3` | `C30` family (inferred chip code) | n/a | `mot2_022_C30-mot2_002_081` | `fw/F012/mot2_022_C30-mot2_002_081.bin` (116,412 B) | mcu_update via `mcu_util -t` tunnel |
| Closed-loop motor drivers, RS-485 addr 85 and 86 | `[motor_control]` (closed module) | `/dev/ttyS5` RS-485, 230400 | `C30` | n/a | `mot2_023_C30-mot2_002_081` (both) | `fw/F012/motor/mot*_023_C30-mot2_002_081.bin` (inferred) | `mcu_util_485` |
| CFS (material box), RS-485 addr 01 | `[box]` on `serial485` | `/dev/ttyS5` | `G32` | n/a | `cfs0_050_G32-cfs0_000_153` | `fw/cfs/cfs0_050_G32-cfs0_000_153.bin` | `mcu_util_485` with `fw/cfs/version.json` |
| Linux host MCU `rpi` | `[mcu rpi]` | `/tmp/klipper_host_mcu` (pty) | `MCU=linux`, 50 MHz clock | `K2_1.1.3.2-22-g6078d98aa-dirty-20260113_150121`, 110 commands | n/a | part of rootfs | OTA |
| Bed `bed0` | none on F021 | `/dev/ttyS4` exists, not opened | | | skipped (`skip_bed0`) | | |
| Leveling MCU | none on F021 | | | | | | |
| Belt tensioner, RFID | none found | RS-485 probe for `ADDR_BELT` and `ADDR_RFID` timed out | | | | `fw/F012/belt/`, `fw/F012/rfid/` exist | `mcu_util_485` |

Klipper host: `software_version 09faed31-dirty`. Moonraker reports `cpu_info "2 core ARMv7 Processor rev 5"`.
(E18, E19, E20)

Inferred: the closed-loop drivers at 85 and 86 are the X and Y steppers. `[serial_485 serial485]` uses
`/dev/ttyS5` at 230400. The Z stepper uses a TMC2208 on the mainboard (`uart_pin PC1`).

### 5.2 Firmware inventory in `/usr/share/klipper/fw/` (E7)

File name format: `<hw-id>-<fw-id>.bin`. `hw-id` is `<role><index>_<hwver>_<chip code>` (12 chars).
`fw-id` is `<role><index>_<major>_<minor>` (12 chars).

| Dir | Files | Used by |
|---|---|---|
| `F012/` | `mcu0_120_G32-mcu0_001_000`, `noz0_130_G30-noz0_021_000`, `mot0/mot1/mot2_022_C30-mot2_002_081` | Models F012, **F021**, F025, GS-04, Z2 |
| `F012/motor/` | `mot0_021_C30-...081`, `mot0/mot1/mot2_023_C30-mot2_002_081` | RS-485 motor drivers |
| `F012/belt/` | `bet0_023_C03-bet0_000_001` | RS-485 belt module |
| `F012/rfid/` | `rfd0_010_G21-rfd0_000_010` | RS-485 RFID module |
| `F008/` | `mcu0_130_G32-mcu0_020_000`, `mcu0_140_G32-mcu0_022_000`, `noz0_130_G30-noz0_021_000`, mot*, plus `motor/`, `belt/`, `rfid/` like F012 | K2 Plus |
| `F038/` | `noz0_130_G30-noz0_021_000` | Not in the mcu_update model map |
| `K1/` | `bed0_100/110_G21`, `mcu0_110/120_G32`, `noz0_110/120_G30`, `noz0_110_S06` | K1, K1 Max |
| `cfs/` | `cfs0_050_G30-cfs0_000_150`, `cfs0_050_G32-cfs0_000_153`, `cfs6_100_G31-cfs6_222_000`, `version.json` | CFS boxes |

`cfs/version.json` lists `CFSs[]` entries with `boot_ver` (hw-id) and `app_ver` (fw-id) for each of
the three CFS variants.

### 5.3 How mcu_update decides (E5, E7, E18)

1. Reads `model`, `board`, `structure_version` from keybox.
2. Board must be one of `CR0CN240110C10`, `CR0CN240319C13`, `CR0CN240319C14`, `CR0CN200400C10`, and all of
   `ttyS2`, `ttyS3`, `ttyS4`, `ttyS5` must exist. Else exit 1.
3. Ports: mcu0 `ttyS2`, noz0 `ttyS3`, bed0 `ttyS4`, RS-485 `ttyS5`.
4. Firmware dir from model: K1 models to `K1`, F008 to `F008`, F012/F021/F025/GS-04/Z2 to `F012`. For
   F008 and the F012 group: skip bed0 and do the extruder step.
5. Handshake each port with `mcu_util -i <tty> -c` (talks to the board bootloader).
6. If noz0 answers: enter transparent mode (`-t`), run the RS-485 updater
   (`mcu_util_485 -i /dev/ttyS5 -d <fw dir> -b 230400 -c` and then the update pass), read the extruder
   driver version through the tunnel (`-g`), flash it if needed without starting the app (`-n`), exit
   transparent mode (`-e`). If noz0 does not answer: run the RS-485 updater anyway.
7. For mcu0 (and bed0 where used), then noz0: read version (`-g`). Pick the firmware file.
   If a file is picked, flash it (`-u -f <file>`, which also starts the app). Else start the app
   (`-s`).
8. Writes `/tmp/.mcu_version` (JSON: objects `mcu0`, `noz0`, `extruder`, each with `serial` and
   `version`. Empty version means the flash failed or the board did not answer.)

File pick and compare rule (`compare_version`):

- Reported version looks like `mcu0_120_G32-mcu0_001_000`. The part before `-` is the hw-id.
- In the firmware dir, exactly one file must match `<hw-id>*.bin`. Zero or several: log
  `we should keep only one firmware file for <hw-id> board!` and do not flash.
- Compare the 7 characters at offset 18 of the reported string with the same slice of the file name
  (that is `001_000`). Flash if they differ. This is "not equal", so a lower file version also
  flashes (downgrade).
- Also flash if the reported fw-id is malformed (character 5 or 9 of the fw-id is not `_`), or if env
  `FORCE` names that board (`mcu0`, `bed0`, `noz0`, `extruder`).
- Env `CFS=1` adds `-j /tmp/cfs_update.json` to the RS-485 updater.

RS-485 updater behavior (from its log): broadcasts `ADDR_MOTOR`, `ADDR_BELT`, `ADDR_RFID`, `ADDR_CFS`
(1 s timeouts), assigns slave addresses to devices in boot mode, reads each device's `fw.cur_ver`,
compares with the required version (`req_ver`), and reports `force: 0, update: none` then
`update: done` (which here means started app without flashing, inferred).

### 5.4 Logs of past flashes (E18)

`/tmp/mcu_update.log` is in tmpfs, so only the current boot is kept. The current boot (clock still at
2019-12-31, before NTP) shows no flash: mcu0 and noz0 handshake OK, versions equal, `startup app
success`. Motors 85 and 86 and CFS 01 found, `update: none`. No persistent flash history was found.
The Klipper app version in klippy.log (built 2024-12) is a different string from the mcu_update
firmware id. Inferred: the `.bin` contains bootloader-readable metadata plus the Klipper app.

---

## 6. Hardware map

### 6.1 Serial ports (E5, E19, E21)

| Node | Use | Speed | Opened by |
|---|---|---|---|
| `/dev/ttyS0` | Linux console, login prompt | 115200 | askfirst |
| `/dev/ttyS1` | No node | | |
| `/dev/ttyS2` | Mainboard MCU `mcu0` | 230400 | klippy |
| `/dev/ttyS3` | Toolhead MCU `noz0`, plus tunnel to extruder driver | 230400 | klippy |
| `/dev/ttyS4` | Bed MCU slot, unused on F021 | | nobody |
| `/dev/ttyS5` | RS-485 bus (CFS, closed-loop motors, belt, RFID) | 230400 | klippy (`serial_485`) |
| `/tmp/klipper_host_mcu` | Host MCU pty | | klippy |

### 6.2 GPIO (E22, E23)

GPIO number = bank index x 32 + pin (PE12 = 4x32+12 = 140).

| GPIO | SoC pin | Purpose | Set by | Boot value |
|---|---|---|---|---|
| 140 | PE12 | MCU power enable. 0 = on, 1 = off. `mcu_reset.sh` with no args pulses off 2 s then on. | `mcu_reset.sh enable` (board_init) | 0 (on) |
| 165 | PF5 | USB hub reset. 0 = run. | `usb_host_5v.sh enable` | 0 |
| 210 | PG18 | USB port power ("udisk"). 0 = on. | `usb_host_5v.sh` | 0 |
| 162 | PF2 | Nozzle camera USB power. 0 = on, 1 = off. | `usb_host_5v.sh` sets 1 (off). `nozzle_cam_power.sh on|off` toggles. | 1 (off) |
| 209 | PG17 | USB port power, reserved | K1 Max only | |
| 161 | PF1 | Second camera power, reserved | K1 Max only | |
| 164 | | Exported via sysfs, output low. Owner not found. | unknown | 0 |
| 139 | | Ethernet PHY reset | kernel | |
| 163 | | usb0 VBUS (active low) | kernel | |
| 198 | | `sys-led` | kernel LED | |
| 199 | | OTG ID input | kernel | |
| 202, 206, 207 | | Wi-Fi host wake, BT reset, WLAN reg-on | kernel | |
| 208 | | `power_en` | kernel | high |

The mainboard MCU must already be powered before board_init runs (mcu_update at S13 handshakes it).
Inferred: GPIO 140 defaults to "on" from U-Boot or hardware pull.

### 6.3 Cameras (E16, E23)

| Camera | Bus | Format test | Link | Power |
|---|---|---|---|---|
| Chamber | USB OTG port, device name `3-1:1.0` | H264 frame sizes | `/dev/v4l/by-id/main-videoN` | Always on. `chamber_cam_power.sh on|off` are no-ops. `restart` on F012/F021 reads the `usb_host` attribute of `soc@3000000:usbc0@0`. |
| Nozzle | Behind the USB hub | MJPG frame sizes | `/dev/v4l/by-id/sub-videoN` | GPIO 162 |

Hotplug `/etc/hotplug.d/usb/60-v4l` handles bind and unbind of UVC interface `14/1/0`, writes the link
path to `/tmp/.video_<devname>` and calls `/usr/bin/auto_uvc.sh` with `ACTION=add|remove` and
`MDEV=<link name>`. Observed: only `main-video0` (nodes video0 and video1). cam_app runs
`-i /dev/v4l/by-id/main-video0 -t 0 -w 1280 -h 720 -f 15 -c`.

### 6.4 LEDs, audio, display (E15, E22, E24)

- LEDs: only `/sys/class/leds/sys-led`. Chamber light and fans are Klipper pins on the MCUs.
- Audio: `/etc/asound.conf` targets card `audiocodec` (T113 codec) with an EQ plugin. `/proc/asound/cards`
  reports no sound cards at the time of reading. Boot and poweroff sounds are files in
  `/usr/res/boot-play/`.
- Display: framebuffer `/dev/fb0`, panel ST7701 480x800 MIPI, touch `gt9xxnew_ts` or `tlsc6x`.

### 6.5 Network hardware (E15, E25)

- Wi-Fi: AIC8800 over SDIO (`aic8800_bsp`, `aic8800_fdrv`). Interfaces `wlan0` and a P2P device.
  Driver `8189fs` (Realtek) is also loaded and unused (inferred: second-source module).
- `wpa_supplicant -iwlan0 -Dnl80211 -c /etc/wifi/wpa_supplicant/wpa_supplicant.conf`, then
  `udhcpc -i wlan0`. Started by wifi-server (inferred).
- Ethernet `eth0` exists, UCI `lan` = DHCP on eth0.

### 6.6 TEE and secure storage (E6, E11, E26)

- `tee-supplicant` binary exists and has an init script, but is not running. No `/dev/tee*`. No TA
  directory (`/lib/optee_armtz`, `/usr/lib/optee_armtz` absent). No OP-TEE lines in dmesg.
  Conclusion: no TEE is in use. No trusted apps present.
- Device identity (`sn`, `wifi_mac`, `model`, `board`, `pcba_test`, `machine_sn`, `struct_ver`,
  `stress_test`) is read by `/usr/bin/keybox -r <item>` from Allwinner "secure storage" on the eMMC
  (strings mention `/dev/mmcblk0`, `/dev/sst_storage`, two copies per item). Inferred: stored in a
  reserved eMMC area or the `private` partition, readable by root without a TEE.

### 6.7 Coprocessors (E13, E26)

- HiFi4 DSP: firmware in `dsp0`, remoteproc `dsp_rproc` state `offline`.
- RISC-V: 64-bit ELF images in `rvA` and `rvB`. No remoteproc entry for it. Whether it runs is unknown.

---

## 7. System configuration

### 7.1 UCI files in `/etc/config` (E15, E27)

| File | Content summary |
|---|---|
| `system` | timezone `CST-8` plus zonename `US/Mountain` (zonename wins), `log_file /var/log/messages`, `log_size 512`, `log_buffer_size 64`, hostname. Section `timeserver ntp`. |
| `network` | loopback, ULA prefix, `lan` = eth0 DHCP |
| `dropbear` | `PasswordAuth on`, `RootPasswordAuth on`, `Port 22` |
| `fstab` | auto_mount, check_fs, mounts for `/boot`, `/boot-res`, `/mnt/UDISK`, `/overlay`, `/mnt/SDCARD`, `/mnt/exUDISK` |
| `nginx` | `uci_enable false`. The `_lan` 443 SSL server in UCI is not used. The live config is `/etc/nginx/nginx.conf` with Fluidd on 4408. |
| `smartlinkd` | amixer commands for mic on and off (record) |

No `wireless`, `firewall`, `dhcp` or `luci` files. No iptables rules are set by the system layer
(PORT-443 notes).

### 7.2 Time (E15, E6)

- busybox ntpd with `ntp5.aliyun.com`, `0.openwrt.pool.ntp.org`, `0.cn.pool.ntp.org`. DHCP NTP servers
  are added too (`use_dhcp` default 1).
- No-cloud note: two of three servers are in China. A replacement should use local or regional
  servers.
- RTC uses the internal 16 MHz RC (repeated kernel warning), so time is poor without NTP. Early-boot log
  stamps show 2019-12-31.

### 7.3 Logging (E6, E28)

- `logd` 64 KiB ring, `logread` copy to `/var/log/messages` (tmpfs, 512 KiB).
- Creality daemons log to `/mnt/UDISK/creality/userdata/log/<daemon>.log` with gzip rotation
  (`.1.gz` to `.9.gz`). `log_config.json` there sets `log_level` (0 default, 1 debug, 2 info,
  3 warning, 4 error, currently 1) and `log_route` (1 file, 0 console).
- `log_main` (4.5 MB binary) runs as a separate process. Purpose covered in network-cloud.md.
- Klipper and Moonraker log to `/mnt/UDISK/printer_data/logs/`.
- MCU and swupdate logs: `/tmp/mcu_update.log` (volatile), `/mnt/UDISK/swupdate.log` (last update only).

### 7.4 Cron, rc.local, sysupgrade (E29)

- `/etc/crontabs/` is empty. crond is not running.
- `/etc/rc.local` has no active commands.
- `/etc/sysupgrade.conf` lists nothing. sysupgrade is not the update path here.

### 7.5 Creality system data (E15)

`/etc/sysConfig/` holds `UIResource/` (PNG assets for K1 and K1_Max UIs), `audio/`, and `defData/`
(linked into `/usr/share/frontend/downloads`). `/etc/ota_bin/` holds the three OTA helper scripts.

---

## 8. Access and security findings

| Item | State | Evidence |
|---|---|---|
| Accounts | `root` (uid 0, `/bin/ash`) has a password hash set. `daemon`, `ftp`, `network`, `nobody`, `ntp`, `logd`, `ubus` are locked with `/bin/false`. `/etc/shadow` mode 0600. Hashes not copied. | E30 |
| SSH | dropbear on 0.0.0.0:22 and [::]:22. Password auth and root password auth on. `-K 300 -T 3`. Host keys ed25519 and rsa in `/etc/dropbear` (overlay). `authorized_keys` in `/etc/dropbear` and `/root/.ssh` (ours). | E6, E30 |
| Serial console | Login prompt on `ttyS0` (115200) and `tty1` | E30 |
| ADB over USB | Gadget VID `0x18d1` PID `0xD002`, strings "Allwinner"/"Tina". Serial string from `androidboot.serialno` on the cmdline, which is absent, so the default `20080411` is used. | E5 |
| ADB over TCP | `adbd -D` listens on `0.0.0.0:5037`. `ADB_TRANSPORT_PORT` is passed as an empty value. adbd has auth code and looks for `/mnt/UDISK/adb_keys`, which does not exist. Whether a network client gets a root shell without auth was not tested. Treat as open root access on the LAN until proven otherwise. | E6, E31 |
| Unsigned OTA | Any root process, or anyone who can place a file and set env vars, can install a kernel, rootfs and U-Boot. No signature, no hardware check, downgrades allowed. | 4.1 |
| U-Boot rewritten every OTA | Single copy. A bad bootloader write would brick the unit outside A/B protection. | E10 |
| Factory reset path | Any local process can write `all` to `/var/run/wipe.sock` (inferred, permissions not checked). | E12 |
| Secrets on disk | Device id, MACs and factory flags in secure storage read by root. Wi-Fi credentials in overlay `wpa_supplicant.conf`. | E11, E17 |
| TEE | Not active | E26 |

---

## 9. Non-stock changes we made

Found in `/overlay/upper` and UDISK on 2026-10-15 (E17). All survive an OTA. All except UDISK content
are removed by a factory reset.

| Change | Path | Purpose |
|---|---|---|
| k2ctl service | `/etc/init.d/k2ctl`, `/etc/rc.d/S99k2ctl`, `/etc/rc.d/K10k2ctl` | Starts `/mnt/UDISK/k2ctl/k2ctl -listen :8085 -profiles ... [-tls-listen :443 ...]`, procd respawn 3600/5/0, waits up to 120 s for UDISK |
| k2ctl files | `/mnt/UDISK/k2ctl/` (binary, profiles.json, tls/, orig/) | Ours |
| Bind shim | `/etc/ld.so.preload` naming `/lib/k2ctl-bindshim.so` | Moves stock web-server off 443 so k2ctl can use it (PORT-443-NOTES.md) |
| **Old web-server binary in overlay** | `/usr/bin/web-server` in `/overlay/upper`, dated 2026-09-10 | Same MD5 as `/mnt/UDISK/k2ctl/orig/web-server`, different from the 1.1.7.0 ROM copy. Left over from the wrapper attempt. It shadows the ROM file, so the printer runs a 1.1.6.7-era web-server on 1.1.7.0 firmware. Needs a decision (section 11). |
| Material guard | `printer_data/config/material_guard.cfg` and `[include material_guard.cfg]` in printer.cfg | Ours. Survives while the printer.cfg `Version:` header is unchanged (3.4). |
| SSH keys | `/etc/dropbear/authorized_keys`, `/root/.ssh/authorized_keys` | Our key auth |

Normal setup changes also in the overlay (not ours specifically): `/etc/config/*`, `/etc/hostname`,
`wpa_supplicant.conf`, dropbear host keys, `/etc/board.json`, uci-defaults leftovers, Python `.pyc`
caches, and `/usr/share/moonraker/.moonraker.conf.bkp`. One stray file
`/overlay/upper/mnt/UDISK/creality/userdata/log/cam_fw/auto_uvc.log` shows a camera hotplug ran
before UDISK was mounted.

---

## 10. What a replacement system image must provide

Interfaces other parts depend on. A rebuild may change internals but must keep these, or change all
consumers.

1. **Partition layout and names** in `/dev/by-name` as in 3.1, built from the `partitions=` kernel arg.
   Keep `env`/`env-redund` at offset 0, size 0x20000, readable by `fw_printenv`.
2. **U-Boot env contract**: `boot_partition` (`bootA`/`bootB`), `root_partition`
   (`rootfsA`/`rootfsB`), `version`, `old_version`, `board`, `swu_param`, `swu_software`, `swu_mode`,
   `swu_version`, `swu_next`.
3. **Root layout**: squashfs root plus ext4 overlay on `rootfs_data`. UDISK ext4 at `/mnt/UDISK`
   mounted before S54.
4. **Identity accessor**: `get_sn_mac.sh` with the same item names and output rules (2.4). Many
   scripts and daemons call it.
5. **MCU bring-up before Klipper**: MCU power on (GPIO 140 low), USB hub out of reset, then each board
   bootloader told to start its app (`mcu_util -s` equivalent), including the extruder tunnel and the
   RS-485 devices. Klipper fails to connect if boards stay in the bootloader (inferred).
6. **`/tmp/.mcu_version`** JSON with `mcu0`, `noz0`, `extruder` objects (`serial`, `version`). Inferred
   consumers: master-server or upgrade-server for the "about" screen.
7. **Klipper start**: `printer_data` dirs, `/tmp/klippy_uds`, `/var/run/klippy.pid`, CPU1 pinning,
   klipper_mcu pty at `/tmp/klipper_host_mcu`.
8. **Serial nodes** `ttyS2`, `ttyS3`, `ttyS5` at 230400 with the roles in 6.1.
9. **Camera links** `/dev/v4l/by-id/main-*` and `sub-*`, `/tmp/.video_*` files, `auto_uvc.sh` hook.
10. **ubus** with device_manager objects (`udisk`, `camera`, `laser`, ...) if the stock daemons stay.
11. **`/tmp/load_done`** to end the boot animation.
12. **Update path**: something that accepts the `.img` (swu) format and the `local_ota_update.sh` entry
    point, or a documented replacement. Recommended for a replacement: signed images and a no-downgrade
    rule, and leave U-Boot out of routine updates.
13. **No-cloud defaults**: local NTP, ADB off or USB-only, mdns name kept if slicers rely on it.

---

## 11. Open questions

Need the user:

1. **Old web-server in the overlay.** `/usr/bin/web-server` in the overlay is the 1.1.6.7-era binary and
   hides the 1.1.7.0 one. Remove the overlay copy (then the ROM 1.1.7.0 binary runs, shim still
   applies), or keep it? This is a write and was not done.
2. **ADB on the LAN.** Test from the Mac whether `adb connect 192.168.13.215:5037` gives a shell without
   auth? It is a read-only check from our side, but it opens a shell on the printer.
3. **Stored OTA images.** About 300 MB of old images sit in `/mnt/UDISK/creality/upgrade/`. Keep them as
   a rollback source, or delete the 1.1.6.7 one?
4. **The earlier note** that firmware updates "reset the Klipper config folder but keep extra include
   lines". The init script only rewrites printer.cfg when its `Version:` header changes, and then drops
   extra lines. Do you remember an update that actually reset files? If so, something other than the
   init script did it (maybe upgrade-server or `app_ota_cfg_update.sh`, which is absent on this unit).

Technical, no user input needed:

5. Does procd or Tina's `rc.common` enforce `DEPEND=`? Order matches S-numbers anyway.
6. Where exactly does keybox read secure storage (reserved eMMC area or `private`)? Reading it would
   expose the device id, so it was not done.
7. Does the RISC-V core run anything? What is in rvA/rvB?
8. Who starts cam_app, webrtc_local and log_main? (Covered by camera-ai.md and network-cloud.md.)
9. Who owns GPIO 164?
10. Why are there no ALSA cards when audio-server is running and the boot sound plays? Possibly the
    codec is driven through the DSP or the card registers late.
11. Is there any boot fallback if the new slot fails? No env evidence of one.
12. Does upgrade-server verify `cpio_item_md5` or any signature before calling `local_ota_update.sh`?
13. What rules does `mcu_util_485` use for motor, belt and RFID files (`req_ver` source)?
14. Permissions on `/var/run/wipe.sock`.

---

## 12. Evidence

All by SSH (`ssh root@192.168.13.215`), read-only, or by HTTP GET to Moonraker from the Mac, on
2026-10-15. No files were written on the printer. No services were started, stopped or restarted. Init
script text was read from the printer and from the snapshot in the session scratchpad
(`k2fw/etc/init.d/`).

| Tag | Method |
|---|---|
| E1 | `cat /etc/openwrt_release`, `uname -a`, `uptime` |
| E2 | `cat /proc/partitions`, `ls -la /dev/by-name`, `mount`, `df -h` (`/proc/mtd` is empty: no MTD) |
| E3 | `cat /proc/cmdline` (identity values redacted), `/proc/device-tree/{model,compatible}` |
| E4 | `ls -la /etc/init.d /etc/rc.d`, `cat /etc/inittab` |
| E5 | Read every `/etc/init.d/*` script (summarized, not copied) |
| E6 | `ps w`, `netstat -lntup` |
| E7 | `ls -laR /usr/share/klipper/fw/`, `cat fw/cfs/version.json` |
| E8 | `cat /etc/fw_env.config`, `fw_printenv` (identity values redacted), `cat /sbin/swupdate_cmd.sh` |
| E9 | `head` and `tail` of `/mnt/UDISK/swupdate.log` |
| E10 | `ls -la /mnt/UDISK/creality/upgrade/`, first 256 bytes and last 4 KiB of the 1.1.7.0 image, its `sw-description` member, `cat /etc/ota_bin/*`, `cat /sbin/swupdate_auto_update.sh` |
| E11 | `cat /usr/bin/get_sn_mac.sh`, `strings /usr/bin/keybox` (filtered) |
| E12 | `strings /usr/bin/wipe_data`, `strings /usr/bin/device_manager` (filtered) |
| E13 | First 64 bytes of bootA, bootB, rootfsA, rootfsB, rvA, rvB, rv_data, dsp0, boot-resource, env via `dd ... count=1` |
| E14 | `/proc/cmdline` field `androidboot.dramsize`, Moonraker `/printer/info` `cpu_info` |
| E15 | `ls /etc`, `ls -la /etc/config`, `cat` of each UCI file, `cat /etc/config/fstab`, `ls -R /etc/sysConfig` |
| E16 | `cat /etc/hotplug.d/usb/60-v4l`, `ls /etc/hotplug.d/*`, `ls -la /dev/v4l/by-id` |
| E17 | `find /overlay/upper ...`, `md5sum` of `/usr/bin/web-server`, `/rom/usr/bin/web-server`, `/mnt/UDISK/k2ctl/orig/web-server`, `cat /etc/ld.so.preload`, k2ctl `PORT-443-NOTES.md` |
| E18 | `cat /tmp/.mcu_version`, `cat /tmp/mcu_update.log` |
| E19 | Moonraker `GET /printer/objects/query?configfile=settings` (mcu, serial_485, box, tmc2208 sections), `GET /server/files/list?root=config` |
| E20 | `grep` of "Loaded MCU", "MCU ... config", "Git version" in `klippy.log`, head of user and stock printer.cfg |
| E21 | `ls -la /dev/ttyS*`, `lsof` filtered on ttyS |
| E22 | `ls /sys/class/gpio /sys/class/leds`, `/sys/kernel/debug/gpio` |
| E23 | `cat /usr/bin/usb_host_5v.sh /usr/bin/mcu_reset.sh /usr/bin/nozzle_cam_power.sh /usr/bin/chamber_cam_power.sh /usr/bin/klipper_watcher.sh` |
| E24 | `cat /proc/asound/cards`, head of `/etc/asound.conf`, `strings /sbin/boot-play` (filtered) |
| E25 | `lsmod`, `iw dev`, `ls /sys/class/net`, `ls /etc/wifi` |
| E26 | `ls /usr/sbin/tee-supplicant /lib/optee_armtz /usr/lib/optee_armtz`, `ls /dev/tee*`, `dmesg` grep, `/sys/class/remoteproc/*/{name,state}` |
| E27 | `cat /etc/nginx` listing, `grep listen/root/proxy_pass /etc/nginx/nginx.conf` |
| E28 | `ls -la /mnt/UDISK/creality/userdata/log/`, `cat log_config.json` |
| E29 | `ls -la /etc/crontabs`, `cat /etc/rc.local /etc/sysupgrade.conf` |
| E30 | `cut -d: -f1,3,4,6,7 /etc/passwd`, per-user hash presence check of `/etc/shadow` (no values printed), `ls -la /etc/dropbear /root/.ssh` |
| E31 | `strings /bin/adbd` (filtered), `/proc/<adbd pid>/environ`, `ls /mnt/UDISK/adb_keys` |
| E32 | `strings /sbin/swupdate` (filtered for signing, version and hwrev strings) |
