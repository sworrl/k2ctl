# K2 network, cloud, update and device services

Clean-room behavioral spec for the Creality K2 (F021) daemons that face the network or manage devices:
`web-server`, `app-server`, `upgrade-server`, `wifi-server`, `device_manager`, `log_main`, `mdns`,
`wipe_data`, and the init scripts `S99swupdate_autorun`, `refresh_device_status`, `adbd`, plus the
nginx config. Rules for this folder are in [README.md](README.md).

Unit observed: hostname `K2-3EA5`, system version `1.1.7.0`, board `CR0CN200400C10`, Klipper
`09faed31-dirty`, OpenWrt 21.02-SNAPSHOT, Linux 5.4.61. Printer idle (Moonraker
`print_stats.state` = `complete`). All facts observed on 2026-10-15 unless a tag says otherwise.
Evidence tags (E1, E2, ...) are listed in section 14. "Inferred" marks anything not seen directly.
Facts already in [../printer-api.md](../printer-api.md) are marked **[api.md]**.

Redactions: the device serial is `<device-id>`, the MAC is `<mac>`. Account ids, nicknames, Wi-Fi
names, tokens, keys, signing secrets and archive passwords are left out on purpose.

## Contents

1. [Overview](#1-overview)
2. [Internal IPC all these daemons share](#2-internal-ipc-all-these-daemons-share)
3. [web-server](#3-web-server)
4. [Device socket reference (9999, also 80 and 8443)](#4-device-socket-reference-9999-also-80-and-8443)
5. [HTTP endpoint table (80, 8443, 9998)](#5-http-endpoint-table-80-8443-9998)
6. [app-server (Creality Cloud)](#6-app-server-creality-cloud)
7. [upgrade-server and the swupdate scripts](#7-upgrade-server-and-the-swupdate-scripts)
8. [wifi-server](#8-wifi-server)
9. [device_manager and refresh_device_status](#9-device_manager-and-refresh_device_status)
10. [log_main, mdns, wipe_data, adbd, nginx](#10-log_main-mdns-wipe_data-adbd-nginx)
11. [Cloud traffic (for a no-cloud build)](#11-cloud-traffic-for-a-no-cloud-build)
12. [Security findings](#12-security-findings)
13. [Open questions](#13-open-questions)
14. [Evidence](#14-evidence)
15. [What we did to the printer during this work](#15-what-we-did-to-the-printer-during-this-work)

---

## 1. Overview

All Creality daemons here are 32-bit ARM ELF, stripped, dynamically linked against glibc, except
`log_main` (static Go). (E1)

| Process | Started by | Supervised by | Listens on | Outbound | Evidence |
|---|---|---|---|---|---|
| `web-server` | `/etc/init.d/app` (procd, START=99) | Monitor | TCP 80 (HTTP + WS), 8443 (HTTPS + WSS, stock 443), 9998 (TLS, broken), 9999 (WS) | none seen | E2, E3, E9 |
| `app-server` | `/etc/init.d/app` | Monitor | none | MQTT 1883 to `mqtt.crealitycloud.com`, HTTPS to `api.crealitycloud.com`, OSS uploads | E2, E3, E20 |
| `upgrade-server` | `/etc/init.d/app` | Monitor | none | none seen | E2, E23 |
| `wifi-server` | `/etc/init.d/app` | Monitor | none (wpa_supplicant control sockets) | none seen | E2, E3 |
| `device_manager` | `/etc/init.d/device_manager` (procd, START=15) | procd, no respawn set | ubus objects only | none | E4, E26 |
| `log_main` | `/usr/bin/report.sh start` (start-stop-daemon) | Monitor | unix datagram `/tmp/sys_sock` | data upload host, public-IP lookup sites (from strings) | E3, E28 |
| `mdns` | `/etc/init.d/mdns` (procd, START=99) | procd | UDP 5353 (v4 and v6) | multicast only | E2, E4 |
| `wipe_data` | `/etc/init.d/wipe_data` (START=96, plain background start) | none | unix stream `/var/run/wipe.sock` | none | E3, E27 |
| `adbd -D` | `/etc/init.d/adbd` (procd, START=80) | procd | TCP 0.0.0.0:5037, USB gadget `ffs.adb` | none | E2, E4, E30 |
| nginx | `/etc/init.d/nginx` | procd | TCP 4408 (Fluidd) | proxies to 127.0.0.1:7125 | E2, E5 |

Other listeners on the box, outside this group: 22 dropbear, 7125 Moonraker, 8000 and many ephemeral
ports `webrtc_local`, 8085 and 443 k2ctl (ours). (E2)

Monitor (the stock watchdog, specified in core-ui.md) restarts these paths when it cannot find them
in the process list: `master-server`, `wifi-server`, `audio-server`, `app-server`, `display-server`,
`upgrade-server`, `web-server`, `webrtc`, `webrtc_local`, `log_main`. It matches by command line
text, so a wrapper script at the same path confuses it (see `deploy/PORT-443-NOTES.md`). Restarted
children are started by Monitor with `&`, outside procd, so `ubus call service list` then shows a
stale procd instance. (E3, E10, E29)

Correction to [../printer-api.md](../printer-api.md): port 80 is not nginx. It is `web-server`
(libhv 1.3.3). nginx only serves 4408. (E2, E9)

---

## 2. Internal IPC all these daemons share

A drop-in replacement for any of `web-server`, `app-server`, `upgrade-server`, `wifi-server` has to
speak this IPC to `master-server`, which is the hub. The message catalog is owned by the
master-server spec (core-ui.md). What this group needs is below.

### 2.1 SysV message queues

- 20 SysV message queues exist, mode 0666, all created at boot. Keys are `0x0105xxxx` style values
  that look like `ftok()` results with project id 1. Seen keys (decimal): 17121511 to 17121521,
  17121551 to 17121560, and 18141290. (E6)
- Each service has one queue it reads (master to service) and one queue that a matching
  `master-server` thread reads (service to master). Thread names in master-server:
  `WifiManager`, `DisplayManager`, `AudioManager`, `appManager`, `WebManager`, `UpgradeManager`,
  `controlManager`. (E6)

| msqid at observation | Key | Reader | Last sender |
|---|---|---|---|
| 0 | 17121558 | web-server | master-server |
| 2 | 17121557 | app-server | master-server |
| 3 | 17121559 | webrtc (cloud video) | app-server |
| 5 | 17121552 | audio-server | master-server |
| 7 | 17121555 | upgrade-server | master-server |
| 9 | 17121551 | wifi-server | master-server |
| 12 | 17121556 | display-server | master-server |
| 8 | 17121511 | master `WifiManager` | wifi-server |
| 10 | 17121517 | master `WebManager` | master-server |
| 13 | 17121515 | master `appManager` | master-server |
| 6 | 17121516 | master `UpgradeManager` | master-server |
| 4 | 17121512 | master `AudioManager` | master-server |
| 11 | 17121518 | master `DisplayManager` | master-server |
| 17 | 17121520 | master `controlManager` | master-server |
| 18 | 18141290 | master-server main | master-server |
| 1, 14, 15, 16, 19 | 17121560, 17121514, 17121554, 17121521, 17121519 | unused at observation | none |

msqid numbers depend on creation order and are not stable. Keys are what a peer must use.
Whether the keys are the same on every boot is open (Q1). (E6)

### 2.2 Message framing

- `mtype` is 1 in every message seen. (E7)
- The body starts with a 16-byte header: a little-endian 32-bit module code, a little-endian
  32-bit command number, then 8 more bytes (inferred: length and flags). Payload follows the
  header. Receivers call `msgrcv` with a 8208-byte buffer, so the payload limit is 8192 bytes. (E7)
- The daemons log each received message as `package len = N, origin O, cmd C, message len M`,
  where `N` = 16 + `M`. (E8, E23)
- Codes seen: web-server receives `origin 17`, upgrade-server `origin 16`, app-server `origin 15`,
  wifi-server `origin 11`. master-server logs `origin 15`, `18`, `56`, `57` for other directions,
  so the meaning of "origin" (sender or target) is open (Q2). (E8, E23, E25)
- Commands seen: web-server gets cmd 1819 (0x071B) about every 1 to 3 s with no payload while
  idle, and cmd 1835 periodically (logged as "msg cmd file"). upgrade-server gets cmd 1605 (version
  query, also the upgrade trigger). app-server gets cmd 1110 (0x0456) with the printer IP as a
  NUL-padded string, cmd 1146, and cmd 6509 is sent to WebManager and DisplayManager. (E7, E8, E23)
- Some payloads are protobuf-c (`Base/Proto/WebServer.pb-c.c`, message `ManagerTest`), others
  are fixed C structs with NUL-padded strings (a gcode path and thumbnail paths were seen in the
  web-server queue buffer). (E7, E11)

### 2.3 Shared memory

POSIX shared memory in `/tmp/shm`, each 1 MiB and each paired with a POSIX named semaphore:

| Segment | Semaphore | Mapped by |
|---|---|---|
| `device_state_shm` | `sem.device_state_sem` | web-server, app-server, upgrade-server |
| `materail_box_shm` (sic) | `sem.materail_box_sem` | web-server, app-server |
| `print_object_shm` | `sem.print_object_sem` | web-server, app-server |
| `dev_maintain_shm` | `sem.dev_maintain_sem` | not in this group |
| `main_timelapse`, `main_ai_image` (1 byte each) | `sem.main_timelapse`, `sem.main_ai_image` | not in this group |

Inferred: master-server writes printer state into these segments and the cmd 1819 message tells
web-server to re-read them. The binary layout is not specified here (Q3). (E3, E6, E7)

### 2.4 Logging convention

Every C/C++ daemon here writes `/mnt/UDISK/creality/userdata/log/<name>.log`, line format
`[YYYY-MM-DD HH:MM:SS.nnnnnnnnn]-[INF|WRN|ERR|DBG]-[<tid or main_thread>]-[<file>:<line>] <text>`.
Logs rotate to `<name>.log.N.gz`, N up to 9. Level and route come from
`/mnt/UDISK/creality/userdata/log/log_config.json` (`log_level` 0..4, `log_route` file=1,
console=0). device_manager and Monitor use an older format
`[YYYY/MM/DD-HH:MM:SS:uuuuuu]-[LEVEL]-[file.c](line) text`. Each daemon also logs its RSS from
`memCheck.c` about every minute. (E8, E12)

---

## 3. web-server

### Purpose

The LAN API for Creality Print, the stock web pages, the Creality phone app on LAN, and our k2ctl.
It serves the JSON "device socket", file upload into the gcode folder, file downloads (gcodes,
thumbnails, timelapse videos), a device info endpoint, and encrypted-video signaling. (E9, E13)

### Lifecycle

- Started by `/etc/init.d/app` through procd with `HOME=/root`, no arguments. `/etc/init.d/app`
  first creates `/usr/share/frontend/downloads` and symlinks into it: `original` to
  `/tmp/creality/original`, `humbnail` to `/mnt/UDISK/creality/local_gcode/humbnail`, `defData`
  to `/etc/sysConfig/defData`, `video` to `/mnt/UDISK/creality/userdata/delay_image/video`. If
  `/tmp/.stress_test` exists the app set is not started at all. (E4)
- No config file. Ports and paths are compiled in. libhv's config keys exist in the binary
  (`http_port`, `https_port`, `ssl_certificate`, ...) but no file is read at start. (E11, E13)
- Restart after a crash: Monitor restarted it about 11 s after the process died. The new
  instance bound all four ports again and k2ctl's client reconnected on its own. (E10)
- Memory: about 19 MB RSS. (E8)

### Interfaces

| Port | Transport | Serves |
|---|---|---|
| 80 | HTTP/1.1 and WebSocket upgrade | HTTP routes in section 5, device socket on any path |
| 443 (stock), 8443 on this unit | HTTPS and WSS | the same routes and the device socket |
| 9998 | TLS listener | every handshake fails, see section 5 |
| 9999 | plain WebSocket | device socket |

On this unit the 443 bind is moved to 8443 by our LD_PRELOAD shim (`/etc/ld.so.preload` loads
`/lib/k2ctl-bindshim.so`, acts only in a process named `web-server`). The stock binary is
untouched. A replacement must listen on 443, or 8443 while the shim is in place. (E2, E14)

TLS: certificate and key are the files in `/usr/share/cert` (`server.crt`, `server.key`,
`ca.crt`). The served certificate has subject `CN=My Server, O=Internal Service, C=CN`, issuer
`CN=My Private CA`, SAN `IP:172.18.208.168`, valid 2026-08-29 to 2036-08-26. It is the same file
on every unit of this firmware (inferred from it being in the read-only image). Same files are in
`/etc/sysConfig/defData/cert/`. (E15)

Every HTTP response carries `Server: libhv/1.3.3` and `Access-Control-Allow-Origin: *`. (E9)

### Upload (inferred from logs and route table, not exercised)

- Route `POST /upload` and `POST /upload/{filename}` take `multipart/form-data`. The handler logs
  the boundary, the filename, writes to `/mnt/UDISK/printer_data/gcodes/<name>.tmp<number>`,
  reports progress 0..100 (`downloadState progress=N state=1`), then renames to
  `/mnt/UDISK/printer_data/gcodes/<filename>`. (E13)
- After upload it refreshes `/mnt/UDISK/creality/local_gcode/local_gcode_file_info.json`
  (inotify on that file and on `/mnt/UDISK/creality/userdata/history/print_history_record.json`). (E13)
- Creality Print then sends `colorMatch` and `multiColorPrint` on the device socket to start the
  job (section 4.4). (E13)

### Dependencies

master-server (queues, shm), the files in section 3 paths, `/usr/share/cert`, Klipper's
`printer.cfg` for `reqPrinterCfg` and `reqProbedMatrix`, `/usr/bin/webrtc_local` for
`webrtcSupport`. Libraries: libhv, json-c, nlohmann json, protobuf-c, OpenSSL 1.1, libjpeg,
libpng, inotify-tools, fmtlog. (E1, E11)

### Errors and quirks

- `get reqProbedMatrix` crashed the process on this unit (see section 12, finding S6). (E10)
- Unknown `get` keys are logged as `GetCmdProc no support key: <key>` and get no reply. Unknown
  `set` keys: `SetCmdProc no support key`. Bad JSON: `error json msg`. (E8, E11)
- A firmware "force upgrade" state makes it refuse every `set` (log text "Received a force upgrade
  that prohibits any operation"). (E11)
- `printLeftTime` and `bedTemp1` keep being pushed while idle, and `printLeftTime` changes by a few
  seconds up and down with no job running. Clients must not treat it as a live ETA when `state`
  is not printing. (E16)
- Temperatures and some other numbers are JSON strings with six decimals. (E16)
- The libhv sample routes (`/data`, `/get`, `/sse`, `/wildcard*` ...) were left in the build. (E9)

### What a drop-in replacement must do

1. Listen on 80 (HTTP and WS), 443 (HTTPS and WSS), 9999 (WS). 9998 can stay closed or be a
   working WSS (Q4).
2. Accept a WebSocket upgrade on any path and speak the device socket exactly as in section 4,
   including the full-state frame on connect and the `connectionCount` frame.
3. Serve `/info`, `/upload`, `/upload/{filename}`, the `/downloads/...` routes, and
   `POST /call/webrtc_local` with the shapes in section 5.
4. Get state from master-server (section 2) or, for a no-cloud build, straight from Moonraker.
5. Not serve the libhv sample routes, not list directories, and not expose `/etc/sysConfig/defData/cert`.
6. Never crash on any `get`. Answer unknown keys with nothing, as today, or with a documented error.

### Open questions

Q3, Q4, Q5, Q6, Q7 in section 13.

---

## 4. Device socket reference (9999, also 80 and 8443)

### 4.1 Connection

- Plain RFC 6455 WebSocket, text frames, UTF-8 JSON objects. No auth, no subprotocol, no origin
  check. Any request path works (`/`, `/anything`, `/websocket` all upgraded). **[api.md]** for
  9999. The same socket also answers on 80 (`ws://`) and on 8443 (`wss://`). (E16, E17)
- Handshake reply headers: `Upgrade: websocket`, `Connection: Upgrade`, `Server: libhv/1.3.3`. (E17)
- WebSocket ping frames get no visible reply frame to the client library (libhv answers pong at
  frame level or ignores it, not settled). No application heartbeat is needed: k2ctl stays
  connected for days with only its own periodic `get boxsInfo` every 15 s. (E8, E16)
- On connect the server sends, within 50 ms:
  1. one frame with the full state object (79 keys on this unit, section 4.3), then
  2. `{ "connectionCount": N }` where N counts open device-socket clients. (E16)
- Server log lines: `onopen: <ip>:<port> socknum <n>`, `onclose = <ip>:<port> socknum <n>`. (E8)
- Seen clients in 6 days of logs: 127.0.0.1 (k2ctl), two LAN hosts (Creality Print). (E8)

### 4.2 Push cadence

- After the first frame the server sends partial objects containing only keys whose values
  changed. Idle: 20 frames in 30 s, gaps 0.5 s to 3 s, mostly `bedTemp1` and `printLeftTime`. (E16)
- Printing: frames every 250 ms seen in logs (`curPosition`, `printLeftTime`, `autohome`,
  `autoLevelResult` during leveling). (E8)
- Fan fields are pushed lazily, sometimes only at the next full state. **[api.md]**
- Push frames go to every connected client (log: `send socketnum = N`). Replies to a `get` go only
  to the asking client (log: `procResp send m_channelId = <id>`). (E8, E11)

### 4.3 State keys

Types are as sent on the wire. "str" numbers carry six decimals (`"75.070000"`). Meanings marked
inferred come from names and observed values only.

| Key | Type | Meaning | Source |
|---|---|---|---|
| `state` | int | Creality Print 7.3's table (deviceMgr bundle `printerStatus`): 0 idle, 1 printing, 2 complete, 3 failed, 4 aborted, 5 paused, 6 pausing, 7 stopping, 8 restoring, 9 printing. The "5 seen after a finished job" observation [O] was wrong or came from a paused job: the app shows 5 as "Printing Paused" and refuses to send to it (2026-10-17) | **[api.md]**, Creality Print 7.3 |
| `deviceState` | int | 0 seen idle. Creality Print derives it from `state`: 0 for 0/2/3/4, 1 for 1/5; "send and print" needs 0 | E16, Creality Print 7.3 |
| `printFileName` | str | full path of the current or last job | **[api.md]** |
| `printFileType` | int | 1 seen | E16 |
| `printId` | str | 24-hex cloud print id of the current or last job | E16 |
| `printProgress` | int | percent 0..100 | **[api.md]** |
| `dProgress` | int | 0 seen, inferred download progress | E16 |
| `printJobTime` | int | seconds elapsed | **[api.md]** |
| `printLeftTime` | int | seconds left, unreliable when idle | E16 |
| `printStartTime` | int | unix time of job start | **[api.md]** |
| `layer`, `TotalLayer` | int | current and total layers, `TotalLayer` 10000 when unknown | E16 |
| `nozzleTemp` | str | nozzle temperature C | E16 |
| `targetNozzleTemp`, `maxNozzleTemp` | int | target, hardware max (260) | E16 |
| `bedTemp0`, `bedTemp1`, `bedTemp2` | str | bed zones, only `bedTemp1` is live on the K2 | E16 |
| `targetBedTemp0..2`, `maxBedTemp` | int | targets, max 260 | E16 |
| `boxTemp`, `targetBoxTemp`, `maxBoxTemp` | int | chamber. `maxBoxTemp` 300 seen in logs, 60 in the stock UI per **[api.md]** | E16 |
| `modelFanPct`, `caseFanPct`, `auxiliaryFanPct` | int | fan percent | **[api.md]** |
| `fan`, `fanCase`, `fanAuxiliary` | int | fan on flags | **[api.md]** |
| `lightSw` | int | chamber light on | **[api.md]** |
| `curFeedratePct`, `curFlowratePct` | int | speed and flow override percent | **[api.md]** |
| `realTimeSpeed`, `realTimeFlow` | str | live speed and flow | **[api.md]** |
| `curPosition` | str | `X:<f> Y:<f> Z:<f>` two decimals | E16 |
| `autohome` | str | `X:<n> Y:<n> Z:<n>`, raw homing values, odd while leveling | E8 |
| `autoLevelResult` | str | `<index>:<offset mm>` one probe point per push during leveling | E8 |
| `usedMaterialLength` | int | filament used, units unclear | E16 |
| `pressureAdvance`, `smoothTime` | str | PA and smooth time as set on the printer | E16 |
| `velocityLimits`, `accelerationLimits`, `cornerVelocityLimits`, `accelToDecelLimits` | int | motion limits | E16 |
| `speedMode` | int | speed profile | E16 |
| `bedTempAutoPid`, `nozzleTempAutoPid` | int | PID tuning running | E16 |
| `powerLoss` | int | power-loss recovery enabled | E16 |
| `repoPlrStatus` | int | power-loss resume pending | E16 |
| `materialDetect`, `materialDetector1` | int | runout sensor enable and state | E16 |
| `materialStatus` | int | bit field, value 858993459 (0x33333333) seen | E16 |
| `feedState` | int | filament feed state | E16 |
| `cfsConnect` | int | CFS present | **[api.md]** |
| `enableSelfTest`, `withSelfTest` | int | pre-print self test settings | E16 |
| `aiSw`, `aiDetection`, `aiPausePrint`, `aiFirstFloor` | int | AI camera settings | E16 |
| `video`, `video1` | int | camera present flags | E16 |
| `videoElapse`, `videoElapseFrame`, `videoElapseInterval` | int | timelapse on, frame rate, interval | E16 |
| `nozzleMoveSnapshot` | int | timelapse snapshot mode | E16 |
| `webrtcSupport` | int | 1 when `/usr/bin/webrtc_local` exists | E11, E16 |
| `features` | array of str | `videoInfo.videoEncryption`, `printSettings.filamentRemaining` on this unit | E16 |
| `upgradeStatus` | int | OTA state | E16 |
| `err` | object | `{errcode:int, key:int, value:str}` | E16 |
| `hostname` | str | the user-visible name (`device_name` in system_config.json) | E16 |
| `deviceName` | str | empty seen | E16 |
| `model` | str | `F021` | **[api.md]** |
| `modelVersion` | str | `printer hw ver:...;printer sw ver:...;DWIN hw ver:<board>;DWIN sw ver:<version>;` | E16 |
| `connect`, `tfCard` | int | large negative numbers seen, look like uninitialized values | E16 |
| `connectionCount` | int | device-socket clients | E16 |

Keys pushed only as partial updates or replies (not in the first frame): `boxState`
(`{id, state, humidity, temp}` per CFS unit), `materialState`
(`{boxId, materialId, percent, state, scrap, selected, editStatus}`), `current_object`,
`excluded_objects`, `objects` (JSON arrays encoded as strings), `boxsInfo`. (E8)

### 4.4 Commands (client to printer)

Format `{"method":"get"|"set","params":{<key>: <value>, ...}}`. **[api.md]** Several keys may go
in one message (Creality Print sends `get` with 4 to 7 keys). Methods other than `get` and `set`
were never seen.

Keys the binary accepts (dispatch table). Whether each is `get` or `set` follows the observed
traffic where marked, otherwise it is inferred from the name.

**get keys** (read-only, all seen or safely tested):

| Key | Reply | Evidence |
|---|---|---|
| `boxsInfo` | `{"boxsInfo":{...}}` **[api.md]** | E8 |
| `boxConfig` | `{"boxConfig":{"autoRefill":1,"cAutoFeed":1,"cSelfTest":1,"cAutoUpdateFilament":0}}` | E8, E18 |
| `materialBinStatus` | `{"materialBinStatus":[]}` | E18 |
| `reqMaterials` | `{"retMaterials":[{engineVersion, printerIntName, nozzleDiameter[], kvParam{...}}, ...]}`, the material presets, large | E8 |
| `reqGcodeFile` | `{"retGcodeFileInfo2":[{custom_types, type, name, path, file_size, create_time, timeCost, consumables, floorHeight, modelX, modelY, modelZ, material, nozzleTemp, bedTemp, software, thumbnail, materialColors, ...}]}`. Temperatures x100, model size x100 mm | E8 |
| `reqHistory` | `{"totalJob", "totalUsageTime", "totalUsageMaterial", "historyList":[{dateTime, id, filename, size, ctime, starttime, startway, usagetime, usagematerial, printfinish, thumbnail, filemd5, ismulticolor, iswaitbedsteady}]}`, newest first, 50 records | E18 |
| `reqElapseVideoList` | `{"elapseVideoList":[{dateTime, name, id, video, size, duration, cover, starttime, printtime, location, interval, render, videoid, upload, gcodename, videoname, printId}]}` | E18 |
| `reqPrinterCfg` | `{"printerCfgInfo":{stepper_x:{...}, stepper_y, stepper_z, extruder, heater_bed, bed_mesh, printer, prtouch, ...}}` values as strings read from printer.cfg | E18 |
| `reqPrintObjects` | `{"current_object":"", "excluded_objects":"[ ]", "objects":"[ ]"}` | E18 |
| `diskTotalSize`, `diskUsedSize` | both answer `{"diskTotalSize":8192.0,"diskUsedSize":4504.3}` (MiB) | E18 |
| `getToken` | `{"videoToken":"<JWT>"}`, see 4.5 | E8 |
| `reqProbedMatrix` | crashed web-server, do not send | E10 |
| `reqOtaInfo`, `ReqPrinterPara` | not tested or no reply | E18 |
| `reqGcodeList`, `cfsList`, `nozzleList` | not supported, no reply (logged "no support key"). `cfsList` and `nozzleList` are cloud RPC keys handled by app-server | E8, E18 |

**set keys** in the dispatch table (none were sent by us during this work):

- Motion and temperature: `gcodeCmd`, `setPosition`, `autohome`, `setZOffset`, `motorLock`,
  `heatersOff`, `nozzleTempControl`, `bedTempControl`, `boxTempControl`, `setFeedratePct`,
  `setFlowratePct`, `velocityLimits`, `accelerationLimits`, `cornerVelocityLimits`,
  `accelToDecelLimits`, `pressureAdvance`, `smoothTime`, `speedMode`.
- Fans and light: `fan`, `fanCase`, `fanAuxiliary`, `lightSw`. Behavior in **[api.md]**.
- Job control: `stop`, `pause`, `repoPlrStatus`, `opGcodeFile`, `excludeObjects`, `cleanErr`,
  `errorHandling`, `multiColorPrint`, `colorMatch`, `enableSelfTest`, `deleteHistory`,
  `ctrlVideoFiles`.
- Calibration: `bedTempAutoPid`, `nozzleTempAutoPid`, `startAutoPid`, `resonanceTest`,
  `manualLevel`, `autoLevel`, `rmProbedMatrix`, `savePara`.
- Settings: `materialDetect`, `powerLossSw`, `videoElapse`, `videoElapseFrame`,
  `videoElapseInterval`, `nozzleMoveSnapshot`, `aiSw`, `aiDetection`, `aiPausePrint`,
  `aiFirstFloor`, `hostname`, `setPrinterCfg` (writes printer.cfg).
- CFS: `refreshBox`, `modifyMaterial`, `feedInOrOut`, `boxConfig`, `dryBox`, `autoDry`,
  `dryPause`, `autoHum`.
- System: `restartKlipper`, `restartFirmware`, `resetSystem`, `exportLog`, `linuxUpgrade`,
  `mcuUpgrade`.
  (E11)

Set payloads seen in traffic:

```json
{"method":"set","params":{"colorMatch":{"path":"/mnt/UDISK/printer_data/gcodes/<file>.gcode","list":[{"id":"T1A","type":"PETG","color":"#1b04ae","boxId":1,"materialId":2}]}}}
{"method":"set","params":{"multiColorPrint":{"gcode":"/mnt/UDISK/printer_data/gcodes/<file>.gcode","enableSelfTest":1}}}
```

`colorMatch` maps gcode tool `T1A` to a physical bay (`boxId` 1, `materialId` 2 = `T1C`).
`multiColorPrint` starts the job. This is the Creality Print "send and print" sequence after the
upload. Other set payload shapes (`modifyMaterial`, fans) are in **[api.md]**. (E8)

`exportLog` builds `<YYYY-MM-DD_HH-MM-SS>_creality_log.7z` with a password compiled into the
binary (not reproduced here). (E11)

### 4.5 Video token (`getToken`)

- Reply `videoToken` is a JWT, HS256, claims `iss` = model (`F021`), `jti` = `<device-id>`,
  `iat`, `nbf` = iat - 10, `exp` = iat + 360000 (100 h). (E8)
- The token seen was minted with `iat` = 2020-01-01, so it is created at boot before NTP sets the
  clock. (E8)
- The HMAC key is a constant string in the binary, the same on every unit (inferred). See S4.
- Inferred use: clients present it to `POST https://<printer>/call/webrtc_local` when
  `features` contains `videoInfo.videoEncryption`. The plain `http://<printer>:8000/call/webrtc_local`
  path used by k2ctl still works on this unit even though the feature flag is set. This corrects
  **[api.md]**, which says this unit does not have the feature. (E16, Q5)

---

## 5. HTTP endpoint table (80, 8443, 9998)

All tested with GET only, 2026-10-15. 8443 gives the same answers as 80 over TLS. (E9)

| Path | Status (GET) | Body | Notes |
|---|---|---|---|
| `/` | 404 | libhv 404 page | `home_page` is `index.html` but none exists |
| `/info` | 200 JSON | `{"mac":"<mac>","model":"F021","sn":"<device-id>","version":"1.0.0","videoPort":443,"wssPort":443}` | used by Creality Print and the app for discovery |
| `/upload`, `/upload/{filename}` | 404 on GET | | POST multipart upload, section 3 |
| `/downloads/` | 200 HTML index | `defData`, `humbnail`, `original`, `video` | directory listing on |
| `/downloads/defData/...` | 200 | lists and serves `/etc/sysConfig/defData`: calibration gcodes, `error_code_map.json`, icons, font, `material/*_material_database.json`, `cert/ca.crt`, `cert/server.crt`, `cert/server.key` | S1 |
| `/downloads/humbnail/...` | 200 | gcode thumbnails | listing on |
| `/downloads/original/current_print_image.png` | 200 | current job preview | |
| `/downloads/video/...` | listing hangs (timed out twice), files 200 `video/mp4` | timelapse MP4s, e.g. `/downloads/video/<start time>.mp4` | |
| `/downloads/gcode/{filename}` | 200 `application/octet-stream` | full gcode from `/mnt/UDISK/printer_data/gcodes/<filename>`, `Range` ignored | bare filename only, a full path gives 404 |
| `/downloads/thumbnail/{filename}` | 404 for tested names | | path mapping unknown (Q6) |
| `/call/webrtc_local` | 404 on GET | | POST, encrypted video signaling (inferred) |
| `/ping` | 200 `pong` | | libhv sample |
| `/data` | 200 `0123456789` | | libhv sample |
| `/paths` | 200 JSON | list of all 29 routes | libhv sample |
| `/get` | 200 JSON | echoes request args and headers | libhv sample |
| `/service` | 200 JSON | `{"base_url":"","error_page":"","home_page":"index.html","index_of":"/downloads/"}` | libhv sample |
| `/query` | 200 JSON | `{"code":0,"message":"OK"}` | libhv sample |
| `/async` | 200 text | `This is an async response.` | libhv sample |
| `/wildcard*` | 200 text | echoes the path | libhv sample |
| `/sse` | 200 `text/event-stream` | one `event: message` per second with the local time, never ends | libhv sample |
| `/echo`, `/kv`, `/json`, `/form`, `/test`, `/grpc`, `/login`, `/group/:group_name/user/:user_id`, `/sleep`, `/setTimeout`, `/html/index.html`, `/www.*` | 404 on GET or not tested | | libhv sample routes, POST only. `/sleep` and `/setTimeout` not called |

**Port 9998.** A TLS listener on 0.0.0.0. Every ClientHello (TLS 1.2 and 1.3, default cipher lists)
gets an immediate `handshake_failure` alert (40) and close, before any certificate is sent, and the
process opens no files during it. Plain HTTP gets a TCP reset. Inferred: it is the "wss websocket
port" from the binary's strings, created with an SSL context that has no certificate loaded, so it
can never complete a handshake. It does nothing useful in this firmware. (E19)

---

## 6. app-server (Creality Cloud)

### Purpose

Links the printer to Creality Cloud and the Creality phone app over the internet: ThingsBoard MQTT
for telemetry, attributes and remote commands, HTTPS REST for account, firmware check, print
records, file and picture uploads, and timelapse/video upload. Generates the binding QR code shown
on the touchscreen. Most logic is in `/usr/lib/libcrealitycloud.so`. (E20, E21)

### Lifecycle

- Started by `/etc/init.d/app`, supervised by Monitor. Not stopped or restarted during this work.
- At start: reads production info and system config, then `crealitycloud_init` with
  `filePath /mnt/UDISK/creality/userdata/cloud`, server 6, platform 10, devType 9, iotType 2, OS
  version 5.4.61. Then "start mqtt for iot tb". (E20)
- Runs a "timed check upgrade" every hour (log `now timed check upgrade run`), which calls the
  firmware check endpoint about once a day per log. (E20)
- MQTT reconnects after `conn_lost`, seen daily around 02:00 local. (E20)
- Logs its memory use about every minute (`memCheck.c`). (E8)

### Interfaces

- IPC: queue from master (key 17121557), queue to `webrtc` (key 17121559) for live stream
  requests, shm segments in 2.3. (E6)
- Files in `/mnt/UDISK/creality/userdata/cloud` (dir mode 0700): `tb_info.json` (ThingsBoard id
  and token, stored encoded or encrypted, not plain JSON), `user_info.json` (account, encoded),
  `user_avatar.png`, `iotprint_info.json` (`{printId:str, workId:int, printFile:str}`). (E22)
- `/mnt/UDISK/creality/userdata/config/user_data_not_deleted.json` holds a base64 blob (purpose
  unknown, survives wipes by name). (E22)
- `/tmp/cx_print_id.json` holds the current cloud print id. (E2)

### Protocol and formats

**MQTT (ThingsBoard device API).** paho MQTT C async client (`libpaho-mqtt3a`, the non-TLS
variant), TCP 1883 to `mqtt.crealitycloud.com` (47.253.214.226 at observation, the only
established outbound connection). China builds use `mqtt.crealitycloud.cn`. A pre-production host
`pre-tb-iot.crealitycloud.com:1883` is compiled in. Auth by the ThingsBoard device token from
`tb_info.json` (inferred, standard ThingsBoard). (E3, E21)

| Topic | Direction | Content |
|---|---|---|
| `v1/devices/me/telemetry` | up | JSON object of changed values, every 3 s while anything changes |
| `v1/devices/me/attributes` | up and down | attributes, and server-side attribute updates |
| `v1/devices/me/attributes/response/+` | down | attribute request replies |
| `v1/devices/me/rpc/request/+` | down | remote commands, body `{"method":"get"\|"set","params":{...}}`, same shape as the device socket |
| `v1/devices/me/rpc/response/<id>` | up | command replies, e.g. `{"code":0,"msg":"success"}` |

Subscriptions use QoS 0 and client id `paho-c-sub`. (E20, E21)

Telemetry keys seen: `curPosition`, `printJobTime`, `printLeftTime`, `ConsumablesLen`,
`nozzleTemp`, `layer`, `printProgress`, `ConsumablesWeight`, `bedTemp`, `boxTemp`, `curHome`,
`FilamentLen`, `dProgress`, `curFeedratePct`, `curFlowratePct`. Interval: 3 s (mode), 6 s,
multiples of 3 s. (E20)

Attribute keys seen (sent on change, full set after connect): `cfsUpdateTime`, `current_object`,
`excluded_objects`, `modelFan`, `modelFanPct`, `caseFan`, `caseFanPct`, `auxiliaryFan`,
`auxiliaryFanPct`, `nozzleTemp2`, `bedTemp2`, `boxTemp2`, `state`, `printId`, `print`,
`printStartTime`, `TotalLayer`, `nozzleMaterailStatus`, `selfTestStep`, `machineStatus`,
`led_state`, `withSelfTest`, `err`, `errSubType`, `feedState`, `feedStateTemp2`, `connect`, `tfCard`,
`cfsInsert`, `cfsNameList`, `cfsName`, `cfsProgresstUpdateTime`, `hostname`, `enableSelfTest`,
`enableAITest`, `enableFaultStop`, `firstFaultReminder`, `upgradeStatus`, `darkUpgrade`,
`autoLeveling`, `chatteringOpt`, `netIP` (the LAN IP), `report_consumables`, `video`, `video1`,
`videoElapse`, `webrtcV2`, `features`, `logState`, `model`, `modelVersion`, `printerVersion`,
`productionSn` (factory serial), `multicolor`, `nozzleMoveSnapshot`, `repoPlrStatus`,
`speedMode`, `support3mf`, `zOffset`, `insufficientConsumables`, `pFileList`, `total_page`,
`page_size`. (E20)

RPC commands received from the cloud (6 days of logs):

| Method:key | Meaning (inferred from values) |
|---|---|
| `get:cfsList`, `get:cId` | CFS inventory, one bay detail |
| `get:printObjects` | object list for exclusion |
| `get:queryParseGCode`, `set:parseGCode` | parse a cloud-hosted 3MF by URL on `file2-cdn.creality.com` |
| `set:print` + `gcodeName` + `printId` + `enableCfs` + `filamentsList` + `enableSelfTest` | remote print: printer downloads the 3MF from the URL and starts it |
| `set:parseLocalGCodeFile` | parse a gcode already on the printer |
| `set:jwtToken`, `set:token` | push account JWTs to the printer |
| `set:userInfoUpdated` | account id and nickname |
| `set:livestream` | start the cloud camera stream (handed to `webrtc`) |
| `set:pullclient` | WebRTC client id for the stream |
| `set:stop`, `set:pause` | job control |
| `set:bedTemp2`, `set:auxiliaryFanPct` | temperature and fan |
| `set:cId` + `filamentType`, `filamentsColor`, `name`, `cBrandName`, `nozzleTempMin`, `nozzleTempMax`, `cPressureAdvance` | edit a CFS bay |
| `get:getElapseInfor`, `get:pageNo`, `get:pFileList` | timelapse and file lists |

**REST.** Base `https://api.crealitycloud.com` (international) or `https://api.crealitycloud.cn`.
Paths (all compiled into libcrealitycloud):
`/api/cxy/v2/device/registerDevice`, `/api/cxy/v2/device/printerTypeListNew`,
`/api/cxy/v2/device/preSubmitTimelapse`, `/api/cxy/v2/device/submitVideoJwt`,
`/api/cxy/v2/device/user/getAliyunSts`, `/api/cxy/v2/device/user/localGcodeSubmit`,
`/api/cxy/v2/device/user/localPrint`, `/api/cxy/v2/device/user/onwerInfo`,
`/api/cxy/v2/device/user/preCommitLog`, `/api/cxy/v2/device/user/reportAiNotice`,
`/api/cxy/v2/device/user/submitH264JPG`, `/api/cxy/v2/firmware/checkUpgrade`,
`/api/cxy/v2/slice/profile/official/material/printerParameter`,
`/api/cxy/v2/slice/profile/user/listJwt`, `/api/cxy/v3/stem/firmware/stemModelDetail`,
`/api/cxy/v3/stem/firmware/stemModelList`. Request headers carry `__CXY_JWTOKEN_` and
`__CXY_REQUESTID_`. Replies are `{"code":0,"msg":"ok","reqId":"...","result":{...}}`. (E20, E21)

Firmware check body seen: `{"type":2,"printerIntName":"F021","version":"1.1.7.0","hardwareVersion":"CR0CN200400C10","dn":"<device-id>"}`.
Empty answer: `result.id` "" and `downloadUrl` "". (E20)

`localPrint` is called at the start of every LAN print. It sends the job and thumbnail, and the
reply carries an Aliyun OSS upload policy for `pic2-creality.oss-accelerate.aliyuncs.com`, used to
upload the preview picture. So LAN prints are reported to the cloud too. (E20)

QR code: `https://qr.creality.com/scan-code?n=<device-id>&e=3`. (E20)

### What a drop-in replacement must do

For a no-cloud build: nothing. Stop it and nothing on the LAN side breaks, but master-server may
log missing replies on its app queue (Q8). For a cloud-compatible build: implement the ThingsBoard
device side above with the token from `tb_info.json`, and the REST calls. Keep the shm and queue
contract so the touchscreen's bind screen and cloud status work.

---

## 7. upgrade-server and the swupdate scripts

### Purpose

Installs firmware images. It does not download anything itself. app-server (cloud check) or the
touchscreen (USB stick) puts an image in `/mnt/UDISK/creality/upgrade/`, master-server sends cmd
1605, and upgrade-server checks the CFS box firmware, the MCU firmware, then the system image. (E23)

### Behavior

- On cmd 1605 with no new image it logs the current versions (`sys`, `hw`, `model`, `str`,
  `creality_num`) and replies to master. This happens on boot and on every print start. (E23)
- With an image present it runs `/etc/ota_bin/local_ota_update.sh '<image path>'`. Image names
  look like `CR0CN200400C10_R_<YYYYMMDDHHMM>_ota_img_V<version>.img` (about 148 MB). Two images
  are kept in that folder on this unit (1.1.6.7 and 1.1.7.0). (E22, E23)
- `local_ota_update.sh` reads the U-Boot env `boot_partition` and calls
  `/sbin/swupdate_cmd.sh -i <img> -e stable,now_A_next_B` (or `now_B_next_A`). If the system is in
  recovery (`boot`) it copies the image to `/mnt/SDCARD/OTA` and uses `stable,upgrade_recovery`. (E24)
- `S99swupdate_autorun` (START=99, after `done`) runs `/sbin/swupdate_cmd.sh` at every boot. It reads
  `swu_param`, `swu_software`, `swu_mode`, `swu_version` from the U-Boot env and does nothing when
  `swu_mode` is empty. Otherwise it runs `swupdate` with up to 3 retries. A/B layout details are in
  system-boot.md. (E4, E24)

### What a replacement must do

Keep the queue contract for cmd 1605 (version reply) so master-server and the touchscreen show
versions. The install path itself can stay the stock shell scripts. A no-cloud build keeps USB
updates and drops the cloud check in app-server.

---

## 8. wifi-server

Not stopped, probed or traced (rule: Wi-Fi must not drop). Static and log facts only.

- Talks to `wpa_supplicant` through control sockets `/tmp/wpa_ctrl_<pid>-1` and `-2` (client
  ends), using `libwifimg-v2.0.so`. (E3)
- Queue pair with master (`origin 11`). Logs "Wifi Get Device Wifi Info Req" on cmd 108. (E25)
- Compiled-in hosts: `api.crealitycloud.com`, `api.crealitycloud.cn`, `api-dev.crealitycloud.cn`,
  `admin-pre.crealitycloud.com`, `admin-pre.crealitycloud.cn`. Inferred: internet reachability check
  or region selection. (E21)
- Reads `/etc/resolv.conf` nameservers. `/etc/config/smartlinkd` exists (inferred: phone-assisted
  Wi-Fi setup). (E5, E21)
- Monitor restarted it 97 times in its log history, often every 30 s for minutes at a time
  around boot. Inferred: it exits when Wi-Fi is not yet up. (E10)

What a replacement must do: answer master's Wi-Fi queries (scan list, connect, current status) and
drive wpa_supplicant. Message formats are open (Q9).

---

## 9. device_manager and refresh_device_status

### Purpose

A small ubus service that holds hot-plug state for other daemons. (E26)

### Interfaces

ubus objects, each with `status` (no args) and `set_state`:

| Object | `set_state` args | `status` reply on this unit |
|---|---|---|
| `udisk` | `mount` int, `path` str | `{"udisks":{"udisk_0":{"mount":0,"path":""},"udisk_1":{"mount":0,"path":""}}}` |
| `ethernet` | `plugged` int | `{"plugged":0}` |
| `camera` | `type` int, `online` int | `{"cameras":{"camera_main":{"online":1},"camera_sub":{"online":0}}}` |
| `laser` | `laser_plugged` int | `{"laser_plugged":0}` |
| `usb_keyboard` | `usb_keyboard_plugged` int | `{"usb_keyboard_plugged":0}` |
| `usb_rfid` | `usb_rfid_plugged` int | `{"usb_rfid_plugged":0}` |

On every `set_state` it sends a ubus notify with the packed status. Callers are the hotplug scripts
(`/etc/hotplug.d/block/10-mount`, `/etc/hotplug.d/iface/00-netstate`,
`/etc/hotplug.d/usb/60-usb-keyboard`) and the helper `/usr/bin/ubus_call`. (E26)

### USB stick trigger files (inferred from strings, not exercised)

When a USB disk is mounted, device_manager looks for these names on it and acts:

| File on the stick | Action |
|---|---|
| `wipe_all` | sends `all` to `/var/run/wipe.sock` (factory wipe, section 10) |
| `factory_stress_test` | sets the stress-test flag with `clear_sn_mac.sh` and reboots |
| `pcba_test` | sets the PCBA test flag, resets the MCUs |
| `machine_test` | creates `/tmp/creality/machine_test` and restarts the app set |

(E26) See S8.

### Lifecycle

procd instance with no respawn. Not killed during this work. Inferred: if it dies, nothing restarts
it until reboot.

`refresh_device_status` (START=16, after device_manager) runs once at boot: if
`/mnt/exUDISK` is mounted it calls `ubus_call udisk set_state 1 /mnt/exUDISK`. If
`/dev/serial/by-id/creality-laser` exists and `/tmp/.laser_updating` does not, it sets
`laser_plugged` 1. If the timelapse pid in `/var/run/main_timelapse.pid` is alive it sets the main
camera online. (E4)

---

## 10. log_main, mdns, wipe_data, adbd, nginx

### log_main

- Static Go binary, started by `/usr/bin/report.sh start` with `start-stop-daemon -b -m -p
  /var/run/log_main.pid`. Monitor uses `report.sh restart` to restart it. (E28)
- Binds the unix datagram socket `/tmp/sys_sock` (inferred: other daemons send event records to
  it). Uses inotify. (E3)
- Inferred purpose: usage and event data collection ("alchemistp"). Strings reference
  `/mnt/UDISK/creality/alchemistp/uptime.json` (exists, 24 bytes), `UploadDataOffset.json`,
  `/mnt/UDISK/printer_data/database/` (a Moonraker SQL db name), print history and statistics
  JSON, `system_config.json`, `user_info.json`, `user_data_not_deleted.json`, and
  `/tmp/camera_main`. (E28)
- Compiled-in network targets: `https://devdata.cxswyjy.com/api/v1/` (data upload, inferred),
  `api.crealitycloud.com`, a private test address, and public "what is my IP" services
  (`icanhazip.com`, `ident.me`, `ifconfig.me`, `api.ipify.org`, `ip.42.pl`, `ipinfo.io`,
  `ipecho.net`). No connection to any of them was open during observation. (E28)
- `system_config.json` has `data_collect` 1 and `agree_privacy` 1 on this unit. Whether
  `data_collect` 0 stops log_main is open (Q10). (E22)

A replacement: none needed. A no-cloud build should stop it and remove it from Monitor's view.

### mdns

- Command line `mdns --service _Creality-<device-id>._udp.local --port 5353 --hostname <hostname>`.
  The init script gets the serial from `get_sn_mac.sh sn` and the hostname from `hostname`. (E2, E4)
- Binds UDP 5353 on 0.0.0.0 and `::`. Built on the public-domain `mdns.h` library by Mattias
  Jansson (its example program options `--discovery`, `--query`, `--service`, `--dump`,
  `--hostname`, `--port` are present). (E2, E27)
- Inferred records: PTR for the service type, SRV pointing at `<hostname>.local` port 5353, A and
  AAAA for the host, TXT with serial and MAC fields (strings `SN_XXX`, `MAC_XXX`). Sends announce
  at start and goodbye at exit. Records were not captured on the wire (Q11). (E27)
- The service type embeds the serial, so clients find printers by browsing `_services._dns-sd._udp`
  and matching `_Creality-` (inferred).

A replacement: any mDNS responder (Avahi, umdns) that publishes the same names. Creality Print also
finds printers by IP plus `GET /info`.

### wipe_data

- Listens on unix stream socket `/var/run/wipe.sock` (mode 0755, root only). Reads one command:
  `part` or `all`. (E27)
- Actions on wipe (from strings): stop klipper, app set, AI middleware, device_manager, mdns, the
  UVC helper, swap off, delete `/mnt/UDISK/ai_image`, `/mnt/UDISK/timelapse`, `lost+found`,
  `system_config.json`, everything under `/mnt/UDISK` except `creality` and
  `machine_production_info` (inferred: `all` also removes `/overlay/upper/*`), reset the MCUs, sync,
  `reboot -f`. Which steps belong to `part` and which to `all` is open (Q12). (E27)
- Triggered by the touchscreen reset and by the `wipe_all` USB file (section 9).

### adbd

- Android adbd from the Allwinner Tina SDK. The init script sets up a configfs USB gadget
  (vendor 0x18d1, product 0xD002, "Allwinner"/"Tina", serial from `androidboot.serialno` or
  `20080411`), function `ffs.adb`, oom_score_adj -17, then runs `adbd -D`. (E4)
- `ADB_TRANSPORT_PORT` is commented out, but the script's test `[ -n $ADB_TRANSPORT_PORT ]` is
  unquoted and always true, so the env var is passed empty. (E4, E30)
- Listens on TCP 0.0.0.0:5037. A host-protocol request `host:version` from the LAN got
  `FAIL` + `device offline`, so it speaks the ADB host protocol to anyone on the network. (E2, E30)
- UDC bound: `4100000.udc-controller`. (E30)

### nginx

`/etc/nginx/nginx.conf`: one server on 4408, root `/usr/share/fluidd`, SPA fallback to
`index.html`, `/websocket` and `/(printer|api|access|machine|server)/` proxied to Moonraker
127.0.0.1:7125, `/webcam/` to `/webcam4/` proxied to 127.0.0.1:8080..8083 (nothing listens there on
the K2). No auth, `client_max_body_size 0`. Also present: `restrict_locally`, `uci.conf.template`
(stock OpenWrt, unused). (E5)

---

## 11. Cloud traffic (for a no-cloud build)

| Host | Port, protocol | Process | Data | When |
|---|---|---|---|---|
| `mqtt.crealitycloud.com` (`.cn` in China builds) | 1883, MQTT without TLS | app-server | telemetry every 3 s, attributes incl. LAN IP, file names, factory serial, CFS contents, remote commands down | always while bound and online |
| `pre-tb-iot.crealitycloud.com` | 1883, MQTT | app-server | pre-production broker | only with a non-production `server_config` (inferred) |
| `api.crealitycloud.com` / `.cn` | 443, HTTPS | app-server, wifi-server, log_main | firmware check (hourly timer), print start reports with thumbnails (`localPrint`), user info, timelapse submit, AI notices, log upload | on events and timers |
| `admin-pre.crealitycloud.com` / `.cn`, `api-dev.crealitycloud.cn`, `http://api-dev.crealitycloud.cn` | 443/80 | app-server, wifi-server | dev and pre-production APIs | selected by `server_config`/`deploy_setting` (inferred) |
| `pic2-creality.oss-accelerate.aliyuncs.com`, `oss-us-east-1.aliyuncs.com`, `oss-cn-hangzhou.aliyuncs.com` | 443/80 | app-server | print preview pictures, timelapse videos, logs (Aliyun OSS and VOD SDKs) | after print start, after timelapse, on log export |
| `pic-cdn.creality.com`, `pic2-cdn.creality.com`, `pic-cdn-dev.creality.com` | 443 | app-server | picture URLs | when building upload results |
| `file2-cdn.creality.com` | 443 | app-server | downloads 3MF files for cloud prints | on `set:print` RPC |
| `qr.creality.com`, `www.crealitycloud.cn/product` | none | app-server | only encoded in the bind QR code | |
| `devdata.cxswyjy.com` | 443 | log_main | usage data (inferred) | unknown schedule |
| `icanhazip.com`, `ident.me`, `ifconfig.me`, `api.ipify.org`, `ip.42.pl`, `ipinfo.io`, `ipecho.net` | 80/443 | log_main | public IP lookup | unknown schedule |
| `ntp5.aliyun.com`, `0.openwrt.pool.ntp.org`, `0.cn.pool.ntp.org` | 123 UDP | ntpd (OpenWrt) | time | always |
| cloud video (TURN/signaling) | various | `webrtc <device-id> 2` | camera stream | on `set:livestream`. Covered in camera-ai.md |

Only the MQTT session was open during observation. (E3, E20, E21, E28, E31)

No-cloud build checklist (proposal, nothing changed yet):

1. Do not start app-server, log_main, `webrtc` (cloud). Monitor restarts them by path, so the
   replacement Monitor must drop them from its list, or the stock binaries must be replaced by
   inert stand-ins that keep the queue contract.
2. Keep web-server (or a replacement) and the LAN camera (`webrtc_local`).
3. Keep USB firmware updates through upgrade-server.
4. Optionally block the hosts above at DNS level as a second layer.

---

## 12. Security findings

| Id | Finding | Severity | Evidence |
|---|---|---|---|
| S1 | **The HTTPS private key is downloadable without auth.** `GET /downloads/defData/cert/server.key` on port 80 returns 200 with the 1704-byte PEM key for the certificate web-server uses on 443. The key and certificate ship in the firmware image, so they are the same on every K2 with this firmware (inferred). TLS on 443 gives no protection against anyone on the LAN or anyone who owns another K2. We confirmed with HEAD only and did not download the key. | High | E9, E15 |
| S2 | **No authentication on the device socket.** Any LAN host can send `set` commands on 80, 443 and 9999: `gcodeCmd` (arbitrary gcode), `setPrinterCfg` (writes printer.cfg), `restartKlipper`, `resetSystem`, `linuxUpgrade`, `mcuUpgrade`, `exportLog`, heaters, motion, print start and stop. | High | E11, E16 |
| S3 | **ADB host protocol open on 0.0.0.0:5037.** adbd answers the ADB host protocol from the LAN. It reported "device offline" because no USB host is attached, so a shell over TCP was not shown, but the port should not be open. | Medium (High if a transport comes online) | E30 |
| S4 | **Video token signing key is a constant in the binary.** The `videoToken` JWT is HS256 with a fixed key, and its claims are the model and serial (the serial is public in `/info` and mDNS). Anyone can mint valid tokens for any K2. | Medium | E8, E11 |
| S5 | **Cloud MQTT is unencrypted.** app-server uses the non-TLS paho client to port 1883. Telemetry, LAN IP, file names, factory serial and remote commands (including print start by URL) cross the internet in clear text, and the device token is sent in clear at connect (inferred). | High | E3, E21 |
| S6 | **Unauthenticated crash (DoS).** `{"method":"get","params":{"reqProbedMatrix":1}}` killed web-server on 2026-10-15 21:33:54. Monitor restarted it after about 11 s. | Medium | E10 |
| S7 | **Information disclosure on port 80.** `/info` gives serial and MAC. `/get` echoes request headers. Directory listings expose thumbnails, timelapse videos, gcodes, calibration files. `/sse` keeps a connection open forever. CORS `*` on everything, so any web page a LAN user opens can read these. | Medium | E9 |
| S8 | **USB stick trigger files.** A stick with a file named `wipe_all` (or `factory_stress_test`, `pcba_test`, `machine_test`) makes device_manager wipe, reboot or restart services without any prompt (inferred from strings, not exercised). Physical access only. | Low | E26 |
| S9 | **LAN prints are reported to the cloud.** Every print start sends the file name and preview picture to `api.crealitycloud.com` and Aliyun OSS when the printer is bound. log_main has its own data upload path and public-IP lookups. | Privacy | E20, E28 |
| S10 | **Log archive password is a constant in the binary.** `exportLog` uses one fixed 7z password for every unit, so the "encrypted" archive protects nothing. | Low | E11 |
| S11 | **Dead TLS listener on 9998.** Harmless today, but it is attack surface with no function. | Info | E19 |

---

## 13. Open questions

Q1. Are the SysV queue keys the same after a reboot? They look like `ftok()` values on a path with
device number 5 (`/proc` on this unit), and /proc inode numbers can change. Needs one reboot with
`/proc/sysvipc/msg` captured before and after (user decision, reboot not allowed in this work).

Q2. What does "origin" in the 16-byte queue header mean (sender or target module), and what are the
other 8 bytes? Owned by the core-ui.md spec, needed here.

Q3. Binary layout of `device_state_shm`, `materail_box_shm`, `print_object_shm`. Needed for a
web-server replacement that keeps master-server. Alternative: build the replacement on Moonraker
plus the queues and skip the shm.

Q4. Was 9998 meant to be WSS for the phone app? Does any Creality client ever use it?

Q5. Does Creality Print use `POST https://<printer>/call/webrtc_local` with the `videoToken` on
this firmware, given `features` lists `videoInfo.videoEncryption`? Needs a capture of Creality Print
opening the camera.

Q6. What filename form does `/downloads/thumbnail/{filename}` expect?

Q7. Exact multipart field names Creality Print uses for `/upload`. Needs a capture of one upload
(safe, it only writes a gcode).

Q8. Does master-server or the touchscreen misbehave when app-server is absent? Test by stopping it
for a few minutes on an idle printer (allowed, not done this session, see section 15).

Q9. wifi-server queue message formats (scan, connect, status). Needs a trace while the user changes
Wi-Fi on the touchscreen. User decision because Wi-Fi may drop.

Q10. Does `data_collect: 0` in `system_config.json` stop log_main uploads?

Q11. Exact mDNS records (TXT keys and values). Capture with any mDNS browser on the LAN.

Q12. Which wipe steps belong to `part` and which to `all`.

Q13. Why did display-server stop logging 2 s after the web-server crash and get restarted by
Monitor 36 s later (section 15)? Shared queue blocking, or coincidence?

---

## 14. Evidence

All on 2026-10-15 unless noted.

- E1. `file` and `objdump -p` (NEEDED entries) on the binaries in the firmware snapshot. md5 of
  web-server and app-server on the printer equal the snapshot.
- E2. `netstat -tulpn` and `ps w` on the printer.
- E3. `/proc/<pid>/cmdline`, `/proc/<pid>/environ` (secrets filtered), `/proc/<pid>/fd`, socket inodes
  matched against `/proc/net/tcp`, `tcp6`, `udp`, `unix`.
- E4. Init scripts read from the snapshot: `/etc/init.d/app`, `adbd`, `device_manager`, `mdns`,
  `wipe_data`, `S99swupdate_autorun`, `refresh_device_status`, `webrtc`.
- E5. `/etc/nginx/nginx.conf` and `/etc/config/*` listing from the snapshot and printer.
- E6. `/proc/sysvipc/msg`, `/proc/sysvipc/shm`, `/proc/sysvipc/sem`, `ls -la /tmp/shm`, thread
  names of `lspid`/`lrpid` from `/proc/<tid>/status` and `/proc/<tid>/comm`.
- E7. `strace -f -e trace=msgrcv,msgsnd -xx` on web-server, app-server, upgrade-server for 12 s, and a
  6 s full strace of web-server.
- E8. web-server logs, 725,544 lines from 2026-10-09 to 2026-10-15 (current plus 9 rotations),
  parsed for every onmessage, send and response line. app-server logs current plus 2 rotations.
- E9. GET (and one HEAD) requests from the Mac with Python `http.client` to ports 80 and 8443 for
  every route in the binary's route table, 2026-10-15 21:16 to 21:40.
- E10. Our `get reqProbedMatrix` at 21:33:51 (log line "get probed matrix from printer.cfg" at
  21:33:54 is the last line of that process), new web-server pid 15059, Monitor.log line
  "web-server process restart" at 21:34:05, k2ctl client re-established, shim still mapped.
  Monitor.log history: 97 wifi-server, 78 web-server, 5 display-server, 1 master-server restarts.
- E11. `strings` on web-server: route table, the get and set dispatch key list, state key list,
  JWT library and claim names, log format strings, protobuf file name.
- E12. `log_config.json`, device_manager.log, Monitor.log formats.
- E13. web-server log lines from HttpdHandler for two uploads (2026-10-10 and 2026-10-15) and the
  following ServerMessage lines.
- E14. `/etc/ld.so.preload`, k2ctl `deploy/PORT-443-NOTES.md`, `grep bindshim /proc/<pid>/maps`.
- E15. Certificate fetched from 8443 compared by SHA-256 fingerprint with `/usr/share/cert/server.crt`
  (equal). `cmp` of `/usr/share/cert/server.key` and `/etc/sysConfig/defData/cert/server.key` (equal).
  `openssl x509` on `ca.crt` and `server.crt`.
- E16. Live device socket session from the Mac with websocket-client: first frame (79 keys), 30 s of
  pushes, timing per key. Full-state frame also logged by web-server ("send all attribute").
- E17. Upgrade handshake headers on 9999, and first frames on `ws://:80/` and `wss://:8443/`,
  `wss://:8443/websocket`.
- E18. Live `get` requests, one connection each: reqHistory, reqElapseVideoList, reqPrinterCfg,
  diskTotalSize, diskUsedSize, cfsList, nozzleList, reqPrintObjects, ReqPrinterPara, boxConfig,
  materialBinStatus.
- E19. TLS handshakes to 9998 from Python `ssl` (TLS 1.2 and 1.3) and `openssl s_client`, with a
  concurrent strace of web-server (accept, read ClientHello, write alert 40, close, no file opens).
- E20. app-server logs: init parameters, MQTT connect and subscribe lines, telemetry and attribute
  payload keys (228,675 telemetry lines), RPC "parse method" lines, firmware check request and
  reply, `localPrint` reply shape (keys only).
- E21. `strings` on app-server, wifi-server and `/usr/lib/libcrealitycloud.so` (copied from the
  printer for local analysis): hostnames, REST paths, MQTT topics, paho library names. Hostnames
  resolved from the Mac.
- E22. `ls` of `/mnt/UDISK/creality/userdata/cloud`, `/mnt/UDISK/creality/upgrade`. Key names (not
  values) of the cloud JSON files. `system_config.json` and `system_version.json`.
- E23. upgrade-server.log.
- E24. `/etc/ota_bin/local_ota_update.sh` and `/sbin/swupdate_cmd.sh` read on the printer.
- E25. wifi-server.log and master-server.log first lines per source location.
- E26. `ubus list`, `ubus -v list <object>`, `ubus call <object> status` for the six objects.
  `strings` on device_manager. `/etc/hotplug.d` listing.
- E27. `strings` on wipe_data and mdns.
- E28. `strings` on log_main, `/usr/bin/report.sh`, `/proc/<pid>/status` (PPid 1),
  `/mnt/UDISK/creality/alchemistp` listing.
- E29. Monitor `strings` (watched paths, check command), `ubus call service list` for `app` and
  `device_manager`.
- E30. adbd environ (`ADB_TRANSPORT_PORT=` empty), `host:version` request to 5037 from the Mac,
  `/sys/kernel/config/usb_gadget/g1/UDC`.
- E31. `/proc/net/tcp` established connections: only app-server to 47.253.214.226:1883 outbound,
  plus loopback and our SSH.

---

## 15. What we did to the printer during this work

Checked first: Moonraker `print_stats.state` = `complete` (idle). Nothing persistent was changed.

- Read-only: ps, netstat, /proc, ubus `status` calls, log files copied to the Mac (private
  scratch, not in this repo), libcrealitycloud.so copied to the Mac (private scratch).
- strace bursts of 6 to 12 s on web-server, app-server, upgrade-server. Output files in `/tmp` were
  deleted. No strace left running.
- HTTP GETs and one HEAD from the Mac. Device socket sessions with `get` only. No `set` sent.
- **Unplanned: web-server crashed** on our `get reqProbedMatrix` at 21:33:54. Monitor restarted it
  at 21:34:05 (old pid 4221, new pid 15059). Verified: ports 80, 8443, 9998, 9999 bound again, the
  443 shim still active, k2ctl reconnected. We did not repeat the request.
- **Possibly related: display-server restarted.** Its log stops at 21:34:03 and Monitor restarted it
  at 21:34:41 (new pid 15298). The touchscreen UI came back (`UI init finish` at 21:34:49). Cause not
  established (Q13). Another session was also working on the printer at the time (files `/tmp/cr_*`
  that are not ours).
- Planned stop/restart tests of app-server, upgrade-server, log_main and device_manager were skipped
  after the unplanned restarts. Respawn behavior is documented from Monitor's strings and logs
  instead.


## Appendix A. Device socket set payloads and fans (added 2026-10-16)

From our own client work on this printer (2026-09-09 to 09-10) [O]. Copied here so builders don't
need other docs.

Client to printer, one JSON text frame each:

- Read: `{"method":"get","params":{"boxsInfo":1,"boxConfig":1,"reqMaterials":1,"reqGcodeFile":1,"getToken":1,"cfsList":1,"nozzleList":1}}` (any subset).
- Write: `{"method":"set","params":{<key>: <value>}}`, one key per frame.
- `set` keys seen from the stock UI: `gcodeCmd`, `feedInOrOut`, `feedOption`, `opGcodeFile`,
  `modifyMaterial`, `setPosition`, `errorHandling`, `stop`, `pause`, `cleanErr`, `autohome`,
  `repoPlrStatus`, `deleteHistory`, `ctrlVideoFiles`, `boxConfig`, `colorMatch`, `loadNozzle`,
  `videoElapse`, `speedMode`, `modelFanPct`, `lightSw`, `fanCase`, `fanAuxiliary`, `fan`,
  `excludeObjects`.
- On/off values are integers 0 or 1: `{"lightSw":1}`, `{"fan":1}`, `{"fanCase":0}`.

`boxsInfo` reply shape (C8):

- `boxsInfo.enable` (0/1), `colorMatch` (list of `{id:"T1A", boxId, materialId}`),
  `same_material` (list of `[material_code, color, [ {boxId, materialId} ], type_name]`),
  `materialBoxs` (list).
- In `materialBoxs`, `type` 1 is the external spool holder (`id` 0) and `type` 0 is a CFS unit
  (`id` 1..4). A CFS entry has `materialBoxName`, `sn` (redact), `temp`, `humidity`, `state`.
- Each box has `materials` (bays `id` 0..3 = A..D), each with `vendor`, `type`, `name`, `rfid`,
  `color` (`#0RRGGBB`, a leading zero nibble), `minTemp`, `maxTemp`, `pressure`, `percent`,
  `selected`, `editStatus`, `state`.
- `rfid` is Creality's material id (`01001` Hyper PLA, `06001` CR-PETG, `07002` Hyper PC, `09001`
  EN-PLA+). Moonraker's `box.material_type` is the same id with a leading `0`.

`modifyMaterial` (write one bay): `{"modifyMaterial":{"boxId":1,"boxType":0,"id":0,"rfid":"","type":"PC","vendor":"...","name":"...","color":"#0ffffff","minTemp":250.00000001,"maxTemp":270.00000001,"pressure":0.03}}`.
The stock UI adds 1e-8 to temperatures to force floats. Non-Creality entries are stored with `rfid`
"0". Empty strings and zero temperatures reset a bay. `colorMatch` per file:
`{"colorMatch":{"path":"<gcode path>","list":[{"id":"T1A","boxId":1,"materialId":0}]}}`, set by the
slicer when sending a job, not to be changed during a job.

Fans [O], verified against the Klipper pins:

| Fan | Klipper object | M106 index | socket on/off key | socket percent field |
|---|---|---|---|---|
| Part (model) fan | `output_pin fan0` + `output_pin fan0_en` | `P0` | `fan` | `modelFanPct` |
| Case (chamber) fan | `output_pin fan1` | `P1` | `fanCase` | `caseFanPct` |
| Auxiliary (side) fan | `output_pin fan2` | `P2` | `fanAuxiliary` | `auxiliaryFanPct` |

- Percentages only work through gcode (`M106 P<idx> S<0..255>`). The socket ignores `set` of the
  `*Pct` keys. `M107 P<idx>` turns one off. A bare `M107` clears fan0 and fan2, not the case fan.
- The socket on/off keys drive the fan to 100 %.
- The pin value is the duty after a firmware fan curve, not the requested percent.
- `temperature_fan chamber_fan` is a separate temperature-controlled filter fan (35 C target).
- Device socket `state`: 0 standby, 1 printing, 2 complete, 3 failed, 4 aborted, 5 paused (Creality
  Print 7.3's table; appendix A). Treat Moonraker's `print_stats.state` as the source of truth (C7).
