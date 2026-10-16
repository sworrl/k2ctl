# How the system scripts were built

Date: 2026-10-16. Author: sworrl.

## Statement

I read only `docs/cleanroom/` and public sources (listed below). I did not read Creality
binaries, disassembly, `re/`, `docs/touchscreen-ui.md`, the spec side's scratch material
(anything under `/private/tmp`), or the printer's `/usr/bin` files. I did not log in to the
printer. Nothing here was tested on the printer.

## Repo documents used

| Document | Used for |
|---|---|
| `os/README.md` | Plan, install path `/mnt/UDISK/openk2/`, the `/etc/init.d/openk2` design, `switch`/`revert` rules, safety rule that switch refuses during a print |
| `docs/cleanroom/system-boot.md` | Boot order and init script names (2.2), what survives an OTA (3.4), UCI files and the absence of a firewall config (7.1), NTP servers (7.2), adbd on 5037 (8), our k2ctl changes (9), Wi-Fi commands (6.5), `/tmp/load_done` (S01 play), camera hotplug (6.3) |
| `docs/cleanroom/network-cloud.md` | Which daemons `/etc/init.d/app` starts, Monitor's restart behavior (1), cloud host table (11), log_main and `report.sh` (10), adbd details (10), mdns, device_manager and wipe_data roles |
| `docs/cleanroom/core-ui.md` | Monitor watchdog rules: poll cycle, match by path, restart outside procd (7, 8), master-server lifecycle (3), safety duties (11) |
| `docs/cleanroom/camera-ai.md` | cam_app and webrtc_local start from the USB hotplug and `auto_uvc.sh` (3), cloud hosts and the fixed photo-post address 172.23.88.101 (7, 8) |
| `docs/cleanroom/README.md`, `LOG.md`, `QUESTIONS.md`, `STATUS.md` | Rules and the paper trail |
| `os/core/klipper/k2core_hook.cfg`, `os/media/klipper/k2cam.cfg`, `k2cam-m5001.cfg` | The optional includes `klipper-enable` handles |
| `os/media/README.md` (camera lifecycle, note for system/), `os/core/BUILD.md`, `os/core/DESIGN.md`, the flag lists in `os/core/cmd/k2core/main.go` and `os/media/cmd/k2cam/main.go` | Daemon paths, config defaults, that k2cam needs no hotplug hook, k2core's state dir; and the build output names `deploy.sh` picks up |
| `docs/cleanroom/QUESTIONS.md` "Answers (spec side, 2026-10-16)" S1 to S8, M1, M7 | No firewall, nsswitch absent, report.sh stop, auto_uvc.sh timing, M5001 already defined |
| Coordinator's message (camera builder's request) | cam_app must not start while switched; includes only optional, next power cycle, only when M5001 / SDCARD_PRINT_FILE aren't defined, with a check command |
| `deploy/deploy.sh`, `deploy/k2ctl.init` (k2ctl's own scripts) | SSH/scp style for `deploy.sh`, procd init style, "no wget or curl on the printer" |

## Public sources used

Public, documented behavior of these projects. Worked from their documentation as already known;
the only thing downloaded was ShellCheck.

- OpenWrt 21.02: `rc.common` procd init scripts (`USE_PROCD`, `procd_open_instance`,
  `procd_set_param respawn`, `enable`/`disable`/`enabled`), `/etc/rc.d` links, UCI
  `system.ntp` (`server` list, `use_dhcp`, `enabled`) and `sysntpd`, `hotplug-call` running
  `/etc/hotplug.d/<subsystem>/*` in a subshell. https://openwrt.org/docs/techref/initscripts,
  https://openwrt.org/docs/guide-user/base-system/system_configuration,
  https://openwrt.org/docs/guide-developer/procd-init-scripts
- Moonraker API docs: `GET /printer/objects/query?print_stats=state` and the `print_stats` states
  (`standby`, `printing`, `paused`, `complete`, `cancelled`, `error`).
  https://moonraker.readthedocs.io/en/latest/web_api/
- Klipper status reference for `print_stats`. https://www.klipper3d.org/Status_Reference.html
- Klipper config docs: `[include]`, the `SAVE_CONFIG` block that must stay last, `gcode_macro`
  with `rename_existing`, duplicate commands stopping Klipper at start.
  https://www.klipper3d.org/Config_Reference.html, https://www.klipper3d.org/Command_Templates.html
- Moonraker `GET /printer/objects/list` and `GET /printer/gcode/help`.
- glibc manual, Name Service Switch: default `hosts` lookup order when `nsswitch.conf` is missing.
  https://www.gnu.org/software/libc/manual/html_node/Notes-on-NSS-Configuration-File.html
- Linux `/proc/<pid>/{comm,cmdline,exe}` and `/proc/net/tcp` formats (proc(5)), `ip route`
  route types (`unreachable`) from iproute2 / busybox `ip`, iptables chain commands.
- busybox applet docs (ash, `udhcpc -b`, `printf`, `readlink`).
- ShellCheck 0.10.0 (`-s busybox`), downloaded from the project's GitHub releases into
  `~/.local/opt/shellcheck`.

## Tools

macOS (x86_64), `/bin/sh` (bash 3.2 in sh mode), `dash`, python3 for the test helpers,
ShellCheck 0.10.0. Run `sh os/system/tests/run.sh` to repeat the checks.

## Choices made where the spec was open

Each is also in `docs/cleanroom/QUESTIONS.md` where it needs an answer from the printer.

- No `wget`/`curl` on the printer: the print check uses Moonraker's own Python.
- No firewall on the image (confirmed by the spec side afterwards, QUESTIONS.md S2): hosts +
  nsswitch and `unreachable` routes do the work; the iptables layer only runs where iptables exists.
- `k2cam-m5001.cfg` is refused while the Creality modules are loaded, since they define M5001
  (QUESTIONS.md M1). `klipper-enable all` leaves it out.
- Wi-Fi without wifi-server: start the same `wpa_supplicant` and `udhcpc` commands the spec lists,
  only if they're not running, outside procd so stopping openk2 never drops Wi-Fi.
- Camera: the stock camera is only replaced when k2cam is in the bundle. The stock hotplug file is
  never edited: an override that runs after it (`61-openk2-camera`) stops cam_app and webrtc_local
  for 30 s after each plug event, and revert deletes it. (The first draft replaced `60-v4l` with a
  backup; dropped because a restored overlay copy would shadow a newer one from a firmware update,
  and because the stock file also makes the `main-video0` link.)
- Klipper includes: never added by install or switch, only by `klipper-enable` after the check;
  revert removes them; Klipper is never restarted.
- adbd: off entirely (USB too), since its init script can't do USB only.
- mdns: kept by default (slicers may look for it), `OPENK2_STOP_MDNS=1` stops it.
