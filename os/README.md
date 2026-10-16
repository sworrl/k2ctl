# Open userland for the Creality K2

Free-software replacements for everything Creality runs on the K2 outside Klipper: the core
daemon, the touchscreen, the camera, the update path and the cloud link (which goes away).
Built clean-room from `../docs/cleanroom/` only. See `../docs/cleanroom/README.md` for the rules.

Goal (owner, 2026-10-15): full FOSS with minimal danger. Userland, networking and screen first.
Any FOSS slicer can print to it, mainline OrcaSlicer first. Klipper and its closed modules are NOT
touched in this phase.

## Rules for builders

- Read ONLY: `docs/cleanroom/*.md` in this repo, this `os/` folder, and public sources (upstream
  Klipper, Moonraker docs, LVGL, OpenWrt, go2rtc/MediaMTX, RFCs, OrcaSlicer). Record which ones in
  `docs/cleanroom/LOG.md` (your row and the statement at the top of its implementation table).
- NEVER read: Creality binaries anywhere, `re/`, `docs/touchscreen-ui.md`, the session scratchpad
  (anything under `/private/tmp/claude-*`), or the printer's `/usr/bin` files. Don't SSH to the
  printer: on-printer testing is done by the spec side.
- If the spec is unclear, add the question to `docs/cleanroom/QUESTIONS.md` and pick the safest
  behavior for now. Never guess anything that moves a motor or heats something.
- No AI attribution in code, comments or docs. Author is sworrl. Don't commit, the owner reviews.
- Plain operational comments, matching k2ctl's style.

## Components

| Dir | Binary | Replaces | Language |
|---|---|---|---|
| `core/` | `k2core` | master-server, web-server, app-server, upgrade-server, wifi-server, device_manager, log_main, audio-server, Monitor | Go, static ARMv7 |
| `screen/` | `k2screen` | display-server | C, LVGL 9, static ARMv7 (zig cc) |
| `media/` | `k2cam` + config | cam_app, webrtc_local, webrtc (cloud), AI hooks, timelapse | Go and/or go2rtc |
| `slicer/` | profiles, macros | (new) | OrcaSlicer JSON, Klipper cfg |
| `system/` | install, switch, revert | init scripts, Monitor, cloud, adb, OTA | POSIX sh (busybox ash) |

## How they fit

```
 OrcaSlicer / Fluidd / k2ctl / Creality Print (optional)
        |  HTTP+WS                      | device socket compat (9999, 80)
        v                               v
   Moonraker :7125  <---- agent ----  k2core  ----> /tmp/klippy_uds (only if a duty needs it)
        |                               ^
        v                               |  Moonraker JSON-RPC (as a normal client)
   Klipper (stock, closed modules)    k2screen (fb0 + touch)
        
   k2cam: /dev/video0 -> WebRTC (8000 compat), snapshot JPEG, RTSP, M5001 timelapse
```

- **k2core is a Moonraker agent.** It connects to `ws://127.0.0.1:7125/websocket`, identifies with
  `server.connection.identify` (type `agent`, name `k2core`), and registers remote methods with
  `connection.register_remote_method` when Moonraker has it. The stock K2 Moonraker doesn't, so
  that's optional and the methods are reached through `server.extensions.request`. Clients call them through Moonraker's
  `printer.gcode.script`-style macros or directly as agent methods (see Moonraker docs, "Agent API").
  Methods (names fixed, payloads defined by core and written in `core/API.md`):
  - `k2core_status`: everything the screen needs that Moonraker doesn't have (CFS bays, chamber, wifi,
    system, current faults, print prep stage).
  - `k2core_print_start {filename, slot_map?}`: the full stock-equivalent print start (prep steps,
    CFS enable and slot mapping, checks) then the print. Also triggered automatically for prints
    Moonraker starts, so Orca/Fluidd prints get the same prep.
  - `k2core_cfs_set {box, slot, material, color}`, `k2core_cfs_action {box, slot, action}`.
  - `k2core_wifi_*`, `k2core_system_*` (reboot, logs, update from a local file only).
  - Faults are pushed as Moonraker agent events (`k2core:fault`, `k2core:state`).
- **Device socket compat (on by default, LAN only):** k2core serves the stock JSON WebSocket on
  9999 (and the HTTP paths Creality Print needs on 80) so Creality Print still works, LAN only,
  never the cert download, never the dangerous `set` commands (see network-cloud.md security list).
- **k2screen talks only to Moonraker** (state, files, gcode, agent methods). No private IPC.
- **k2cam** keeps `POST /call/webrtc_local` on 8000 for compatibility, plus a snapshot URL and RTSP.

## On the printer

- Everything installs under `/mnt/UDISK/openk2/` (survives firmware updates; see system-boot.md).
- procd init script `/etc/init.d/openk2` starts k2core, k2screen and k2cam with procd respawn (no
  Monitor).
- `openk2 switch` (system/): stop `/etc/init.d/app` and the stock camera/webrtc/log/device services,
  disable their autostart, start ours. `openk2 revert`: the exact opposite, back to stock. Both are
  idempotent and leave Klipper and Moonraker running throughout.
- Cloud: no outbound connections to the hosts listed in network-cloud.md and camera-ai.md. adbd off.

## Safety

core-ui.md lists the safety duties master-server performs and whether Klipper already covers them.
k2core must cover every duty Klipper doesn't, before `switch` is allowed on a printer: fault
handling and pausing, heaters off after a stop, power-loss resume prompt (or a clear "not supported,
print restarts" message), Z reference before printing, runout handling. `switch` refuses to run while
a print is running or paused.
