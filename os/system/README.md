# openk2 system scripts

`openk2` installs the open userland on the Creality K2 and switches the printer between it and
the stock Creality userland. It runs on the printer (OpenWrt 21.02, busybox ash, procd).

> **Klipper, Moonraker and k2ctl are never stopped or restarted** by anything here. Every
> command except `status` refuses to run while Moonraker reports a print `printing` or `paused`.

| File | Goes to | What it is |
|---|---|---|
| `openk2` | `/mnt/UDISK/openk2/bin/openk2`, linked as `/usr/sbin/openk2` | The command |
| `openk2.init` | `/etc/init.d/openk2` | procd init script: starts k2core, k2screen, k2cam with respawn |
| `openk2.conf.example` | `/mnt/UDISK/openk2/etc/openk2.conf` (first install only) | Settings |
| `61-openk2-camera` | `/etc/hotplug.d/usb/61-openk2-camera` while switched (only with k2cam) | Hotplug override that keeps cam_app off the camera |
| (bundle `klipper/`) | `/mnt/UDISK/openk2/klipper/`, in use only after `klipper-enable` | Optional Klipper includes from os/core and os/media |
| `deploy.sh` | runs on the Mac or Linux box | Copies a bundle over SSH and runs `openk2 install` |
| `tests/` | runs on the Mac | Syntax, shellcheck, and runs against a fake printer tree |

## Contents

- [Quick start](#quick-start)
- [Commands](#commands)
- [What switch does](#what-switch-does)
- [Reverting to stock](#reverting-to-stock)
- [Optional Klipper includes](#optional-klipper-includes)
- [Settings](#settings)
- [Dry run](#dry-run)
- [Tests](#tests)
- [Testing on the printer](#testing-on-the-printer)
- [Known limits](#known-limits)

## Quick start

From the k2ctl repo on the Mac:

```sh
os/system/deploy.sh 192.168.13.215          # or set K2_IP in deploy/local.env
ssh root@192.168.13.215 'openk2 status'
ssh root@192.168.13.215 'openk2 switch'     # when k2core is in the bundle and you're ready
ssh root@192.168.13.215 'openk2 revert'     # back to stock
```

`deploy.sh` builds a bundle from this folder plus the ARM builds it finds in `os/build/`,
`os/core/bin/`, `os/screen/build/` and `os/media/build/` (`k2core`, `k2screen`, `k2cam`, plain or
with an `-armv7` / `-linux-armv7` suffix; Mac builds are skipped), and the Klipper includes from
`os/core/klipper/` and `os/media/klipper/`. Use
`--bundle DIR` to send a bundle you built yourself, `--bundle-only DIR` to only build one locally,
and `--dry-run` to run the install on the printer in dry-run mode. `install` never switches.

## Commands

| Command | Does |
|---|---|
| `openk2 install [BUNDLE_DIR]` | Copies `bin/*` to `/mnt/UDISK/openk2/bin`, the configs to `/mnt/UDISK/openk2/etc`, adds `/etc/init.d/openk2` (not enabled) and the `/usr/sbin/openk2` link. Keeps an existing `openk2.conf`. Changes nothing stock. If already switched, restarts our daemons on the new files. |
| `openk2 switch` | Stops the stock userland and its autostart, blocks the cloud, sets NTP, starts ours. Needs `k2core` in the bundle. |
| `openk2 revert` | The exact opposite of `switch`. Back to stock. |
| `openk2 status` | Mode, print state, our daemons, stock autostart and processes, Monitor, hosts block, routes, iptables, adb port, NTP, Klipper/Moonraker/k2ctl pids. |
| `openk2 uninstall` | Runs `revert` if switched, then removes the init script, the link, and `/mnt/UDISK/openk2/{bin,etc,state}`. The log stays. |
| `openk2 klipper-check` | Read only. For each optional Klipper include: free to enable, already included, or a conflict (and where). |
| `openk2 klipper-enable NAME...` | `k2core_hook`, `k2cam`, `k2cam-m5001`, or `all` (the first two only). Adds `[include NAME.cfg]` when nothing defines its macros yet. Takes effect at the next power cycle. Open mode only. |
| `openk2 klipper-disable NAME...` | Removes the include and our copy of the file. |
| `openk2 boot` | Internal. `/etc/init.d/openk2` runs it at every start in open mode. |
| `openk2 camera-guard` | Internal. Run by the hotplug override. |

Every step checks before it acts, so running any command twice is safe. Each one logs to
`/mnt/UDISK/openk2/log/openk2.log` and to syslog (`logread -e openk2`). `switch` and `revert`
ignore SIGHUP, so a dropped SSH session doesn't stop them halfway. A lock in `/tmp/openk2.lock`
stops two runs at once.

Exit codes: 0 ok, 1 a step failed, 2 usage or missing bundle/k2core, 3 refused (print running or
paused, or Moonraker didn't answer).

## What switch does

1. **Checks.** Root, installed, `k2core` present, Moonraker `print_stats.state` is `standby`,
   `complete`, `cancelled` or `error`. Writes down which stock init scripts are enabled
   (`state/enabled.before`) the first time, so `revert` turns back on exactly those.
2. **Autostart off.** `/etc/init.d/<x> disable` for `app`, `webrtc`, `device_manager`,
   `refresh_device_status`, `adbd` (unless `OPENK2_ADB=keep`) and `mdns` (only with
   `OPENK2_STOP_MDNS=1`).
3. **Stock userland stopped, watchdog first.** `/etc/init.d/app stop`, then SIGKILL to
   `/usr/bin/Monitor` if it's still there, then `webrtc` and `device_manager` stopped, `report.sh stop`
   for log_main, `adbd` stopped. Then every stock daemon still running is stopped by its exact
   binary path (`master-server`, `wifi-server`, `audio-server`, `app-server`, `display-server`,
   `upgrade-server`, `web-server`, `webrtc`, `log_main`, `device_manager`, plus `cam_app` and
   `webrtc_local` when k2cam replaces them). Matching is on the executable, never a substring, so
   an editor or `tail` with one of those paths on its command line is never hit.
4. **Proving it sticks.** Monitor restarts any watched daemon it can't find within one cycle (about
   12.5 s, core-ui.md section 8), and the daemons it restarts run outside procd, so `app stop` alone
   doesn't catch them. That's why Monitor goes first. After the sweep, switch waits
   `OPENK2_SETTLE` (15 s) and looks again. Anything that came back is stopped once more. If it comes
   back a second time, switch stops with an error and tells you to revert.
5. **No-cloud.**
   - `/etc/hosts` gets a marked block sending every cloud host in network-cloud.md section 11 and
     camera-ai.md section 8 to `0.0.0.0` and `::`.
   - `/etc/nsswitch.conf` gets `hosts: files dns`. Without the file, glibc's default for hosts is
     DNS first and the hosts block would never be read. An existing file is backed up first.
   - `unreachable` routes for `OPENK2_BLOCK_IPS`: `172.23.88.101` (where Klipper's `load_ai.py`
     posts photos) and `47.253.214.226` (the cloud MQTT broker seen on 2026-10-15). Connects
     there fail at once, so nothing waits on a timeout.
   - The K2 image has no firewall at all (no iptables, nft, fw3 or fw4; QUESTIONS.md S2), so hosts
     and routes are the layers that count there. On an image that does have `iptables`, openk2 also
     adds a chain `OPENK2_NOCLOUD` in `OUTPUT` that rejects those addresses and TCP 1883 (plain MQTT)
     outside the private ranges.
   - Routes and iptables don't survive a reboot, so `/etc/init.d/openk2` puts them back at every
     boot. The hosts and nsswitch files live in the overlay and stay.
6. **adbd off** (it listens on `0.0.0.0:5037`). Checked afterwards in `/proc/net/tcp`.
7. **NTP.** UCI `system.ntp.server` set to `OPENK2_NTP_SERVERS`, `use_dhcp` to
   `OPENK2_NTP_USE_DHCP`, then `/etc/init.d/sysntpd restart`. The old values go to `state/ntp`.
8. **Camera.** With k2cam in the bundle, `cam_app` and `webrtc_local` are stopped and
   `/etc/hotplug.d/usb/61-openk2-camera` is added. The stock `60-v4l` stays exactly as it is (it still
   makes the `main-video0` link), but on a camera plug event it runs `auto_uvc.sh`, which would start
   `cam_app` again and hold `/dev/video0` before k2cam. Our file runs right after it and starts
   `openk2 camera-guard`, which stops `cam_app` and `webrtc_local` (exact path match) whenever they
   show up in the next 30 s. It does nothing unless the mode is open and k2cam is installed, and
   revert deletes it. `openk2 boot` also stops them at every start. Without k2cam the stock camera
   keeps running.
9. **Wi-Fi.** On stock, wifi-server starts `wpa_supplicant` and `udhcpc`. If they aren't running
   (normally they are, killing wifi-server leaves them up) openk2 starts the same commands,
   detached from procd so stopping openk2 never drops the link. Next boot, `/etc/init.d/openk2`
   does the same.
10. **Ours on.** `/etc/init.d/openk2 enable` and `start`. procd starts `k2core`, `k2screen` and `k2cam`
    (whichever are installed) with respawn. procd replaces Monitor for our daemons. At boot the init
    script also creates `/tmp/load_done`, which ends the stock boot animation (display-server did
    that on stock).
11. **Checks.** k2core running, port 5037 closed, Klipper/Moonraker/k2ctl pids unchanged.

Left alone: Klipper, klipper_mcu, Moonraker, nginx/Fluidd, k2ctl, dropbear, `wipe_data`,
`mcu_update`, `board_init`, `S99swupdate_autorun` (USB updates still work), mdns by default.

Note for k2ctl: its Creality device-socket client talks to the stock web-server on 9999, which is
stopped while switched. k2ctl's Moonraker features are unaffected. The device socket comes back
when k2core serves the compat socket (os/README.md).

## Reverting to stock

```sh
ssh root@192.168.13.215 'openk2 revert'
```

What it does, in order:

1. Refuses if a print is running or paused.
2. `/etc/init.d/openk2 disable` and `stop`, then stops any k2core, k2screen, k2cam left running.
3. Removes the `OPENK2_NOCLOUD` iptables chain and its `OUTPUT` jump, deletes the routes recorded in
   `state/routes`, puts `nsswitch.conf` back (deletes it if openk2 created it, else restores the
   backup), removes the marked block from `/etc/hosts`.
4. Restores the old NTP values from `state/ntp` and restarts sysntpd.
5. Deletes `/etc/hotplug.d/usb/61-openk2-camera`, so the stock hotplug works as before. Removes
   every optional Klipper include openk2 added (see below), since they call our daemons.
6. `enable` and then `start` for each stock init script listed in `state/enabled.before`, in boot
   order (device_manager, refresh_device_status, adbd, webrtc, mdns, app). `app` starts Monitor and
   the seven daemons again. Then the stock camera: k2cam is stopped and openk2 waits until nothing
   holds `/dev/video*`, removes `/tmp/.cam_version`, `/var/run/main-video0.pid` and
   `/var/run/main-video0_webrtc_local.pid`, stops any `cam_app` / `webrtc_local`, and runs
   `auto_uvc.sh` with `ACTION=add MDEV=main-video0`, the same call the hotplug makes. It then checks
   that `cam_app` runs and `/tmp/.cam_version` has `manufactory`. If the camera was busy when
   `auto_uvc.sh` read its version, that field is missing and stock `cam_app` exits silently, so
   openk2 waits 2 s and tries again, up to 3 times. If it still fails, revert finishes everything
   else, prints an ERROR naming `cam_app.log`, and exits 1. Running `openk2 revert` again retries
   the camera.
7. Checks Monitor, master-server, display-server and web-server are running, writes mode `stock`.

Run it twice and the second run changes nothing. If revert itself can't run (the UDISK is gone,
for example), do the same by hand:

```sh
/etc/init.d/openk2 disable; /etc/init.d/openk2 stop
# iptables lines only on an image that has it (the K2 doesn't):
# iptables -D OUTPUT -j OPENK2_NOCLOUD; iptables -F OPENK2_NOCLOUD; iptables -X OPENK2_NOCLOUD
ip route del unreachable 172.23.88.101/32; ip route del unreachable 47.253.214.226/32
sed -i '/^# >>> openk2 no-cloud/,/^# <<< openk2 no-cloud/d' /etc/hosts
rm /etc/nsswitch.conf          # or copy back /mnt/UDISK/openk2/state/orig/nsswitch.conf
rm -f /etc/hotplug.d/usb/61-openk2-camera
cd /mnt/UDISK/printer_data/config && sed -i '/^# openk2: optional include/d; /^\[include k2core_hook.cfg\]$/d; /^\[include k2cam.cfg\]$/d; /^\[include k2cam-m5001.cfg\]$/d' printer.cfg
uci -q delete system.ntp.server
for s in ntp5.aliyun.com 0.openwrt.pool.ntp.org 0.cn.pool.ntp.org; do uci add_list system.ntp.server=$s; done
uci -q delete system.ntp.use_dhcp; uci commit system; /etc/init.d/sysntpd restart
for s in device_manager refresh_device_status adbd webrtc app; do /etc/init.d/$s enable; done
reboot                         # simplest way to get the stock set back in the right order
```

The NTP servers above are the stock ones (system-boot.md 7.2). The exact old values are in
`/mnt/UDISK/openk2/state/ntp`.

A factory reset also gets you back to stock: it wipes the overlay (init links, hosts, nsswitch,
hotplug file, UCI). It also wipes everything else in the overlay, k2ctl's init script included.

## Optional Klipper includes

k2core and k2cam ship Klipper config files. `install` only copies them to
`/mnt/UDISK/openk2/klipper/`. Nothing is included until you ask:

| Name | File | Defines | From |
|---|---|---|---|
| `k2core_hook` | `k2core_hook.cfg` | `SDCARD_PRINT_FILE` (renames the stock one to `_K2CORE_SDCARD_PRINT_FILE`), so every print start goes through k2core's prep. Fails closed: no k2core, no print. | os/core/klipper |
| `k2cam` | `k2cam.cfg` | `K2CAM_TIMELAPSE_FRAME`, `_START`, `_FINISH`, `_CANCEL` | os/media/klipper |
| `k2cam-m5001` | `k2cam-m5001.cfg` | `M5001` (one timelapse frame, as in stock-sliced gcode). **Refused on the stock Klipper**, see below. | os/media/klipper |

```sh
openk2 klipper-check            # read only
openk2 klipper-enable all       # k2core_hook and k2cam; k2cam-m5001 only by name
openk2 klipper-disable k2cam
```

`klipper-check` asks Moonraker for the running Klipper's macro objects (`/printer/objects/list`) and
commands (`/printer/gcode/help`), and reads every `.cfg` in `printer_data/config`. A name is a
conflict if another file defines the macro, or the running Klipper already has it as a macro, or
(for files that don't use `rename_existing`) already has it as a command. So `M5001` is never
included if anything defines it, and the hook is never included if `SDCARD_PRINT_FILE` is already a
macro. Klipper refuses to start on duplicate commands, which is why this is checked first.

**M5001 on the K2:** the stock closed Klipper modules already define `M5001` (QUESTIONS.md M1).
While any of their objects is loaded (`box`, `motor_control`, `filament_rack`, `prtouch_v1/v2/v3`,
`load_ai`), `klipper-check` reports `k2cam-m5001.cfg` as a conflict and `klipper-enable` refuses
it, whatever the command list says. k2cam takes frames on layer changes instead. `all` never
includes it; it can only be named on its own, for a Klipper without the Creality modules.

`klipper-enable` only acts on names that check as free: it backs up `printer.cfg` once
(`state/orig/printer.cfg.before-openk2`), copies the file into `printer_data/config`, and adds a
comment line and `[include NAME.cfg]` just before the `SAVE_CONFIG` block (or at the end if there is
none). Conflicting names are skipped with the reason and the command exits 1. It refuses in stock
mode, during a print, and when Moonraker doesn't answer.

**Klipper is never restarted.** The include takes effect at the next power cycle of the printer.
The same goes for removing one: Klipper keeps the macros until the next power cycle. After a revert
that removed `k2core_hook`, prints started from Moonraker refuse to start until that power cycle
(the hook calls k2core, which is stopped in stock mode). Revert prints a warning when that applies.

A firmware update that changes the `Version:` header of `printer.cfg` drops extra include lines
(system-boot.md 3.4). Run `openk2 klipper-check` after an update.

## Settings

`/mnt/UDISK/openk2/etc/openk2.conf`, plain shell. `install` writes it once from
`openk2.conf.example` and never overwrites it. After a change, run `openk2 switch` again.

| Setting | Default | Meaning |
|---|---|---|
| `OPENK2_NTP_SERVERS` | `0.pool.ntp.org 1.pool.ntp.org 2.pool.ntp.org` | NTP servers. An IP works without DNS. |
| `OPENK2_NTP_USE_DHCP` | `0` | `1` also uses NTP servers from DHCP |
| `OPENK2_NOCLOUD` | `1` | Hosts, nsswitch, routes, iptables layers |
| `OPENK2_EXTRA_HOSTS` | empty | More host names for the hosts block |
| `OPENK2_BLOCK_IPS` | `172.23.88.101 47.253.214.226` | Addresses blocked by route and iptables |
| `OPENK2_BLOCK_MQTT` | `1` | Reject TCP 1883 outside private ranges (iptables only, so no effect on the K2) |
| `OPENK2_ADB` | `off` | `keep` leaves adbd alone |
| `OPENK2_STOP_MDNS` | `0` | `1` stops the stock mdns responder too |
| `OPENK2_WIFI` | `auto` | `off`: never start wpa_supplicant or udhcpc |
| `OPENK2_SETTLE` | `15` | Seconds to watch for restarts after stopping the stock set |
| `OPENK2_MOONRAKER` | `http://127.0.0.1:7125` | Where the print check asks |
| `OPENK2_K2CORE_ARGS`, `OPENK2_K2SCREEN_ARGS`, `OPENK2_K2CAM_ARGS` | empty | Extra daemon arguments |

From the environment only: `OPENK2_DRYRUN=1`, `OPENK2_ASSUME_IDLE=1` (go on when Moonraker
doesn't answer at all, never when it says printing), `OPENK2_ROOT` (test tree).

The print check uses Moonraker's own Python (`/usr/share/moonraker-env/bin/python`), since the
printer image has neither wget nor curl.

## Dry run

`OPENK2_DRYRUN=1 openk2 switch` (or any command) prints every change as `DRYRUN + ...`, including
the full text of files it would write, and changes nothing. The checks still read the real system,
so the output shows what would happen on this printer right now. Samples from the fake tree:

- [tests/sample-dryrun-install.txt](tests/sample-dryrun-install.txt)
- [tests/sample-dryrun-switch.txt](tests/sample-dryrun-switch.txt)
- [tests/sample-dryrun-revert.txt](tests/sample-dryrun-revert.txt)
- [tests/sample-refuse-printing.txt](tests/sample-refuse-printing.txt)
- [tests/sample-status-open.txt](tests/sample-status-open.txt)
- [tests/sample-klipper-check-stock-modules.txt](tests/sample-klipper-check-stock-modules.txt)

## Tests

```sh
sh os/system/tests/run.sh               # under sh and dash
SHELLS=dash sh os/system/tests/run.sh   # one shell
```

Needs python3. Uses shellcheck from `PATH` or `~/.local/opt/shellcheck/shellcheck` (busybox
dialect) if it's there. The suite:

- `sh -n`, `dash -n` on every script, `bash -n` on deploy.sh, shellcheck on all of them.
- Builds a fake printer tree (`tests/mkroot.sh`): init scripts with rc.d links, `/etc/hosts`, the
  camera hotplug file, UCI NTP values as observed, and a fake `/proc` with Monitor, the seven
  daemons, webrtc, log_main, device_manager, cam_app, webrtc_local, adbd (with port 5037 open),
  mdns, wipe_data, Klipper, Moonraker, k2ctl, wpa_supplicant and an editor that has
  `/usr/bin/master-server.notes` open. A fake Moonraker answers `print_stats`. Stubs stand in for
  `kill`, `uci`, `ip` and `iptables` and keep their state inside the tree.
- Checks that dry runs change nothing (hash of every file, link and mode), that install, switch and
  revert refuse while printing or paused and with Moonraker down, that the real runs do what they
  should, that running each twice changes nothing more, that the editor, Klipper, Moonraker and
  k2ctl are never touched, and that **revert brings the tree back exactly as it was** (files, rc.d
  links, processes, routes, iptables, NTP values).

busybox ash isn't on the Mac. dash is the closest stand-in and catches the same bash-isms.

## Testing on the printer

Do this on an idle printer, with SSH open in a second window.

1. Baseline: `ssh root@<ip> 'ps w; netstat -lntup; ubus call service list'` and keep the output.
2. Deploy with a real k2core: `os/system/deploy.sh <ip>`. Check `openk2 status`: mode `stock`,
   nothing stock changed.
3. Dry run on the real system: `OPENK2_DRYRUN=1 openk2 switch`. Read it. Check that the pids it
   would stop are the stock daemons and nothing else.
4. Guard: start a print from Fluidd, run `openk2 switch` and `openk2 revert`. Both must say
   "a print is printing" and exit 3. Pause it, try again (exit 3). Cancel the print.
5. `openk2 switch`. Then:
   - `ps w | grep -E 'Monitor|master-server|display-server|web-server|app-server|log_main|webrtc'`
     shows nothing, and still nothing after a minute (Monitor gone, nothing respawning).
   - `openk2 status`: k2core running, `adb TCP 5037: listening no`, hosts block yes, routes yes.
   - `cat /var/run/klippy.pid` is the same pid as before. Fluidd and k2ctl still answer.
   - `nslookup api.crealitycloud.com` or `ping -c1 api.crealitycloud.com` gives 0.0.0.0, and
     `ping -c1 172.23.88.101` fails at once.
   - `ntpd -q -n -p <server>` or `logread | grep ntpd` shows the new server.
   - From the Mac: `nc -z <ip> 5037` fails.
6. Reboot. After boot: same checks as step 5, plus the boot animation ended and Wi-Fi came up.
7. Camera: unplug and replug the camera (or reboot). `ps w | grep cam_app` stays empty after 30 s,
   k2cam streams. `ls -l /dev/v4l/by-id/` still shows `main-video0`.
8. Klipper includes: `openk2 klipper-check`. `k2cam-m5001.cfg` must show as a conflict (stock
   modules loaded). `openk2 klipper-enable all`, check `printer.cfg`, power-cycle the
   printer, then `openk2 klipper-check` shows "included ... loaded" and `HELP` in the console lists
   the macros. Klipper must come up with no config error.
9. `openk2 revert`. Then compare with the baseline from step 1: Monitor and the seven daemons run,
   webrtc, cam_app, webrtc_local, adbd on 5037, device_manager are back, `/etc/hosts` has no
   openk2 block, NTP servers are the stock three, no `61-openk2-camera`, cam_app is running.
   `printer.cfg` has no openk2 include lines. Power-cycle once more (the includes stay loaded until
   then) and compare again.
10. `openk2 uninstall` if you're done.

If anything looks wrong at any step: `openk2 revert`, then `tail -100 /mnt/UDISK/openk2/log/openk2.log`.

## Known limits

- Ran on the printer 2026-10-16: install, dry run, switch and revert both ways, then a full
  116-minute print while switched (docs/cleanroom/STATUS.md). The spec side answered most open points (QUESTIONS.md, "Answers",
  S1 to S8): no `nsswitch.conf` and `libnss_files` present, no firewall, `ip route add unreachable`
  works, `report.sh stop` exists, `auto_uvc.sh` starts cam_app within about 8 s. Still open:
  whether wifi-server does more at boot than `wpa_supplicant` and `udhcpc` (S4).
- `switch` can't check that k2core really covers the safety duties in os/README.md. It only checks
  the binary is there. Don't switch with a k2core that doesn't.
- The hosts block uses `0.0.0.0`, which Linux treats as the local host. That's fine because nothing
  local answers the cloud protocols, and the processes that use them are stopped anyway.
- adbd is off for USB too, not just the network: its init script has no way to keep USB only.
  On revert its init script sets up the USB gadget again on a running system, which the stock boot
  never does. If adb isn't back after revert, a reboot brings it back.
- k2core's default `paths.state_dir` is `/mnt/UDISK/openk2/state` too (its `faults.json` sits next to
  openk2's files). They don't share any file names. `uninstall` removes that folder, faults included.
- An OTA keeps the overlay, so the switch survives a firmware update. A new firmware that adds new
  init scripts or daemons won't be known to openk2 until this list is updated.
