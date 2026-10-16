# k2core design

k2core replaces the duties of master-server, web-server, app-server, upgrade-server,
wifi-server, device_manager, log_main, audio-server and Monitor that matter once the stock
touchscreen and cloud are gone. It is one static Go binary, a Moonraker agent, with no cloud
code and no outbound connections. Time comes from OpenWrt's own ntpd, whose servers system/
(or k2core with `ntp.manage`) sets.

## Shape

```
 k2screen / Fluidd / scripts                 Creality Print (optional, LAN only)
        | server.extensions.request               | ws :9999, http :80
        v                                         v
   Moonraker :7125  <==== agent websocket ====  k2core  ---- devsock (off by default)
        |                                         |
        v                                         +---- /tmp/klippy_uds (3 endpoints only)
   Klipper (stock)                                +---- uci, beep.sh, reboot (exec, no shell)
                                                  +---- wpa_supplicant control socket (Wi-Fi)
```

| Package | Job |
|---|---|
| `cmd/k2core` | flags, config, log file with one rotation |
| `internal/moon` | Moonraker JSON-RPC client: identify as agent, register methods, answer relayed requests, events, reconnect with backoff 1 s to 30 s |
| `internal/klippy` | Klipper API socket client, one short connection per call |
| `internal/printer` | merged Klipper object status, loose type accessors (Creality objects mix strings and numbers) |
| `internal/cfs` | box and rack status to a typed view, tool and slot names |
| `internal/gcodefile` | reads a job file: model, nozzle, temps, max Z, filament types, tools used, START_PRINT and G28 before the first move |
| `internal/prep` | builds the print start plan from the specs, runs it step by step |
| `internal/safety` | heater timeouts, shutdown, runout and power-loss detection (pure, fake clock in tests) |
| `internal/faults` | key code table (`codes.json`), fault line parser, history file |
| `internal/wifi` | wpa_supplicant control-socket client, WPA key derivation |
| `internal/sysinfo` | system facts, log archive, reboot, local update, NTP via uci, beep |
| `internal/devsock` | Creality device-socket compat server |
| `internal/core` | the service: wires all of the above, agent methods, state and fault events |

Connecting: only `server.connection.identify` (type `agent`) is required.
`connection.register_remote_method` is tried and treated as optional. The stock K2 Moonraker
has the extensions component but not that method (-32601, seen live 2026-10-16); k2core logs it
once and stays connected. Client calls arrive as JSON-RPC requests on the agent's own
websocket (Moonraker's `server.extensions.request`) and events go out with
`connection.send_event`, so nothing but the Klipper hook depends on registration.

If Moonraker is down, safety keeps running. k2core polls Klipper directly on its API socket
(`objects/query` every 5 s) and sends safety gcode (`TURN_OFF_HEATERS`, `PAUSE`,
`CANCEL_PRINT`) with the socket's `gcode/script` endpoint. It logs `MOONRAKER DOWN` once a
minute until Moonraker is back. Not available meanwhile: screen calls, events, Klipper fault
lines (they come from Moonraker's gcode output), and print starts.

k2core reads Klipper state by subscribing through Moonraker (the objects in
`printer.Objects`, only those Klipper has). It also re-queries every 5 s in case notifications
are not delivered to agent connections (QUESTIONS.md). It writes to Klipper only through
`printer.gcode.script`, three Klipper endpoints over the API socket, and Moonraker's
`printer.print.pause|resume|cancel`.

It does not touch the stock IPC (SysV queues, shared memory). Those only matter while stock
daemons run, and `openk2 switch` stops all of them together.

## Print start

The stock flow (core-ui.md 9, klipper-extras.md 17) is: CFS enable, slot map, filament conflict
check, resets, then either master-server's own homing, Z reference, heating and cleaning followed
by `PRINT_PREPARED`, or the file's `START_PRINT` doing that work when `prepare=0`.

k2core has two modes (`print.mode`):

- **`macro` (default).** k2core runs the checks, power-loss clear, CFS enable and slot map,
  conflict check, light and resets, then starts the file. The file's `START_PRINT` does homing,
  Z reference, nozzle cleaning and heating, exactly as it does today for any Moonraker job
  (klipper-extras.md 17.3). This moves no motor in a way the stock firmware does not already
  do for Fluidd and Orca jobs. To make sure the Z reference really happens, k2core blocks files
  that move before any `START_PRINT` or `G28`, and files whose `START_PRINT` lacks
  `EXTRUDER_TEMP` and `BED_TEMP`.
- **`stock`.** k2core also sends master-server's observed sequence (`G28 X Y`, heating,
  `G28 Z`, `NOZZLE_CLEAR`, `NEXT_HOMEZ_NACCU` + `G28 Z`, optional regional mesh, PA) and
  `PRINT_PREPARED`, so `START_PRINT` skips its own prep. Two parts of the logged sequence are left
  out on purpose: `ZDOWN` / `SET_POSITION Z=270` / `SAFE_MOVE_Z` (ZDOWN is not a Klipper command
  on this printer, QUESTIONS.md D5, and `SET_POSITION` without it would set a false Z) and
  `CXSAVE_CONFIG` (may restart Klipper, C4). Not yet run by k2core on a printer. Use only after
  on-printer verification.

Every step can be skipped (`print.skip`, or `skip` per call). `start` cannot. The first failing
command stops the run: no later command is sent, `TURN_OFF_HEATERS` is sent, and fault 9003 is
recorded. `k2core_print_cancel` stops after the current command the same way.

Slot map: tools come from the file's `Tn` lines. `Tn` is logical slot `T{n/4+1}{A..D}`. The
physical slot comes from the call's `slot_map`, else the map stored with `k2core_cfs_map`
(used once), else identity. k2core sends `BOX_MODIFY_TN <logical>=<physical>` for each used tool
whose current box map differs, so a map left over from an earlier job never leaks into the next
one. Material check: the file's `filament_type` for each tool against the slot's type name from
`box.same_material`. A mismatch blocks unless `print.allow_material_mismatch`.

Validation limits (defaults): model string contains `K2` or `F021`, max Z 270 mm, bed 115 C,
nozzle 350 C, chamber 60 C, nozzle diameter check off until set.

## Moonraker-started prints

Orca and Fluidd start jobs with `printer.print.start`, which sends `SDCARD_PRINT_FILE` straight
to Klipper. master-server never got a chance to prep those. Two ways k2core handles them:

1. **Hook (opt-in; does NOT work on the stock K2 Moonraker).** It needs
   `connection.register_remote_method`, which the stock K2 Moonraker lacks. With the hook
   installed there, every print start fails in Klipper ("remote method not registered"); k2core
   logs a warning and shows `hook_usable: false`. Only for a Moonraker that has the method. `klipper/k2core_hook.cfg` renames `SDCARD_PRINT_FILE` to
   `_K2CORE_SDCARD_PRINT_FILE` and replaces it with a macro that calls the agent method
   `k2core_print_request`. k2core then runs the full prep and starts the file with the renamed
   command. k2core detects the hook from `objects/list` and always starts files with the
   renamed command when it is present, so there is no loop. If k2core is down, Klipper's
   `action_call_remote_method` errors and the print does not start (fails closed). A refused
   start becomes fault 9003 with the reasons, since the slicer that sent it can't see a reply.
   Power-loss resume (`ISCONTINUEPRINT`) passes through untouched.
   Installing the include is the slicer/system builders' call; it is the only Klipper config
   change and it is one line to remove.
2. **Observer (always on unless `print.observe` is false).** Without the hook, k2core sees
   `print_stats` go to `printing` for a file it did not start. It runs the same read-only checks
   (no gcode sent), against the box map actually in place. On a blocking problem it applies
   `print.on_problem`: `pause` (default), `cancel` or `warn`, and records fault 9005. Klipper
   runs gcode in order, so a pause sent while `START_PRINT` runs lands after it, before the
   first layer. A job that is already printing when k2core starts is never checked.

Why both: the hook gives the stock-equivalent prep to every job, but it changes Klipper config
and needs on-printer verification on Creality's Klipper fork. The observer needs no config
change and catches the dangerous cases (wrong printer, out-of-limit temps, no Z reference,
wrong or empty CFS slot) for every job from day one.

## Chamber light

`internal/light` fades `output_pin LED` (software PWM, cycle 0.01 s, value 0..1) with a series
of `SET_PIN PIN=LED VALUE=<duty>` commands, `light.steps_per_s` (25) a second over
`light.ramp_ms` (800 ms). Levels are perceptual (duty = level^`light.gamma`, 2.2) with a smoothstep
ease-in-out, starting from the pin's current value (a fresh `objects.query` of
`output_pin LED`). The timing is in k2core, never `G4`, so a fade can't stall a print. Each step's duty
is computed from wall-clock time since the fade began; each `SET_PIN` waits for its own reply
(2 s timeout) before the next tick, and ticks missed while waiting are skipped, never queued. A new
request stops the running fade before the first new step. The prep's `light` step fades in and
waits for it. Used by `k2core_light` and the device-socket `lightSw`. Same behavior as k2ctl's
`/api/light`.

Idle-off: the light is idle when `print_stats.state` is not `printing` or `paused` and
`output_pin LED` reports a value above 0. The value comes from the Moonraker subscription, so a
light turned on by anyone (k2core, k2ctl, the screen, a macro, the console) counts. Once a
second k2core checks: idle with the light on starts a `light.idle_off_min` timer (10 min), a
change of level restarts it, the light going off or a print starting cancels it. When it runs
out k2core logs one line and fades the light off over `light.ramp_ms` with the normal fade.
While that fade runs a falling value is ignored and a rising one (someone turning it on) starts
a new timer; if the pin still reads above 0 after 30 s the timer starts over. It never fires
while printing or paused, while Klipper is not ready, while the pin value is unknown (after a
Klipper restart until it is reported again), or while k2core's own prep or a CFS load/unload
runs (the prep fades the light on before `print_stats` says `printing`). `k2core_status.light`
shows the seconds left. `light.idle_off_min` 0 turns it off.

## Safety

See SAFETY.md. The monitor runs once a second on the latest snapshot and returns actions; the
service sends `TURN_OFF_HEATERS` or a pause and records a fault for each.

## Events and state

`k2core:state` carries the full `k2core_status` object and a reason, coalesced to at most two
per second. `k2core:fault` is sent once per fault. The screen can rebuild everything from
`k2core_status` after a reconnect.

## Device-socket compat

On by default since 2026-10-16 (k2ctl's dashboard and Creality Print need it). It serves only
what is listed in API.md and only to loopback, private
and link-local addresses. It never serves `/downloads/defData` (the stock key and cert), has
no directory listings, no CORS header, no libhv sample routes, never mints a video token, and
refuses `gcodeCmd`, `setPrinterCfg`, restarts, resets, upgrades, log export and motion.
`pause` and `stop` become confirms that the screen accepts or declines with `k2core_confirm`
(60 s timeout). `/info` returns zero placeholders for the serial and MAC unless
`devsock.expose_identity` is on.

## Wi-Fi and network

wpa_supplicant used to be started by wifi-server. On an openk2 install `openk2 boot` (system/)
starts it, so k2core's own start is off by default (`wifi.start_supplicant`). When turned on
(k2core run without system/), k2core checks `/proc` for `wpa_supplicant` and, only if it is
missing, starts it with the stock arguments
(`-iwlan0 -Dnl80211 -c /etc/wifi/wpa_supplicant/wpa_supplicant.conf`) and `udhcpc -b -i wlan0`.
It never restarts or stops a running supplicant.

`wpa_cli` is not on the image, so k2core speaks wpa_supplicant's control interface itself
(hostap's documented text protocol): a unix datagram socket at `<ctrl_dir>/<iface>`
(`/etc/wifi/wpa_supplicant/sockets/wlan0`, from the stock config's `ctrl_interface`). For each
command k2core binds a reply socket in `wifi.local_dir` (`/tmp/k2core-wpa-<pid>-<n>`), sends
`STATUS`, `SIGNAL_POLL`, `SCAN`, `SCAN_RESULTS`, `LIST_NETWORKS`, `ADD_NETWORK`, `SET_NETWORK`,
`ENABLE_NETWORK`, `SELECT_NETWORK`, `REMOVE_NETWORK` or `SAVE_CONFIG`, reads one reply (skipping
`<N>` event lines), and removes the socket. The stock config has `update_config=1`, so
`SAVE_CONFIG` persists networks. The SSID goes as hex and the passphrase is converted to the
64-hex WPA key (PBKDF2, IEEE 802.11i) before it is sent, so no plaintext passphrase reaches the
socket or the config file, and command arguments are never logged.

NTP: `openk2` (system/) sets the NTP servers and restores them on revert, so `ntp.manage` is off
by default. Turned on (k2core without system/), k2core sets `system.ntp.server` to `ntp.servers`, turns off DHCP
provided servers and restarts sysntpd, only when they differ.

## Configuration

`/mnt/UDISK/openk2/core.json`. Missing file: all defaults. Missing keys: defaults. Unknown keys:
k2core refuses to start (catches typos). `k2core -print-default-config` prints the defaults;
`core.example.json` is that output.

| Key | Default | Meaning |
|---|---|---|
| `moonraker.url` | `ws://127.0.0.1:7125/websocket` | |
| `moonraker.api_key` | `""` | only if Moonraker requires it for localhost |
| `moonraker.reconnect_max_s` | 30 | backoff cap |
| `moonraker.call_timeout_s` | 30 | normal calls |
| `klippy_uds` | `/tmp/klippy_uds` | Klipper API socket |
| `paths.gcodes` | `/mnt/UDISK/printer_data/gcodes` | |
| `paths.state_dir` | `/mnt/UDISK/openk2/state` | `faults.json` |
| `paths.log_dir` | `/mnt/UDISK/openk2/logs` | log archives |
| `paths.printer_logs` | `/mnt/UDISK/printer_data/logs` | klippy and moonraker logs for archives |
| `paths.mcu_version` | `/tmp/.mcu_version` | shown in system info |
| `print.mode` | `macro` | `macro` or `stock` |
| `print.skip` | `[]` | step names always skipped |
| `print.require_start_print` | true | block files with no START_PRINT or G28 before the first move |
| `print.model_match` | `["K2","F021"]` | empty list turns the model check off |
| `print.max_height_mm` | 270 | |
| `print.max_bed_c` | 115 | also the devsock bed limit |
| `print.max_extruder_c` | 350 | also the devsock nozzle limit |
| `print.max_chamber_c` | 60 | also the devsock chamber limit |
| `print.nozzle_diameter` | 0 | 0 = no check |
| `print.allow_material_mismatch` | false | |
| `print.cfs` | `auto` | `auto`, `on`, `off` |
| `print.bed_mesh` | false | stock mode regional mesh step |
| `print.pressure_advance` | `{}` | stock mode, `{"PLA": {"advance": 0.04, "smooth_time": 0.04}}` |
| `print.hook_macro` | `_K2CORE_SDCARD_PRINT_FILE` | renamed command when the hook is installed |
| `print.step_timeout_s` | 1800 | per step |
| `print.endpoint_timeout_s` | 10 | per Klipper API endpoint call |
| `print.observe` | true | check jobs started by other clients |
| `print.on_problem` | `pause` | `warn`, `pause`, `cancel` |
| `safety.heaters_off_after_cancel_s` | 60 | |
| `safety.idle_heater_timeout_min` | 30 | 0 = off |
| `safety.paused_heater_timeout_min` | 60 | 0 = off |
| `safety.power_loss_resume` | false | off until verified |
| `faults.history_max` | 200 | |
| `faults.pause_if_not_paused` | `[]` | keys like `"key784"` k2core pauses on if Klipper didn't |
| `faults.pause_wait_s` | 10 | |
| `wifi.enabled` | true | |
| `wifi.iface` | `wlan0` | |
| `wifi.ctrl_dir` | `/etc/wifi/wpa_supplicant/sockets` | wpa_supplicant `ctrl_interface` dir |
| `wifi.local_dir` | `/tmp` | where k2core binds its reply socket |
| `wifi.supplicant_conf` | `/etc/wifi/wpa_supplicant/wpa_supplicant.conf` | |
| `wifi.start_supplicant` | false | start it when not running (system/ does this on openk2 installs) |
| `wifi.wpa_supplicant`, `wifi.udhcpc` | tool names | only used with `start_supplicant` |
| `ntp.manage` | false | system/ owns NTP on openk2 installs |
| `ntp.servers` | `0.openwrt.pool.ntp.org`, `1.openwrt.pool.ntp.org` | |
| `system.allow_local_update` | false | |
| `system.update_script` | `/etc/ota_bin/local_ota_update.sh` | |
| `system.update_dirs` | `/mnt/exUDISK`, `/mnt/UDISK/openk2/update` | |
| `system.log_archives_keep` | 5 | |
| `sound.enabled`, `sound.on_fault`, `sound.on_complete` | true | |
| `sound.beep_script` | `/usr/bin/beep.sh` | |
| `cfs.load_unload_enabled` | true | `k2core_cfs_action` load/unload |
| `cfs.step_timeout_s` | 300 | per load/unload step, 30..1800 |
| `light.transport` | `http` | `http`: each fade step is a Moonraker HTTP `POST /printer/gcode/script` (k2ctl's measured-smooth path); `ws`: agent socket |
| `light.readback` | false | debug: read `output_pin LED` after each step and log it |
| `light.ramp_ms` | 800 | default fade time, 0..10000 |
| `light.steps_per_s` | 25 | 1..50 |
| `light.gamma` | 2.2 | perceptual curve, 1..4 |
| `light.idle_off_min` | 10 | fade the light off after this many minutes on with no print running or paused, 0..1440; 0 disables |
| `devsock.enabled` | true | LAN only; restores k2ctl's dashboard (ws :9999) and Creality Print |
| `devsock.bind` | `0.0.0.0` | |
| `devsock.ws_port`, `devsock.http_port` | 9999, 80 | 0 disables a port |
| `devsock.lan_only` | true | |
| `devsock.require_confirm` | true | |
| `devsock.confirm_timeout_s` | 60 | |
| `devsock.expose_identity` | false | |
| `devsock.allow_upload` | true | |
| `log.file` | `/mnt/UDISK/openk2/logs/k2core.log` | one rotation to `.1` |
| `log.max_bytes` | 2097152 | |

## What k2core does not do

- The stock IPC, shared memory and `device_state_shm` layout: not needed once all stock daemons
  are stopped together.
- AI checks, capture and timelapse (`M5001`): k2cam and k2eye (camera-ai.md).
- Screen blanking, `/tmp/load_done`: k2screen.
- mDNS: a stock responder (umdns or the stock `mdns`) as system/ decides.
- Power-loss resume: off (not testable safely yet).
- Cloud, account binding, firmware download: removed on purpose.
- Process supervision: procd respawn in `/etc/init.d/openk2` replaces Monitor.
