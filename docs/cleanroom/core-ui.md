# K2 core orchestration, touchscreen and IPC bus

Clean-room behavioral spec for `master-server`, `display-server`, `audio-server`, `Monitor`, and the
IPC that ties every Creality daemon together and to Klipper. Rules for this folder are in
[README.md](README.md). The network side (web-server, app-server, upgrade-server, wifi-server,
log_main) is in [network-cloud.md](network-cloud.md). Camera and AI are in [camera-ai.md](camera-ai.md).

Unit observed: model F021, system version `1.1.7.0`, board `CR0CN200400C10`, Klipper
`09faed31-dirty`, OpenWrt 21.02, Linux 5.4.61 armv7. Printer idle the whole time (Moonraker
`print_stats.state` = `complete`). All facts are from 2026-10-15 unless a tag says otherwise.
Evidence tags (C1, C2, ...) are listed in section 13. "Inferred" marks anything not seen directly.

**Permission.** The printer's owner authorized this clean-room rewrite of his own printer's software,
for interoperability and a FOSS replacement. Excluded: copying Creality code or assets, secrets,
any bypass of authentication.

**Source tags** (from the clean-room process), shown in front of the evidence ids:

- **[O]** observed on the device: /proc, strace, logs, shm and queue metadata, ubus, Moonraker.
- **[I]** inferred from the original binary: strings, ELF imports, protobuf-c descriptors.
- **[F]** read from a firmware or config file: init scripts, shell helpers, printer.cfg, JSON configs.
- **[D]** from a standard or public document (SysV IPC and POSIX shm semantics, protobuf wire format).
- **[M]** from mainline open source: Klipper (API server, verify_heater, idle_timeout,
  filament_switch_sensor, pause_resume), Moonraker, LVGL 8, protobuf-c, OpenWrt procd and ubus.

Public anchors for the implementation team: Klipper `docs/API_Server.md` (socket framing, `info`,
`objects/subscribe`, `gcode/script`, `register_remote_method`) [M], Klipper `docs/Config_Reference.md`
[M], protobuf-c and the protobuf encoding guide [D], `msgsnd(2)`, `msgrcv(2)`, `shm_open(3)`,
`sem_overview(7)` [D], LVGL 8 fbdev and evdev drivers [M].

Redactions: device serial is `<device-id>`, MAC is `<mac>`, hostname is `<hostname>`. Account
nickname, Wi-Fi name, cloud task ids and user ids are left out.

## Contents

1. [Overview and IPC diagram](#1-overview-and-ipc-diagram)
2. [The IPC bus (shared by all daemons)](#2-the-ipc-bus-shared-by-all-daemons)
3. [master-server](#3-master-server)
4. [master-server and Klipper](#4-master-server-and-klipper)
5. [display-server](#5-display-server)
6. [audio-server](#6-audio-server)
7. [Monitor](#7-monitor)
8. [Monitor watchdog rules](#8-monitor-watchdog-rules)
9. [Print job lifecycle](#9-print-job-lifecycle)
10. [Prints started from Moonraker versus screen or Creality Print](#10-prints-started-from-moonraker-versus-screen-or-creality-print)
11. [Safety-relevant duties](#11-safety-relevant-duties)
12. [Open questions](#12-open-questions)
13. [Evidence](#13-evidence)
14. [What we did to the printer](#14-what-we-did-to-the-printer)
15. [Appendix A: protobuf schema](#appendix-a-protobuf-schema)

---

## 1. Overview and IPC diagram

`master-server` is the hub. Every other Creality daemon talks only to master-server, never to each
other, with one exception (app-server to webrtc). master-server is the only Creality process that
talks to Klipper. It uses Klipper's own API socket, not Moonraker. [O][I] (C1, C4, C9)

```
                        +-------------------------------------------+
                        |                Klipper (klippy.py)        |
                        |  /tmp/klippy_uds  (JSON + 0x03 framing)   |
                        +-----^-------------------------------^-----+
                              |                               |
             client "c440x"   |                               | client "Moonraker"
             bound at         |                               |
             /tmp/klippy_client                               |
                              |                        +------+------+
+-----------+   ubus   +------+--------------------+   |  Moonraker  |<-- Fluidd, Orca, k2ctl
| device_   |--------->|        master-server      |   |   :7125     |    (HTTP/WS)
| manager   | (camera, |  threads: DisplayManager,  |   +-------------+
| (ubus     |  udisk,  |  WebManager, appManager,  |
|  objects) |  laser,  |  WifiManager, AudioManager|----> /tmp/sys_sock (unix stream listener,
+-----------+  usb_*,  |  UpgradeManager,          |      fd also held by log_main)
               ethernet| controlManager, controlFsm|
                       |  KlipperRecv, KlipperCMD, |----> POSIX shm + named semaphores in /tmp/shm:
                       |  GcodeMacro, SysTransfer, |      device_state_shm (C struct, 1 MiB)
                       |  Peripheral, ListenSystem |      materail_box_shm (JSON, 1 MiB)
                       +-+---+---+---+---+---+---+-+      print_object_shm (JSON, 1 MiB)
     SysV msg queues     |   |   |   |   |   |   |        dev_maintain_shm (JSON, 1 MiB)
     (one pair each)     |   |   |   |   |   |   |
              +----------+   |   |   |   |   |   +-------------+
              |          +---+   |   |   |   +------+          |
              v          v       v   v   v          v          v
       display-server audio-  web-  app-  wifi-  upgrade-   (spare queues)
       fb0, event0    server  server server server server
       reads 4 shm    beep.sh  reads  reads  wpa_     reads
                      GPIO164  3 shm  3 shm  supplicant device_state_shm
                                       |
                                       +--> SysV queue --> webrtc (cloud video)

       Monitor: polls `ps -ef | grep <path>` every ~12.5 s, respawns with `sh -c "<path> &"`.
       cam_app: /tmp/delivery_socket100, shm main_ai_image / main_timelapse (camera spec).
```

Which process opens what, as seen in `/proc/<pid>/fd` [O] (C1):

| Process | shm segments | queues (reads) | sockets | other |
|---|---|---|---|---|
| master-server | all 4 | 11 of them, one per manager thread | `/tmp/klippy_client` (connected to `/tmp/klippy_uds`), `/tmp/sys_sock` (listener), ubus | inotify on the gcodes tree, pipe to itself |
| display-server | all 4 | its own inbox | none | `/dev/fb0`, `/dev/input/event0`, font file x4, inotify (1 file) |
| audio-server | none | its own inbox | none | none |
| app-server | device_state, materail_box, print_object | its own inbox | TCP (cloud) | |
| web-server | device_state, materail_box, print_object | its own inbox | TCP listeners | inotify |
| upgrade-server | device_state | its own inbox | none | |
| wifi-server | none | its own inbox | wpa_supplicant ctrl sockets | |
| Monitor | none | none | none | its log only |

No process uses dbus for this traffic. No POSIX message queues exist (`/dev/mqueue` is absent). [O] (C1, C2)

---

## 2. The IPC bus (shared by all daemons)

### 2.1 SysV message queues

20 SysV queues exist, mode 0666, created during boot. Each external daemon has one inbound queue
(master to daemon) and one queue it writes, which a dedicated master-server thread reads. Each
daemon drains its inbound queue at start-up (log line `The message queue has been emptied`) and
the queues survive daemon restarts. [O][F] (C2, C10, C12)

Keys are fixed numbers. The small daemons embed them as plain 32-bit constants. They look like
`ftok()` output (project id 1, device 5 = procfs) but no binary imports `ftok`, so treat them as
constants. Whether they change between boots is open, but constants make that unlikely. [O][I] (C2, C3)

| Key (hex) | Key (dec) | Reader | Writer(s) | Notes |
|---|---|---|---|---|
| `0x01054114` | 17121556 | display-server | master DisplayManager | origin 18 |
| `0x010540EE` | 17121518 | master DisplayManager | display-server, master internal | origin 56 from display |
| `0x01054110` | 17121552 | audio-server | master AudioManager | key embedded in audio-server |
| `0x010540E8` | 17121512 | master AudioManager | audio-server, master internal | key embedded in audio-server |
| `0x01054116` | 17121558 | web-server | master WebManager | origin 17 |
| `0x010540ED` | 17121517 | master WebManager | web-server, master internal | origin 58 from web |
| `0x01054115` | 17121557 | app-server | master appManager | origin 15 |
| `0x010540EB` | 17121515 | master appManager | app-server, master internal | origin 57 from app |
| `0x0105410F` | 17121551 | wifi-server | master WifiManager | key embedded in wifi-server |
| `0x010540E7` | 17121511 | master WifiManager | wifi-server | origin 51 from wifi |
| `0x01054113` | 17121555 | upgrade-server | master UpgradeManager | key embedded in upgrade-server |
| `0x010540EC` | 17121516 | master UpgradeManager | upgrade-server, master internal | key embedded in upgrade-server |
| `0x010540F0` | 17121520 | master controlManager | master manager threads | internal |
| `0x0114D06A` | 18141290 | master main thread | master | internal |
| `0x010540EF` | 17121519 | master thread `Appointment` | none seen | internal |
| `0x010540F1` | 17121521 | master thread `SysTransfer` | none seen | internal |
| `0x010540EA` | 17121514 | an unnamed master thread | none seen | internal |
| `0x01054117` | 17121559 | webrtc | app-server | edge to camera spec |
| `0x01054112` | 17121554 | none seen | none seen | spare |
| `0x01054118` | 17121560 | none seen | none seen | webrtc embeds this key too |

Reader and writer come from `/proc/sysvipc/msg` (`lspid` is the last sender's process, `lrpid` is the
last reader's thread id) mapped to thread names, plus the keys found as constants in the small
daemons. Pairing of display, web and app inboxes with their daemons is inferred from the origin codes
master logs per manager thread. [O][I] (C2, C3, C8)

### 2.2 Message framing

Every message has `mtype` = 1 [O]. SysV semantics per `msgsnd(2)` [D]. The message text is:

| Offset | Size | Field | Meaning |
|---|---|---|---|
| 0 | 4 | `origin` | little-endian u32, module code of the SENDER |
| 4 | 4 | `cmd` | little-endian u32, command number |
| 8 | 4 | `len` | little-endian u32, payload length in bytes |
| 12 | `len` | payload | protobuf-c message, or empty |
| 12+`len` | 4 | slack | not used. Senders pass size 16 + `len` to `msgsnd` |

Evidence: a 98-byte message to display-server had origin 18, cmd 327, len 82, and a protobuf
`NetworksInfo` starting at byte 12 (field 1 status, field 2 ip, field 3 ssid, field 5 signal), ending
at byte 94. Zero-payload messages are 16 bytes. Logs print `package len = 16 + len`. [O] (C5, C6)

- Senders use `IPC_NOWAIT`. A full queue drops the message. [O] (C5)
- Receivers block in `msgrcv` with type 0 and an 8208-byte buffer. Keep payloads at or below
  8192 bytes. [O] (C5)
- Payloads are protobuf-c messages from one shared schema (Appendix A). Strings are `bytes` fields
  that often carry fixed-size, NUL-padded C buffers (the ip field above is 32 bytes, mostly NULs).
  A replacement must accept trailing NULs in `bytes` fields and should send the same padding when
  talking to stock daemons. [O][I] (C5, C7)
- Many messages carry no payload. They mean "state changed, re-read shared memory" or "please
  answer". [O] (C5, C6)
- This corrects network-cloud.md 2.2: the header is 12 bytes plus 4 bytes of slack, and `origin` is
  the sender. It is consistent with every origin they list (for example wifi-server receives
  origin 11 = master WifiManager).

### 2.3 Module codes (origin values)

| Code | Module | Basis |
|---|---|---|
| 11 | master WifiManager | sends 8107 (wifi state) to DisplayManager and appManager after each 109 from wifi-server [O] (C6, C8) |
| 12 | master AudioManager | audio-server logs origin 12 [O] (C8) |
| 15 | master appManager | strace: appManager thread sent origin 15 to app-server [O] (C5) |
| 16 | master UpgradeManager | upgrade-server logs origin 16 [O] (C8) |
| 17 | master WebManager | strace [O] (C5) |
| 18 | master DisplayManager | strace [O] (C5) |
| 20 | master controller (`controlFsm`, `controlManager`) | strace: controlFsm broadcasts origin 20 [O] (C5) |
| 21 | master internal, unidentified (sends 5005, 8106) | logs [O] (C8) |
| 22 | master settings and file store (`SaveFile`) | sends 5001, 5011, 5015 after config writes [O] (C8) |
| 51 | wifi-server | [O] (C8) |
| 56 | display-server | [O] (C8, C11) |
| 57 | app-server | [O] (C8) |
| 58 | web-server | [O] (C8) |

audio-server and upgrade-server were not seen sending. Their codes are open (Q3).

### 2.4 Command numbers seen

Command numbers fall in ranges per destination: 1xx wifi-server, 2xx and 3xx display-server, 8xx
audio-server, 10xx and 11xx app-server, 16xx upgrade-server, 18xx web-server, 50xx master
broadcasts, 60xx to 61xx controller requests, 65xx app relays, 81xx wifi relays, 85xx material
and CFS. Display requests are even numbers and master answers with the next odd number. [O] (C6, C8, C11)

Meanings below are inferred from the log lines that follow each message. "x N" is how many times
it was seen in about 8 days of logs.

**display-server to master (origin 56):**

| cmd | Payload | Meaning | Answer |
|---|---|---|---|
| 200 | ~64 B | play a UI sound (tap). Master forwards origin 20 cmd 5007 to AudioManager, which sends 802 to audio-server | none |
| 302 | none | get versions | 303 (sys version, hw, model 1015, model string, deploy) |
| 304 | none | start-up sync, unknown | 305 |
| 306 | none | get device state | 307 |
| 326 | none | get network info | 327 (`NetworksInfo`), via WifiManager 8106, wifi-server 109, WifiManager 8107 |
| 328, 324 | none | unknown | |
| 330 | 4 B | get upgrade info (relayed to app-server as 6508) | |
| 334 | none | get current print work | 335 (`PrintWorkInfo`) |
| 336 | `DisControlPrint` | every user action that changes the printer (start, stop, temps, fans, moves, settings, Wi-Fi, CFS) | 5014 or 8512 results |
| 342 | none | get cloud user info (relayed to app-server as 6524, answer 6525) | 343 |
| 348, 366 | none | unknown | |
| 350 | none | get exclude-object list | 351 |
| 352 | none | get CFS material info | 353 |
| 354 | none | unknown CFS related | 355 |
| 362 | none | get CFS config | 363 (`MaterialBoxConfig` per type) |

**master to display-server (origin 18, or 11/15/20/22 relayed):**

| cmd | x N | Meaning |
|---|---|---|
| 307 | 116718 | device state changed, re-read `device_state_shm`. Mostly no payload. Sent several times per second while idle |
| 327 | 10047 | network info (`NetworksInfo`) |
| 305 | 8739 | unknown periodic |
| 353 | 4602 | CFS material changed, re-read `materail_box_shm` |
| 337 | 2666 | Wi-Fi connect result |
| 201 | 152 | command response text (auto-level values, tab separated) |
| 355, 363 | 137, few | CFS config answers |
| 367 | 101 | "SetPrinter" response, gcode download sync |
| 303, 321, 335, 343, 351 | few | answers listed above, 321 = time-lapse setting |

**Controller requests and broadcasts inside master (useful to name, not on the external bus):**
6000 start print from screen, 6002 start print from web, 6010 stop print, 6022 set light, 6066 to
6069 pressure advance, smooth time and related, 6126 retry CFS, 8500 color map (T1A=T1D style),
8501 and 8512 command results, 8511 CFS status, 5001 settings changed, 5007 sound, 5008 print
finished, 5009 periodic tick, 5014 print state push (about 1000 per day), 5024 periodic, 8507
material database synced. [O] (C8, C14)

**Other daemons:** wifi-server sends 103, 105 (connect answer), 109 (Wi-Fi state, about every 30 s).
web-server sends 1802 (`WebControlPrint`), 1832, 1845. app-server sends 1002, 1115, 1136, 1139,
1152, 1155. master sends 802 to audio-server, 1602 and 1605 to upgrade-server, 1819 and 1835 to
web-server, 1006 and 1109 to app-server. [O] (C8, network-cloud.md)

### 2.5 Shared memory

POSIX shm in `/tmp/shm` (`/dev/shm` is a symlink to it). Each segment is 1 MiB, created by
master-server, and guarded by a POSIX named semaphore `/tmp/shm/sem.<name>` (16-byte glibc
semaphore files). Readers take the semaphore, copy, release. [O] (C1, C13)

| Segment | Semaphore | Format | Mapped by |
|---|---|---|---|
| `device_state_shm` | `device_state_sem` | packed binary C struct, about 28.6 KB used | master (writer), display, web, app, upgrade |
| `materail_box_shm` (sic) | `materail_box_sem` | NUL-terminated JSON text | master (writer), display, web, app |
| `print_object_shm` | `print_object_sem` | NUL-terminated JSON | master (writer), display, web, app |
| `dev_maintain_shm` | `dev_maintain_sem` | NUL-terminated JSON | master (writer), display |
| `main_ai_image`, `main_timelapse` | same names | 1 byte flags | cam_app (camera spec) |

**`materail_box_shm` JSON** [O] (C13): top keys `rackMaterial` (external spool: `attach`, `selected`,
`rfid`, `editStatus`, `filamentId`, `color` as `#0RRGGBB`, `brand`, `name`, `materialType`,
`minTemp`, `maxTemp`, `pressure`, `maxVSpeed`) and `Material` (`state`, `filament`, `auto_refill`,
`same_material` as a list of lists of strings, `enable`, `tnn_map` like `{"T1A":"T1C"}`, and
`info[]` per CFS unit with `boxID`, `state`, `filament`, `version`, `sn`, `temperature`,
`dry_and_humidity`, `type`, `ac`, `uuid[12]` ints, and `list[4]` slots with `materialId`, `state`,
`times`, `remainLen`, `editStatus`, `rfid`, `filamentId`, `color`, `brand`, `name`,
`materialType`, `minTemp`, `maxTemp`, `pressure`, `maxVSpeed`, `scrap`). Numbers in strings stay
strings. master rewrites it about every 10 s (`updateToFileAddShm`).

**`print_object_shm` JSON**: `{"current_object": null|name, "excluded_objects": [], "objects": []}`,
the Klipper `exclude_object` status.

**`dev_maintain_shm` JSON**: groups `calibrate` (`cut_calibration`, `shaper_calibrate`,
`belt_tensioning`), `routine_maintenance` (`motion_mechanism_lubrication`, `camera_maintenance`,
`fan_inspection`), `machine_wear_parts_replacement` (`nozzle`, `cut`, `machine_teflon_tube`,
`wipe_mouth_strip`, `air_filter`), `cfs_wear_parts_replacement` (`cfs_teflon_tube`,
`cfs_desiccant`). Each item is `{cur_value, threshold, timeout}`.

**`device_state_shm` layout** (observed offsets, version `1.1.7.0`, C13). A replacement master must
write this layout byte for byte while any stock reader remains. Fields not listed are not decoded.

| Offset | Size | Content |
|---|---|---|
| 0x000 | 32 | system version string `1.1.7.0` |
| 0x020 | 4 | small int, 1 observed |
| 0x044 | 64 | hardware version `CR0CN200400C10` |
| 0x084 | 32 | string `0` |
| 0x0A4 | ~256 | URL string `www.creality.com` |
| 0x1A8 | 32 | model string `F021`, preceded by an int at 0x1A4 |
| 0x1D4 | 32 | `<device-id>` |
| 0x1F4 | 32 | `<mac>` without colons |
| 0x214 to 0x26C | | binary fields (one is 100) |
| 0x264 | 32 | time zone `UTC-07:00` |
| 0x29C | 64 | `<hostname>` |
| 0x2E0 | ~64 | cloud account nickname |
| 0x4F4 to 0x1CF8 | 0x40 each | table of 98 Klipper macro names, one per 64-byte slot, each with a 4-byte value in front (inferred: run state of that macro). Starts with `xyz_ready`, `_IF_HOME_Z`, then `PRINTER_PARAM`, `LOAD_MATERIAL*`, `START_PRINT`, `PAUSE`, `RESUME`, `CANCEL_PRINT`, `BOX_*`, ends with `MATERIAL_CHECK` |
| 0x3771 to 0x3AD3 | | binary block (floats, inferred positions and temperatures) |
| 0x37AC | ~1 KB | bed mesh JSON `{"probed_matrix":[[...]]}` |
| 0x3BAC | | probe type `prtouch_v3` |
| 0x3FC0 to 0x5620 | ~0x14C per slot | CFS slot records: material id, name, type, vendor, color `#0RRGGBB`, pressure advance string, a percentage, then per-unit `connect` state strings |
| 0x68D4 | | gcode root `/mnt/UDISK/printer_data/gcodes` |
| 0x6B90 | | string `333333`, then a JSON-ish array of 20 zeros |

### 2.6 Other channels

| Channel | Owner | Peers | Content |
|---|---|---|---|
| `/tmp/klippy_uds` | Klipper | master-server (bound as `/tmp/klippy_client`), Moonraker | Klipper API JSON (section 4) |
| `/tmp/sys_sock` | master-server, unix stream listener, thread `ListenSystem` | unknown client | text commands, a `console` keyword, recv timeout (inferred remote debug). log_main holds the same listening fd because master started it and the fd was inherited [O] (C1, C16) |
| ubus | `device_manager` provides objects `camera`, `ethernet`, `laser`, `udisk`, `usb_keyboard`, `usb_rfid` (methods `status`, `set_state`) | master thread `Peripheral` subscribes | hot-plug state, for example `udisk` `{"udisks":{"udisk_0":{"mount":0,"path":""}}}` [O] (C16) |
| inotify | master | | recursive watch on `/mnt/UDISK/printer_data/gcodes` (create, delete, move, close-write) to keep the local file list [O] (C17) |
| `/tmp/load_done` | display-server touches it after start-up | boot animation, `/etc/init.d/app` stress-test path | "UI is up, stop boot animation" [O][F] (C11, C12) |
| `/tmp/cx_print_id.json` | master (inferred) | web, app | `{"print_id": "<epoch.frac>"}` for the current job |
| `/tmp/creality/original/` | master | web-server serves it via `/usr/share/frontend/downloads` | current print image `current_print_image.png` |
| `/tmp/.mcu_version`, `/tmp/.485_mcu_version`, `/tmp/.cam_version` | mcu_update, cam scripts | display, master read | JSON version info |
| `/mnt/UDISK/creality/userdata/config/system_config.json` | master (SaveFile) | display reads | device_info and user_info settings (sound, light, theme, self test, time zone, server region) |
| `/mnt/UDISK/creality/userdata/history/print_history_record.json` | master | display, web, app | print history list (`id`, `filename`, `size`, `ctime`, `starttime`, `startway`, `usagetime`, `usagematerial`, `printfinish`, `thumbnail`, `filemd5`, `ismulticolor`, `iswaitbedsteady`) plus `humbnail/<id>.png` |
| `/mnt/UDISK/creality/userdata/fault_code/fault_code_info.json` | master | display | fault history `list[]` of `dateTime`, `time`, `code`, `error`, `msg`, `value`, `isProcessed` |

---

## 3. master-server

### Purpose

Owns printer state for all Creality daemons. It is the only Klipper client among them. It turns
screen, LAN (web-server) and cloud (app-server) commands into Klipper calls, runs the pre-print
sequence, keeps history, fault codes, CFS material data, maintenance counters and settings, and
starts helper programs (AI engine, captures, log uploader). [O] (C1, C4, C8, C14)

### Lifecycle

- Started by `/etc/init.d/app` under procd with only `HOME=/root` in the environment (plus kernel
  command line variables inherited from init). procd does not respawn it. Monitor does. [F] (C12)
- On start it creates or opens the four shm segments and semaphores, the SysV queues, binds
  `/tmp/klippy_client`, connects to `/tmp/klippy_uds`, registers with ubus, starts its threads, and
  begins the Klipper handshake (section 4). [O] (C1, C4)
- 24 threads when idle: `WifiManager`, `WifiRun`, `DisplayManager`, `AudioManager`, `appManager`,
  `WebManager`, `UpgradeManager`, `controlManager`, `Appointment`, `SysTransfer`, `Peripheral`,
  `ListenSystem`, `memCheck`, `GetGcode`, `KlipperRecv`, `KlipperCMD`, `controlFsm`,
  `AutoGetGcode`, `GcodeMacro`, plus unnamed workers. Extra workers appear during prints. [O] (C1)
- RSS about 41 MB. CPU time is high (7.5 h over 8 days) because it parses every Klipper status
  update at 4 Hz. [O] (C1)

### Interfaces

All of section 2, plus Klipper (section 4), plus programs it runs with `system()`/`popen()`:
`ai_engine <args> --user_data_dir=/mnt/UDISK --print_id=... --current_layer=N`, `ai_capture`,
`capture`, `ffmpeg` (BMP to JPEG), `nozzle_cam_power.sh`, `chamber_cam_power.sh`, `/usr/bin/report.sh`
(starts log_main), `get_sn_mac.sh`, `7z` (log export), `SERVER_NUM=N /etc/init.d/webrtc restart`,
`echo part|all | nc -U /var/run/wipe.sock` (factory reset), `screen.sh on|off`. The string
`/etc/init.d/klipper restart` is present (inferred: used by a restart-Klipper command). [O][I] (C9, C14)

### Behavior and timings

- Sends `307` to display-server many times per second and `1819` to web-server every 1 to 3 s.
  These are change notifications. Clients re-read `device_state_shm`. [O] (C5, C6)
- Rewrites `materail_box_shm` and the matching file about every 10 s and on change. [O] (C8)
- Writes a `[Heartbeat]` block to its log about every 30 minutes with port, state, progress,
  layer, fault code and cloud link state. [O] (C8)
- Keeps device state codes (log `user change dev state = N`): 0 idle, 1 printing, 2 paused,
  3 complete, 5 cancelled, 10 start requested (pre-print running), 13 stopping. Mode (`dev mode`):
  0 none, 1 local SD print. [O] (C14)
- Validates every gcode before printing: model string from the file must match the printer
  (`Creality K2` vs `F021`), nozzle diameter, max height 270 mm, bed max 115 C, extruder max 390 C,
  source slicer. It extracts thumbnails, target temperatures, material type, colors and ids,
  layer height and the slicer task id from the gcode header. [O] (C14)

### Dependencies

Klipper with Creality's extras (box, prtouch_v3, motor_control, filament_rack, pause_resume
extensions). device_manager on ubus. `/mnt/UDISK` mounted. [O] (C4, C16)

### Errors and quirks

- Leaks file descriptors to children. log_main holds master's `/tmp/sys_sock` listener and its
  inotify fd. [O] (C1, C17)
- The CFS `materail` misspelling is part of the interface (shm and semaphore names). [O] (C1)
- Writes Chinese-language log lines for gcode validation. Log level `DBG` shows every Klipper
  command it sends (`send klipper cmd = {...}`). [O] (C14)

### What a drop-in replacement must do

1. Keep the names and keys: shm names, semaphore names, queue keys, `/tmp/klippy_client`,
   `/tmp/sys_sock` if anything uses it.
2. Speak the queue framing and protobuf schema to whichever stock daemons stay. Answer every
   display request in 2.4 or the stock UI will hang on spinners.
3. Write `device_state_shm` in the exact layout while stock display, web, app or upgrade servers
   run. Replace readers and writer together if possible, it is cheaper than matching the struct.
4. Connect to Klipper as a webhooks client, subscribe, track `print_stats`, run the pre-print
   sequence (section 9) or hand it to a Klipper macro, and keep history and fault files.
5. Be found by Monitor: the process command line must contain `/usr/bin/master-server`, or Monitor
   must be replaced at the same time.

### Open questions

See Q1 to Q6, Q9, Q10.

---

## 4. master-server and Klipper

- master-server talks to Klipper directly on `/tmp/klippy_uds` (Klipper API server, JSON objects
  each ended by byte 0x03, as in Klipper `docs/API_Server.md` [M]). Its socket is bound to the path `/tmp/klippy_client`. Klipper logs it as
  `webhooks client N: {'program': 'c440x', 'version': '1.1.7.0'}`. It does not use Moonraker.
  Moonraker is a separate client on the same socket. [O][I] (C4, C9)
- Request form: `{"id": <int>, "method": "<name>", "params": {...}}`. Ids are large integers
  derived from a time counter. master matches replies by id (`delete gcode cmd = <id>`). [O] (C14)
- Methods named in the binary: `info`, `objects/list`, `objects/query`, `objects/subscribe`,
  `gcode/script`, `gcode/subscribe_output`, `register_remote_method`, `list_endpoints`,
  `shakehands` (handshake), plus Creality Klipper extensions seen on the wire:
  `gcode/fast_script` (used for `SET_PIN PIN=LED VALUE=x`), `filament_conflict_check`
  (`{"printing_method":"cfs"}`, answer `{"conflict":false,"extruder":false,"five_way":false}`),
  `platform_board_state_get`, `pause_resume/pause`, `pause_resume/resume`, `pause_resume/cancel`,
  `pause_resume/cancel_continue_print`, `pause_resume/check_continue_print_state`,
  `pause_resume/set_print_first_layer`, `fast/response`, `breakheater`. [O][I] (C9, C14)
- Remote method names in the binary next to `register_remote_method`: `shutdown_machine`,
  `reboot_machine`, `pause_job_queue`, `start_job_queue`, `timelapse_newframe`,
  `timelapse_saveFrames`, `timelapse_render`, `get_mesh`. Inferred: master registers some of these
  so Klipper macros can call it. Not confirmed (Q6). [I] (C9)
- Subscription: status updates arrive every 250 ms (`process_status_update`). Objects seen in the
  stream: `mcu`, `mcu nozzle_mcu`, `mcu rpi`, `system_stats`, `toolhead`, `extruder`,
  `heater_bed`, `temperature_sensor mcu_temp`, `temperature_sensor chamber_temp`,
  `temperature_fan chamber_fan`. Strings show it also reads `print_stats`, `virtual_sdcard`,
  `webhooks`, `gcode_macro *` (every macro, capped by a fixed table), `exclude_object`, `box`,
  `filament_rack`, `filament_sensor`, `filament_sensor_2`, `belt_mdl mdlx|mdly`, `motor_control`,
  `axis_twist_compensation`, `probe`, `prtouch_v3`, `bed_mesh`, `heater_generic chamber_heater`,
  `heater_bed_0..2`. Inferred: it subscribes to everything from `objects/list`. The exact
  subscribe request was not captured because master started before the oldest klippy log (Q5). [I] (C9)
- Gcode output: it subscribes to gcode output and parses `// ...` response lines (probe results,
  PID results, fan feedback, `[PROBE_STEP_INFO]`, JSON fault codes with `code`, `msg`, `values`).
  Lines that are not JSON are logged as `get json fail`. [O][I] (C9, C14)
- Klipper state handling: `Klipper state: Disconnect`, `Shutdown`, `ready`, `startup`, `error`,
  plus `Lower computer starts` and `Printer halted` messages. [I] (C9)

---

## 5. display-server

### Purpose

The touchscreen app. LVGL 8, 480x800 portrait panel used rotated, `/dev/fb0` and
`/dev/input/event0`. Screens and assets are mapped in [../touchscreen-ui.md](../touchscreen-ui.md)
and `re/ui-map.md`. It has no network sockets. It reads state from shm and talks to master over
its queue pair. [O] (C1, earlier map 2026-09-10)

### Lifecycle

- Started by `/etc/init.d/app`, restarted by Monitor. [O][F] (C10, C12)
- Start-up sequence seen on restart at 21:34:41 [O] (C10, C11):
  1. Opens the log, drains its inbound queue.
  2. Runs `mkdir -p` on the log dir.
  3. If the root-access agreement file exists, logs `has rootagree file, start the S50dropbear
     server` and runs `/etc/init.d/dropbear restart`. This restarts SSH every time the UI starts.
  4. Sends requests 302, 304, 306, 334, 350, 352, 362, 354, 326, 330, 336 (empty), 348, 342 to
     master within about 1 s, and handles the answers (version, print work info, CFS config).
  5. Starts a file-info thread and an inotify watch.
  6. Runs `ip -j address` and `screen.sh on` (panel on via `/sys/kernel/debug/dispdbg`).
  7. Touches `/tmp/load_done` about 9 s after start (boot animation off).
- 8 threads. RSS about 32 MB. [O] (C1)

### Interfaces

- In: queue `0x01054114`, shm (all four, read), `system_config.json`, history and fault files,
  `/mnt/UDISK/creality/userdata/cloud/user_info.json` and avatar, `F021_material_database.json`,
  gcode thumbnails. [O] (C1, earlier map)
- Out: queue `0x010540EE` with origin 56 (commands in 2.4), shell helpers: `screen.sh on|off`,
  `brightness.sh <0..100>`, `beep.sh <seconds>`, `mcu_reset.sh`, `nozzle_cam_power.sh`,
  `get_sn_mac.sh board`, `/etc/init.d/dropbear restart`. [O] (C11)
- User actions become one `DisControlPrint` (Appendix A) in cmd 336. Seen: start print
  (`print` = `MutableTypeData{int_v: 0, bytes_v: <full gcode path>}`, 85 bytes), stop or dismiss
  (`printCtr` = 1, 2 bytes), light, clear fault code. [O] (C14, C15)

### Behavior and timings

- Idle blanking: runs `screen.sh off` and later `screen.sh on` on touch. `screensaver` and
  `screen_value` in `system_config.json` set the timeout and brightness. [O] (C11)
- Re-reads shm after each 307 or 353. [O] (C6)
- The UI tap sound is a 200 message to master, not a local beep. [O] (C8)

### Errors and quirks

- `printCtr` = 1 means "stop" while printing and "dismiss finished job" when complete (master then
  sends `SDCARD_RESET_FILE` and state goes to 0). [O] (C14)
- The dropbear restart on UI start drops nothing in practice (existing sessions survived), but a
  replacement should not copy it.

### Panel power on this kernel (2026-10-16, openk2 running, idle printer)

- `screen.sh off` does NOT darken the panel. After it, `/sys/class/disp/disp/attr/sys` still shows
  `lcd output backlight(204)` at 58 fps, both with k2screen running and with k2screen stopped
  (SIGSTOP). [O]
- `brightness.sh 0` does: the same line reads `backlight(  0)`, and `brightness.sh 80` brings it
  back to `backlight(204)` at once. `brightness.sh` with no argument reads the level back (0..100).
  Levels 1..9 all map to PWM 25, 100 to 255, the rest linearly. [O][F]
- So the working blank is the backlight at 0, and the working wake is the user's brightness again.
  The stock `screen.sh on|off` pair can stay in the wake path (harmless), but it is not a blank.
- There is no `/sys/class/backlight`; the backlight is only reachable through `brightness.sh`
  (debugfs `dispdbg`). [O]

### What a drop-in replacement must do

Own fb0 and event0 alone, implement idle blanking and wake, touch `/tmp/load_done` after start,
and use the IPC above or a different backend (k2ctl). Its command line must contain
`/usr/bin/display-server` while stock Monitor runs.

---

## 6. audio-server

### Purpose

Plays UI sounds. The K2 has no sound card (`/proc/asound/cards`: no soundcards). Sounds are beeps
on a buzzer at GPIO 164 driven by `/usr/bin/beep.sh <seconds>` (sysfs GPIO, clamps 0.1 to 30 s).
[I][F] (C18)

### Interfaces

- In: queue `0x01054110`, cmd 802 from origin 12. Payload empty or a protobuf with a list of beep
  durations (`VoiceCommands.beep`, repeated float) or an audio file path (`VoiceCommands.Audio`).
  Log: `beep size = 5`. Master sends 802 after receiving 5007 internally (from a display 200 tap
  or an event). [O][I][F] (C8, C18)
- Out: queue `0x010540E8` (not seen used).
- It keeps a voice buffer queue and drops sounds when full (`voice buffer queue is full`). [I][F] (C18)

### Lifecycle

Started by `/etc/init.d/app`. On SIGTERM it logs `Got signal name Terminated, num 15; exiting ...`.
Monitor restarted it 7 s after `killall audio-server`. The new instance inherited Monitor's log as
fd 3. 5 threads. [F] (C12)

### What a drop-in replacement must do

Read the queue, run `beep.sh` for each requested duration in order, honor `sound_sw` and
`sound_size` from `system_config.json` (inferred), never block the queue reader.

---

## 7. Monitor

### Purpose

Watchdog for the Creality daemons and the two webrtc programs. It has no IPC with them. It only
looks at the process list and restarts. [O] (C1, C10)

### Lifecycle

Started last by `/etc/init.d/app`. 4 threads. Logs to `Monitor.log` with lines
`[<time>]-[WRN]-[<tid>]-[monitor.c:120] <<restart command>> process restart !!!`. [O][F] (C10, C12)

### Interfaces

Shell only: `sh -c "ps -ef | grep <pattern> | grep -v grep | wc -l"` for each watched program,
and `sh -c "<restart command>"`. Reads `system_config.json` `user_info.agree_privacy` for log_main
(inferred from strings). [O] (C10)

Details are in section 8.

---

## 8. Monitor watchdog rules

Observed with strace on Monitor for 12 s, 25 s and during a forced display-server restart [O] (C10):

1. One loop. It sleeps 1 s ten times, then checks each program in a fixed order. One full cycle is
   about 12.5 s (cycle starts seen at 21:35:15.99 and 21:35:28.58).
2. Check order and match pattern (pattern is passed to `grep` as a regular expression against the
   full `ps -ef` line, which in busybox is the full command line):

   | Order | Pattern | Restart command |
   |---|---|---|
   | 1 | `/usr/bin/master-server` | `/usr/bin/master-server &` |
   | 2 | `/usr/bin/wifi-server` | `/usr/bin/wifi-server &` |
   | 3 | `/usr/bin/audio-server` | `/usr/bin/audio-server &` |
   | 4 | `/usr/bin/app-server` | `/usr/bin/app-server &` |
   | 5 | `/usr/bin/display-server` | `/usr/bin/display-server &` |
   | 6 | `/usr/bin/upgrade-server` | `/usr/bin/upgrade-server &` |
   | 7 | `/usr/bin/web-server` | `/usr/bin/web-server &` |
   | 8 | `/usr/bin/webrtc\ ` (path plus a space, so `webrtc_local` does not match) | `/etc/init.d/webrtc restart` |
   | 9 | `/usr/bin/webrtc_local` | `/usr/bin/webrtc_local &` (inferred, not seen) |
   | 10 | `/usr/bin/log_main` | `/usr/bin/report.sh restart`, inferred only when privacy is agreed |

3. Restart condition: the count is 0 (inferred: a running instance gives 1 and no restart). Whether
   a count above 1 triggers anything is open (Q7). Monitor never kills anything.
4. Restart is `system("<path> &")`. The child gets Monitor's environment (`HOME=/root`, kernel
   command line variables, `SHLVL=2`) and inherits Monitor's open log file as fd 3. [O][F] (C10, C12)
5. Latency from death to restart is 0 to 12.5 s depending on the cycle phase. Seen: 2.6 s for
   display-server, 7 s for audio-server. [O][F] (C10, C12)
6. Each restart writes one WRN line. History shows wifi-server restarted every ~31 s for long
   stretches on some boots, web-server 78 times, display-server 6 times, master-server once, and
   webrtc via its init script. [O] (C10)

**Why the web-server wrapper failed (inferred):** a shell wrapper at `/usr/bin/web-server` that
`exec`s a binary at another path leaves no process whose command line contains
`/usr/bin/web-server`. Monitor counts 0 every cycle and starts another wrapper and another
server each time, without killing the old ones. Memory runs out after enough cycles. Any
replacement must keep a process whose argv contains the exact path, or replace Monitor.

**Side effects to know:** any command line that contains a watched path also counts. A
`strace /usr/bin/display-server` or `tail -f /usr/bin/master-server.log` would hide a dead daemon.

---

## 9. Print job lifecycle

Reconstructed from master-server logs of real prints on 2026-10-07 (screen start), 2026-10-07,
2026-10-10 and 2026-10-15 (Creality Print / web start), and the 2026-10-10 screen stop. No print
was started during this work. [O] (C14, C15)

### 9.1 Start from the screen

1. User picks a file in `ui_screen_FileManage` / `ui_screen_Preview` and taps print.
2. display-server sends cmd 336 with `DisControlPrint.print` = `MutableTypeData{int_v: 0,
   bytes_v: "/mnt/UDISK/printer_data/gcodes/<file>.gcode"}`. Inferred: a multi-color job sends the
   slot mapping first or inside `multiColorPrint` (113). [O] (C15)
3. DisplayManager logs `Display: Start print operation detected` and `dis set start print`, and
   forwards cmd 6000 (origin 18, 83-byte payload) to controlManager. [O] (C15)
4. controlManager: `control start print file`, checks the file exists. [O] (C15)
5. KlipperCMD sends `gcode/script BOX_ENABLE_CFS_PRINT ENABLE=1`, then the CFS map
   `BOX_MODIFY_TN T1A=T1D` (one pair per used tool), then `filament_conflict_check`
   `{"printing_method":"cfs"}`. After each, master sends 8512 / 8501 result messages back to the
   requesting manager, which the screen shows as `Control Print result = 1`. [O] (C14, C15)
6. With no conflict: state 10, start time recorded, `start print cmd origin = 18`. [O] (C15)

### 9.2 Start from Creality Print or the device socket

Same as 9.1 from step 4, except the request is `WebControlPrint.print` (bytes, the path) in cmd
1802 from web-server, master logs `web control start print local gcode`, and controller cmd is 6002
with origin 17. [O] (C14) For cloud starts, app-server sends `AppControlPrint` and the same path
follows (inferred from schema, not seen).

### 9.3 Pre-print sequence (controller, both sources)

Seen on 2026-10-07 23:30 and 2026-10-10 10:55 (identical), times from the 10-10 run [O] (C14):

| t (s) | Klipper call | Note |
|---|---|---|
| 0 | (file parse) | delete old time-lapse and AI images, read gcode header, validate, write thumbnails, history entry `Upload Print History Record` |
| 1 | `WAIT_TEMP_END`, `M220 S100 SAVE1`, `M221 S100 SAVE1`, `pause_resume/cancel_continue_print`, `M106 S0` | prepare step array `[1,2,3,4,100]` (or `[1,9,2,3,4,5,100]` with bed-stabilize wait) mirrored into shm for the screen's progress steps. State 1, mode 1 |
| 4 | `G28 X Y` | |
| 14 | `ZDOWN` | |
| 45 | `SET_POSITION Z=270.000000`, `BOX_MOVE_TO_SAFE_POS` + `M400` | |
| 50 | `SAFE_MOVE_Z STA=1 DIS=-250.000000 SPD=6.000000 RDO=2` | |
| 103 | `SET_POSITION Z=20.000000`, `platform_board_state_get` | |
| 148 | `SET_CHAMBER_FAN`, `M104 S140`, `M140 S<bed>`, `PRINT_TEMP_SET EXTRUDER_TEMP=<t> BED_TEMP=<b>` | temps from the gcode header |
| 148 | `G28 Z` | step 3 done |
| 156 | `NOZZLE_CLEAR` | |
| 257 | `PRINT_TEMP_SET ... WAIT_TEMP=1` | |
| 447 | `NEXT_HOMEZ_NACCU`, `G28 Z` | step 4 done |
| 471 | `M221 S100`, `SET_PRESSURE_ADVANCE ADVANCE=<pa>`, `SET_PRESSURE_ADVANCE SMOOTH_TIME=<st>`, `PRINT_PREPARED` | PA from the material record |
| 471 | `SDCARD_PRINT_FILE FILENAME='<file>'` | Klipper starts the file. `print_stats.state` becomes `printing` about 4 s later |

The binary also contains optional steps that were off on this unit: `CX_ROUGH_G28`,
`ACCURATE_G28`, `BED_MESH_CALIBRATE`, AI foreign-body, camera-dirty and plate-missing checks,
flow PA/EM calibration with the nozzle camera, first-layer scan (`FIRST_FLOOR_PRINT=True` appended
to the start command), bed-stabilize wait. Each has "canceled by user" and "abnormal, cancel or
resume print" branches. [I] (C9)

### 9.4 During the print

master follows `print_stats` and logs `print state = printing|paused|complete|cancelled|standby`.
Klipper's own pause (for example CFS runout) moves state to 2 without any master command. Resume
from Klipper moves it back to 1. AI detection runs about every 25 layers or minutes per settings
(`pasta detect`), using `ai_engine` (camera spec). [O] (C14)

### 9.5 Stop from the screen

2026-10-10 12:37:38 [O] (C14):

1. display 336 `printCtr` = 1. DisplayManager `Display: Print stop operation detected`,
   `dis set print control = 1`, forwards 6010 (origin 18).
2. controller `control stop print file`, state 13.
3. Klipper: `fast/response`, then `pause_resume/cancel`.
4. 3 min later `breakheater`. `print_stats` reached `cancelled` at 12:42:47, state 5, mode 0.

### 9.6 Finish and dismiss

On `complete`: `Print Finish`, mode 0, state 3, display gets 5008, master sends `M220 S100 SAVE1`,
`M221 S100 SAVE1`, `BOX_ENABLE_CFS_PRINT ENABLE=1`. When the user dismisses on the screen
(`printCtr` = 1 again): state 0, `SDCARD_RESET_FILE`, `print_stats` goes to `standby`. [O] (C14)

### 9.7 Needs a live print to confirm

- The exact 336 payload for a multi-color screen start and whether a separate 85xx message carries
  the slot map.
- Pause and resume from the screen (Klipper method `pause_resume/pause|resume` or gcode).
- How the screen shows prepare steps (which shm offsets hold the step array).
- The full Klipper subscribe request (needs a master-server restart, which is out of bounds here).

---

## 10. Prints started from Moonraker versus screen or Creality Print

| Aspect | Screen | Creality Print / device socket | Moonraker (Fluidd, Orca, k2ctl over 7125) |
|---|---|---|---|
| Entry | display-server 336 | web-server 1802 (cloud: app-server) | Moonraker sends `SDCARD_PRINT_FILE` to Klipper directly |
| Daemons involved | display, master, Klipper | web, master, Klipper | Moonraker, Klipper. master only observes |
| Gcode validation (model, nozzle, height, temps) | yes | yes | no |
| CFS `BOX_ENABLE_CFS_PRINT`, `BOX_MODIFY_TN` map, `filament_conflict_check` | yes | yes | no, unless the gcode or a macro does it |
| Pre-print sequence (9.3: homing, Z reference, nozzle clean, temps, PA) | master | master | only what the file's `START_PRINT` and Klipper macros do |
| Thumbnails, history entry, time-lapse reset, AI image cleanup | master | master | inferred: master notices `printing` with no pending start (`fluidd start = 1`) and records it. Logs only show `fluidd start = 0` (Q8) |
| Cloud report (`localPrint` with thumbnail) | app-server | app-server | inferred same as above |
| Screen progress | full | full | from shm, prepare steps absent |

The string `fluidd start print file = %s` and the log field `fluidd start = 0` show master has a
separate path for prints it did not start. [O][I] (C9, C14)

---

## 11. Safety-relevant duties

"Klipper covers it" means stock Klipper config or Creality's Klipper modules do it without
master-server. Config rows are [F] (C19) checked against mainline Klipper behavior [M]. Log-based rows are [O] (C14).

| Duty | Who does it now | Klipper covers it? |
|---|---|---|
| Heater runaway and heating-gain checks [F][M] | Klipper `verify_heater extruder` (gain time 60 s) and `verify_heater heater_bed` (180 s, hysteresis 10) | yes |
| Hotend fan while hot [F][M] | Klipper `heater_fan hotend_fan` | yes |
| Chamber fan by temperature [F][M][O] | Klipper `temperature_fan chamber_fan` | yes. master also sends `SET_CHAMBER_FAN` before prints and `M141`/chamber temps from the gcode |
| Heaters off after stop [O] (C14) | master sends `breakheater` (a Creality Klipper method) about 3 min after cancel. `END_PRINT` in `CANCEL_PRINT` also runs | partly. A Moonraker cancel runs `CANCEL_PRINT` (`END_PRINT`) only |
| Idle heater timeout [F][M] | Klipper `idle_timeout` is set to 99999999 s, so effectively off | no. Nothing found that turns heaters off on long idle besides the master stop path (Q9) |
| Nozzle filament runout [F][M][O] | Klipper `filament_switch_sensor filament_sensor`, `pause_on_runout: true`, runout gcode `BOX_CHECK_MATERIAL_REFILL` | yes. Seen 2026-10-08 00:18: Klipper paused by itself, master only recorded state 2 and fault code 2839 |
| CFS errors (jams, empty slot, RFID) [O] (fault file) | Creality `box` module in Klipper raises fault codes and pauses | yes for pausing. master turns codes into popups and `fault_code_info.json` |
| Fault code display and acknowledgement [I][O] | master parses JSON fault lines from Klipper output, writes the fault file and shm popup fields, screen shows them, user clears (`clearFaultCode`) | no. Without master the codes only appear in Klipper output and `klippy.log` |
| Power-loss resume [I][O][F] (C9, C14, C19) | Creality Klipper keeps power-loss state (`print_stats.power_loss`, `z_pos`, EEPROM `bl24c16f`, `CLEAR_EEPROM_INFO` on cancel). master checks at start (`GetPowerLossState`, `pause_resume/check_continue_print_state`), asks the user, then sends `SDCARD_PRINT_FILE FILENAME="<file>" ISCONTINUEPRINT=True` or `pause_resume/cancel_continue_print` | state is stored by Klipper. The prompt and resume command need master or a replacement. master also clears any stale resume at each new start |
| Pre-print homing and Z reference [O] (C14) after power-on (`ZDOWN`, `SAFE_MOVE_Z`, `SET_POSITION Z=270`) | master sequence 9.3 | no. A Moonraker-started print relies on the file's `START_PRINT` macro. Risk of an unhomed or wrong Z reference if the macro assumes master did it (Q11) |
| Gcode compatibility check [O] (C14) | master | no |
| Bed stabilize wait, nozzle clean [O] (C14) | master | no |
| AI checks [I][O] (spaghetti, foreign body, plate missing, waste chute) and pause on detection | master with ai_engine | no |
| Self-test / first-run wizard [I] | display-server screens and master (`self_test_sw`, `enableselftest`) | no |
| Door or lid sensing [I][F] | not found in master, display or Klipper config on this unit | n/a |
| Material guard [F] | Klipper `material_guard.cfg` (`_MATERIAL_GUARD`, `MATERIAL_CHECK` macros) | yes |
| Daemon supervision [O] | Monitor | n/a |

**If master-server dies:** Klipper is a separate process and keeps printing from `virtual_sdcard`.
Its API socket drops master's subscription. Heater and runout protection stay in Klipper. Lost
until restart: screen updates (display shows stale shm), fault popups, AI checks, history,
cloud and Creality Print control, and `breakheater` after a stop. Monitor restarts master within
about 12.5 s (one such restart is in `Monitor.log`). On restart master re-handshakes with Klipper
and reads `print_stats`. Whether it resumes tracking a running print correctly is open (Q10).
Inferred from process separation and logs, not tested (master was not stopped).

**If display-server dies:** no effect on the print. Monitor restarts it in up to 12.5 s. Confirmed
idle [O] (C10).

---

## 12. Open questions

1. Are the SysV queue keys identical after a reboot? (Expected yes, constants in binaries.)
2. Exact meaning of display cmds 304/305, 324, 328, 348, 366 and master 5009, 5012, 5021, 5024.
3. Module codes for audio-server and upgrade-server when they send.
4. Full `device_state_shm` layout: which offsets hold temperatures, positions, progress, state,
   fault popup, prepare steps. Needs a print and shm snapshots per state.
5. The full `objects/subscribe` request master sends. Needs a master restart or a klippy log that
   covers its start.
6. Which remote methods master registers with Klipper.
7. Does Monitor do anything when a pattern matches more than one process?
8. Does master record history and thumbnails for a print started from Moonraker? Start one from
   Fluidd while watching `master-server.log` and the history file.
9. Is there any automatic heater-off on long idle after a Moonraker cancel?
10. After a master restart mid-print, does state and progress recover?
11. What does the stock `START_PRINT` macro assume master already did (Z reference, CFS enable)?

To answer most of these the user needs to: start one print from the screen and one from Fluidd
while we strace master and snapshot shm, pause and resume from the screen once, and allow one
master-server restart while idle.

---

## 13. Evidence

All on 2026-10-15 on the printer unless noted. Binary analysis is strings, ELF imports, and
protobuf-c descriptors from the firmware snapshot, never executed.

- **C1** `/proc/<pid>/{fd,task/*/comm,status,environ}`, `ps`, `/proc/net/unix` for every Creality
  daemon. Thread names, fds, RSS.
- **C2** `/proc/sysvipc/msg` (20 queues, lspid/lrpid), thread id to name mapping, `ls /dev/mqueue`
  (absent), `/proc/sysvipc/shm` and `sem` (empty).
- **C3** Queue keys searched as little-endian constants in the binaries: found in audio-server,
  upgrade-server, wifi-server, webrtc. No `ftok` import in any binary.
- **C4** klippy.log `webhooks client ...: {'program': 'c440x', 'version': '1.1.7.0'}`, Moonraker
  `/server/info`, `print_stats` query.
- **C5** `strace -f -e trace=network,ipc` on master-server (6 s) and display-server (8 s). Raw
  msgsnd/msgrcv bytes and sizes.
- **C6** Decoding of a 98-byte display message as header + `NetworksInfo` protobuf.
- **C7** ELF imports (pyelftools) and protobuf-c message descriptors extracted from master-server,
  display-server, audio-server, app-server, web-server, upgrade-server, wifi-server (Appendix A).
- **C8** master-server, display-server, audio-server, upgrade-server logs (current and 3 rotated):
  `package len = N, origin O, cmd C, message len M` lines and the lines after them.
- **C9** `strings` of master-server and display-server: Klipper methods, object names, gcode
  templates, shell commands, file paths.
- **C10** `strace -f -e trace=execve` on Monitor for 12 s and 25 s, and during `killall
  display-server` at 21:34:38 (restart at 21:34:41.18). `Monitor.log` history. `strings` of Monitor.
- **C11** display-server log after its restart, display-server strings.
- **C12** `/etc/init.d/app` from the firmware snapshot. `killall audio-server` at 21:40:35, restart
  at 21:40:42, new instance fd list.
- **C13** Read-only dumps of the four shm segments (hexdump, JSON parse). Semaphore files.
- **C14** master-server logs of prints on 2026-10-07, 2026-10-10, 2026-10-15 (`send klipper cmd`,
  `user change dev state`, `PrepareStep`, gcode validation lines).
- **C15** Rotated master-server log (2026-10-07 17:32:59): screen-started print with
  `DisControlPrint` field dump.
- **C16** `ubus list`, `ubus -v list <obj>`, `ubus call <obj> status` (read-only),
  `/etc/init.d/device_manager`.
- **C17** `/proc/<pid>/fdinfo` inotify watches mapped to inodes under `/mnt/UDISK`.
- **C18** audio-server strings, `/usr/bin/beep.sh`, `/proc/asound/cards`.
- **C19** `/mnt/UDISK/printer_data/config/printer.cfg` and `gcode_macro.cfg` (read only).

---

## 14. What we did to the printer

- Short strace attaches (6 to 25 s) to master-server, display-server and Monitor. Temp output files
  in `/tmp` were deleted afterwards.
- `killall display-server` once at 21:34:38 (idle, `print_stats` = `complete`). Monitor restarted it
  at 21:34:41. The restarted UI also restarted dropbear (stock behavior).
- `killall audio-server` once at 21:40:35. Monitor restarted it at 21:40:42.
- Read-only: shm dumps, `/proc`, logs, configs, ubus `status` calls, Moonraker GET queries.
- Nothing written to shm, queues, sockets, Klipper or config. No gcode sent. Nothing persistent
  changed.
- Not ours: web-server got a new PID and Monitor restarted webrtc at 21:38:09 during this window,
  likely from another agent's work.

---

## Appendix A: protobuf schema

Extracted from the protobuf-c descriptors [I] (C7). Format: `field-number name type`, `(req)` =
required, `(rep)` = repeated, otherwise optional. `bytes` fields usually carry NUL-padded C strings.
display-server, audio-server, upgrade-server and wifi-server have the same 58 messages. app-server
adds `ExclusionObject` and `ExclusionObjectData`. master-server has 66 (marked below). The
web-server snapshot (2026-09-10 build) differs in `AppControlPrint` and `PrintWorkInfo`. No enums
are defined. There is no package name.

- `ExclusionObject` [app-server only]: 1 center int32 (req), 2 name bytes (req), 3 polygon int32 (rep)
- `ExclusionObjectData` [app-server only]: see app-server descriptors (not needed by this group)

All messages [I] (C7):

- `AiControlPrefer`: 1 sw int32, 2 waste_Switch int32, 3 detection int32, 4 pausePrint int32, 5 firstFloor int32, 6 pastaTime int32, 7 pastaTruth float, 8 wasteTruth float, 9 dataCollect int32, 10 sundriesTruth float, 11 plateMissing_Truth float, 12 flowDetect int32, 13 flow_Detect_Mode int32, 14 flow_Em_Detect int32, 15 optimalHeight int32, 16 plateMissing_Optimal_Height int32, 17 aiMode int32
- `AppControlPrint`: 1 result int32, 2 print bytes, 3 pause int32, 4 stop int32, 5 nozzleTemp Extruder, 6 bedTemp HeaterBed, 7 fan MultiFan, 8 powerLoss int32, 9 autohome int32, 10 opGcodeFile bytes, 11 setPosition bytes, 12 setFeedratePct bytes, 13 setFlowratePct bytes, 14 gcodeCmd bytes, 15 videoElapse int32, 16 nozzleMoveSnapshot int32, 17 powerLossSwitch int32, 18 aiPre AiControlPrefer, 19 lightSw int32, 20 chatteringOpt int32, 21 autoLeveling int32, 22 withSelfTest int32, 23 enableSelfTest int32, 26 loadMaterial LoadQuitMaterial, 27 quitMaterial LoadQuitMaterial, 28 speedMode int32, 29 clearFaultCode int32, 30 excludeObject MutableTypeData, 31 setHostname bytes, 32 chamberTargetTemp Chamber, 33 loadMultiColorMaterial LoadQuitMaterial, 34 quitMultiColorMaterial LoadQuitMaterial, 35 multiColorAutoMatch bytes, 36 modifyMaterial MutableTypeData, 38 refreshMaterial RefreshRfidMaterial, 39 materialBoxConfig MaterialBoxConfig, 40 beltTension bytes, 41 retryMaterialBox bytes, 42 clearMaterialBox bytes, 43 retryMotor bytes, 44 enableCFS int32, 45 cutterCalibrate bytes, 46 setDeviceName bytes, 47 smartLightSw int32, 48 hotbedWaitSw int32, 49 darkUpgradeSw int32, 50 dryBoxProc DryBox, 51 printId bytes
- `AudioNum` [master-server only]: 1 data uint32 (req)
- `AutoPidResult`: 1 hotEnd PidInfo, 2 hotBed PidInfo
- `AxisPara` [master-server only]: 1 X int32, 2 Y int32, 3 Z int32, 4 E int32
- `AxisPositionInfo`: 1 x int32 (req), 2 y int32 (req), 3 z int32 (req), 4 e int32 (req)
- `Chamber`: 1 chamber int32
- `ControlRange` [master-server only]: 1 result uint32, 2 start uint32, 3 end uint32
- `CurMcuVersion` [master-server only]: 1 deviceType int32 (req), 2 software bytes, 3 hardware bytes
- `CurMcuVersionList` [master-server only]: 1 version CurMcuVersion (rep)
- `DelayImageInfo`: 1 name bytes (req), 2 id int32 (req), 3 video bytes (req), 4 size int32 (req), 5 duration int32 (req), 6 cover bytes (req), 7 startTime int32 (req), 8 printTime int32 (req), 9 location int32 (req), 10 interval int32 (req), 11 render int32 (req)
- `DelayImageInfoList`: 1 list DelayImageInfo (rep)
- `DelayImagePrefer`: 1 sw int32, 2 location int32, 3 frame int32, 4 interval int32, 5 minTime int32
- `DisControlPrint`: 1 result int32, 2 nozzleTemp Extruder, 3 bedTemp HeaterBed, 4 speedMultiple bytes, 5 axisRecoup bytes, 6 print MutableTypeData, 7 printCtr int32, 8 returnHome bytes, 9 axisMove bytes, 10 motorLock int32, 11 fanControl MultiFan, 12 materialDelect bytes, 13 powerLossSw bytes, 14 stepValue bytes, 15 acceleration bytes, 16 maxJerk bytes, 17 maxSpeed bytes, 18 hotendPid bytes, 19 bedPid bytes, 20 axisOffset bytes, 21 manualLevel bytes, 22 autoLevel int32, 23 autoLevelPoints bytes, 24 setCrTouch bytes, 25 savePara int32, 26 insertFilament int32, 27 flowMultiple bytes, 28 gcodeMacro bytes, 29 consoleCtl bytes, 30 restartKlipper bytes, 31 firmwareRestart bytes, 32 resonanceTest bytes, 33 stopAllHeating bytes, 34 maxCorner bytes, 35 pressureAdvance bytes, 36 smoothTime bytes, 37 excludeObject MutableTypeData, 38 bedMeshInfo MutableTypeData, 39 beltTension bytes, 40 retryMaterialBox bytes, 41 clearMaterialBox bytes, 42 retryMotor bytes, 43 cutterCalibrate bytes, 44 devMaintain SetMaintainItem, 45 hwConfig ModifyHwConfig, 50 SystemReset int32, 51 SysSetting SystemSetting, 52 startUpgrade UpgradeInfoList, 53 cancelUpgrade UpgradeInfoList, 54 clearFaultCode int32, 55 Popup_Fault_Code int32, 56 doubleZCalibrate bytes, 80 materialPre MaterialPrefer, 81 startWarmUp int32, 82 tempPidPre TempAutoPidPrefer, 83 startAutoPid int32, 84 delayImagePre DelayImagePrefer, 85 powerLossPre PowerLossPrefer, 86 aiPre AiControlPrefer, 100 connectWifi NetworksInfo, 101 connectSaveWifi NetworksInfo, 102 disconnectWifi NetworksInfo, 103 removeWifi NetworksInfo, 104 quietMode int32, 105 loadMaterial LoadQuitMaterial, 106 quitMaterial LoadQuitMaterial, 107 uploadLocalVideo bytes, 108 uploadLocalLog bytes, 109 updateUserCxyInfo int32, 110 laserCalibration int32, 111 multiColorAutoMatch bytes, 112 chamberTargetTemp Chamber, 113 multiColorPrint MultiColorPrint, 114 modifyMaterial MutableTypeData, 115 loadMultiColorMaterial LoadQuitMaterial, 116 quitMultiColorMaterial LoadQuitMaterial, 117 refreshMaterial RefreshRfidMaterial, 118 materialBoxConfig MaterialBoxConfig, 119 enableCFS int32, 120 dryBoxProc DryBox
- `DownloadGcode`: 1 state int32, 2 progress int32
- `DryBox`: 1 boxId int32 (req), 2 storeId int32, 3 mode int32 (req), 4 autoSw int32, 5 autoDehumidifySw int32, 6 temp int32, 7 time int32, 8 humidity int32, 9 materialtype bytes
- `ExportLogState`: 1 state int32 (req), 2 progress int32 (req)
- `Extruder`: 1 extruder int32
- `FeedInOrOut`: 1 feed int32 (req), 2 temp int32 (req), 3 boxid int32 (req), 4 materialId int32 (req)
- `FileControl`: 1 cmd int32, 2 file bytes, 3 printid bytes, 4 param1 bytes, 5 param2 bytes
- `GcodeCmd` [master-server only]: 1 cmdStr bytes
- `GcodeCmdRes` [master-server only]: 1 result uint32 (req), 2 resStr bytes
- `GcodePhotoInfoRes` [master-server only]: 1 result uint32 (req), 2 start_pixel uint32 (req), 3 end_pixel uint32 (req), 4 model_height uint32 (req), 5 layer_height uint32 (req), 6 path bytes (req)
- `GeneralRes`: 1 result uint32 (req)
- `GetGcodeFIleList`: 1 path bytes, 2 sort uint32, 3 type uint32
- `HeaterBed`: 1 heater_bed int32, 2 heater_bed_0 int32, 3 heater_bed_1 int32, 4 heater_bed_2 int32
- `HistoryRecord`: 1 id int32 (req), 2 fileName bytes (req), 3 size int32 (req), 4 cTime int32 (req), 5 startTime int32 (req), 6 startWay int32 (req), 7 usageTime int32 (req), 8 usageMaterial double (req), 9 printFinish int32 (req), 10 thumbnail bytes (req), 11 fileMd5 bytes (req), 12 isMultiColor bool (req), 13 isWaitBedSteady bool (req)
- `HistoryRecordList`: 1 list HistoryRecord (rep)
- `LoadQuitMaterial`: 1 targetTemp int32, 2 length int32, 3 readyLength int32, 4 speed int32, 5 materiaId bytes, 6 loadMode int32
- `LocalGcodeInfo`: 1 result uint32, 2 sum uint32, 3 cachePath bytes, 4 optStart uint32, 5 optEnd uint32, 6 optFileId uint32, 7 photoPath bytes, 8 startPixel uint32, 9 endPixel uint32, 10 modelHeight uint32, 11 layerHeight uint32
- `ManagerTest`: 1 dialogue string (req)
- `MaterialBox`: 1 id int32 (req), 2 state int32, 3 type int32, 4 temp double, 5 humidity double, 6 dryPercent int32, 7 materiala MaterialInfo (rep)
- `MaterialBoxConfig`: 1 filament_detect int32, 2 filament_check_on_start int32, 3 filament_capacity_update int32, 4 filament_auto_refill int32
- `MaterialBoxList`: 1 currentBoxId int32 (req), 2 currentMaterialId int32 (req), 3 list MaterialBox (rep)
- `MaterialInfo`: 1 id int32 (req), 2 color int32, 3 vender bytes, 4 type bytes, 5 name bytes, 6 colorName bytes, 7 diameter double, 8 density double, 9 length int32, 10 weight double, 11 minTemp double, 12 maxTemp double, 13 pressure double, 14 boxTemp double, 15 bedTemp double, 16 rfid int32, 17 percent int32, 18 state int32, 19 connect_state int32
- `MaterialPrefer`: 1 id int32 (req), 2 name bytes, 3 hotendTemp int32, 4 bedTemp int32
- `MaterialPreferList`: 1 list MaterialPrefer (rep)
- `ModifyHwConfig`: 1 nozzleDiameter double
- `ModifyMaterialInfo`: 1 boxid int32 (req), 2 material MaterialInfo (req)
- `MultiColor`: 1 color bytes (req), 2 boxId int32 (req), 3 materialId int32 (req)
- `MultiColorList`: 1 list MultiColor (rep)
- `MultiColorPrint`: 1 gcode bytes (req), 2 selftest int32 (req), 3 boxid int32 (req), 4 materialId int32 (req)
- `MultiFan`: 1 multi_fan_model int32, 2 multi_fan_case int32, 3 multi_fan_auxiliary int32
- `MultiGsensor`: 1 multi_gsensor_all bool, 2 multi_gsensor_x bool, 3 multi_gsensor_y bool
- `MultipleBedTemp`: 1 bedTemp0 int32, 2 bedTemp1 int32, 3 bedTemp2 int32
- `MutableTypeData`: 1 bool_v bool, 2 int_v int32, 3 double_v double, 4 bytes_v bytes, 5 extension bytes
- `NetworksInfo`: 1 status uint32, 2 ip bytes, 3 ssid bytes, 4 pass bytes, 5 signal int32, 6 list WifiInfo (rep), 7 encryptType uint32
- `PidInfo`: 1 p int32 (req), 2 i int32 (req), 3 d int32 (req)
- `PowerLossPrefer`: 1 sw int32
- `PrintWorkInfo`: 1 id int32 (req), 2 fileName bytes (req), 3 size int32 (req), 4 cTime int32 (req), 5 startTime int32 (req), 6 totalTime int32 (req), 7 consumables uint32 (req), 8 startWay int32 (req), 9 thumbnail bytes (req), 10 photo bytes (req), 11 startPixel uint32 (req), 12 endPixel uint32 (req), 13 modelHeight uint32 (req), 14 layerHeight uint32 (req), 15 software bytes (req), 16 printId bytes (req), 17 gcodePrintId bytes
- `RefreshRfidMaterial`: 1 boxId int32, 2 MaterialId bytes, 3 allRefresh int32
- `ReportAutoLevelRes`: 1 result int32, 2 num int32, 3 pointX int32, 4 pointY int32, 5 value int32
- `SendString`: 1 str bytes (req)
- `ServerTest`: 1 dialogue string (req)
- `SetMaintainItem`: 1 title_1 bytes (req), 2 title_2 bytes (req), 3 value int32 (req)
- `SystemConfigProto`: 1 sys_version bytes, 2 fw_version bytes, 3 hw_version bytes, 4 hw1_version bytes, 5 website bytes, 6 model int32, 7 model_str bytes, 8 bed_length int32, 9 bed_width int32, 10 bed_hight int32, 11 swap_way int32, 12 customer int32, 13 language int32, 14 sound_size int32, 15 sound_sw int32, 16 light_sw int32, 17 wifi_sw int32, 18 theme_mode int32, 19 self_test_sw int32, 20 screensaver int32, 21 screen_value int32, 22 auto_power_off int32, 23 ui_direction int32, 24 device_sn bytes, 25 device_mac bytes, 26 total_time uint32, 28 deploy_setting int32, 29 sounde_ffect int32, 30 full_screen int32, 31 light_value int32, 32 z_direction int32, 33 enableselftest int32, 34 time_zone bytes, 35 server_config int32, 36 upgrade_remind int32, 37 server_local int32, 38 agree_privacy int32, 39 creality_num int32, 40 host_name bytes, 41 data_collect int32, 42 st_version bytes, 43 device_name bytes, 44 total_material uint32, 45 smart_light_sw int32, 46 hotbed_wait_sw int32, 47 dark_upgrade_sw int32, 48 server_opt int32
- `SystemSetting`: 1 autoOff int32, 2 selfTest int32, 3 soundSw int32, 4 screensaver int32, 5 themeMode int32, 6 language int32, 7 screenValue int32, 8 uiDirection int32, 9 soundSize int32, 10 soundEffect int32, 11 fullScreen int32, 12 lightSw int32, 13 lightValue int32, 14 timeZone bytes, 15 serverConfig int32, 16 upgradeRemind int32, 17 serverLocal int32, 18 agreePrivacy int32, 19 hostName bytes, 20 dataCollect int32, 21 setDeviceName bytes, 22 smartLightSw int32, 23 hotbedWaitSw int32, 24 darkUpgradeSw int32, 25 serverOpt int32
- `TempAutoPidPrefer`: 1 id int32 (req), 2 name bytes, 3 temp int32, 4 time int32
- `TempAutoPidPreferList`: 1 list TempAutoPidPrefer (rep)
- `UpdataErrorInfo`: 1 code int32 (req), 2 error int32 (req), 3 msg bytes (req), 4 values bytes (req)
- `UpgradeInfo`: 1 deviceType int32 (req), 2 force int32, 3 version bytes, 4 name bytes, 5 size int32, 6 manual bytes, 7 url bytes, 8 progress int32, 9 imagePath bytes, 10 state int32, 11 uuid bytes, 12 dark int32
- `UpgradeInfoList`: 1 ota UpgradeInfo (rep), 2 local UpgradeInfo (rep)
- `UpgradeRebootSync`: 1 state int32 (req), 2 oldVersion bytes (req), 3 type int32, 4 dark int32
- `VoiceCommands`: 1 Audio bytes, 2 beep float (rep)
- `WebControlPrint`: 1 result int32, 2 print bytes, 3 pause int32, 4 stop int32, 5 nozzleTemp Extruder, 6 bedTemp HeaterBed, 7 fan MultiFan, 8 offContinue int32, 9 autohome bytes, 10 opGcodeFile bytes, 11 setPosition bytes, 12 setFeedratePct bytes, 13 setFlowratePct bytes, 14 gcodeCmd bytes, 15 axisrecoup bytes, 16 motorLock int32, 17 heatersOff int32, 18 velocitylimits bytes, 19 accelerationlimits bytes, 20 delete bytes, 21 reName bytes, 22 videoElapse int32, 23 nozzleMoveSnapshot int32, 24 videoElapseFrame int32, 25 videoElapseInterval int32, 26 materialDetect bytes, 27 powerLossSw int32, 28 cornerVelocityLimits bytes, 29 accelToDecelLimits bytes, 30 pressureAdvance bytes, 31 smoothTime bytes, 32 bedTempAutoPid int32, 33 nozzleTempAutoPid int32, 34 startAutoPid int32, 35 resonanceTest bytes, 36 manualLevel bytes, 37 autoLevel int32, 38 restartKlipper int32, 39 restartFirmware int32, 40 restartSystem int32, 41 resetSystem int32, 42 upgrade UpgradeInfoList, 43 lightSw int32, 44 savePara int32, 45 aiPre AiControlPrefer, 46 clearFaultCode int32, 47 enableSelfTest int32, 48 excludeObject MutableTypeData, 49 setHostname bytes, 50 drybox int32, 51 colorMatch MultiColorList, 52 modifyMaterial MutableTypeData, 53 multiColorPrint MultiColorPrint, 55 chamberTargetTemp Chamber, 56 multiColorAutoMatch bytes, 57 refreshMaterial RefreshRfidMaterial, 58 loadMultiColorMaterial LoadQuitMaterial, 59 quitMultiColorMaterial LoadQuitMaterial, 60 materialBoxConfig MaterialBoxConfig, 61 beltTension bytes, 62 retryMaterialBox bytes, 63 clearMaterialBox bytes, 64 retryMotor bytes, 65 enableCFS int32, 66 loadMaterial LoadQuitMaterial, 67 quitMaterial LoadQuitMaterial, 68 cutterCalibrate bytes, 69 printId bytes, 70 speedMode int32, 71 setDeviceName bytes, 72 smartLightSw int32, 73 hotbedWaitSw int32, 74 darkUpgradeSw int32, 75 dryBoxProc DryBox
- `WifiInfo`: 1 bssid bytes, 2 frequer bytes, 3 signal bytes, 4 flags bytes, 5 ssid bytes, 6 wifiUsage uint32, 7 encrypt uint32, 8 encryptType uint32
