# k2core API

k2core is a Moonraker agent named `k2core`. Everything here goes through Moonraker on
`ws://<printer>:7125/websocket` (or `POST /server/extensions/request` over HTTP). There is no other
socket for clients. The optional Creality device-socket compat server is described at the end.

Status: matches the code in this folder. Payloads marked "may grow" can gain fields; clients must
ignore fields they don't know.

## Calling a method

From any Moonraker client (k2screen, Fluidd plugin, scripts):

```json
{"jsonrpc": "2.0", "id": 7, "method": "server.extensions.request",
 "params": {"agent": "k2core", "method": "k2core_status", "arguments": {}}}
```

Moonraker relays the call to k2core and returns k2core's result as its own result. HTTP form:

```
POST /server/extensions/request
{"agent": "k2core", "method": "k2core_status", "arguments": {}}
```

k2core also tries `connection.register_remote_method` for every method, so a Klipper macro could
call them with `action_call_remote_method`. The stock K2 Moonraker does not have that method
(it answers -32601, seen live 2026-10-16). k2core then logs it once and carries on: every method
here still works through `server.extensions.request`, and events still go out. Only Klipper-side
calls (the optional hook) are unavailable. `k2core_status` shows this as
`moonraker.remote_methods`.

### Errors

A failed call returns a JSON-RPC error. `code` is one of:

| code | meaning |
|---|---|
| 400 | bad or missing arguments |
| 403 | refused: disabled in `core.json`, or a safety rule (for example printer is printing) |
| 404 | not found (file, network, fault id, confirm id) |
| 409 | wrong state (busy, a print is running, prep already running) |
| 500 | internal error, Klipper or a tool returned an error |
| 501 | not supported by k2core (documented gap) |

`message` is a plain English sentence for the screen. For `k2core_print_start` and
`k2core_print_check` a blocked start also returns the problem list in the result (see below), not as
an error.

## Events

k2core sends two agent events. Moonraker delivers them to every client as:

```json
{"jsonrpc": "2.0", "method": "notify_agent_event",
 "params": [{"agent": "k2core", "event": "state", "data": { ... }}]}
```

| Event (`agent:event`) | When | `data` |
|---|---|---|
| `k2core:state` | print state change, prep stage change, confirm request added or removed, power-loss state change, wifi change, fault cleared, light idle-off timer started, stopped or fired. At most 2 per second. | `{"reason": "<why>", "status": <same object as k2core_status>}` |
| `k2core:fault` | each new fault: a Klipper `keyNNN` code, a Klipper shutdown, a runout, a prep failure, a safety action | a fault record, see below |

`reason` values: `print_state`, `prep`, `cfs_op`, `confirm`, `power_loss`, `fault_cleared`, `wifi`,
`klippy`, `startup`, `job_check`, `light`.

### Fault record

```json
{
  "id": "f-1739990000123-3",
  "time": "2026-10-15T21:00:00Z",
  "code": 2839,
  "key": "key839",
  "source": "box",
  "severity": "error",
  "message": "CFS: no filament detected at the unit's feed position.",
  "raw_msg": "filament error, no filament detected at box extrude position",
  "values": [1, "D"],
  "printing": true,
  "action": "klipper_pauses",
  "acknowledged": false
}
```

- `code` = 2000 + NNN for Klipper `keyNNN` codes (same numbering as the stock fault history).
  k2core's own faults use 9001 to 9099 (table in `internal/faults/codes.json`).
- `source`: `box`, `motor`, `prtouch`, `klipper`, `k2core`.
- `severity`: `error` or `warning`.
- `action`: what happens next. `klipper_pauses` (the Klipper module pauses by itself),
  `k2core_paused`, `k2core_cancelled`, `heaters_off`, `none`.
- `values`: as Klipper sent them (mixed types), or `[]`.

## Methods

### `k2core_status`

No arguments. Returns everything the screen needs that Moonraker doesn't have. May grow.

```json
{
  "version": "0.1.0",
  "klippy_state": "ready",
  "hook_installed": false,
  "hook_usable": false,
  "moonraker": {"connected": true, "remote_methods": false},
  "job": {"state": "printing", "filename": "cube.gcode", "owner": "k2core"},
  "prep": {
    "running": false, "filename": "cube.gcode", "mode": "macro",
    "stage": "done", "error": "",
    "steps": [{"name": "cfs_enable", "state": "done"}, {"name": "start", "state": "done"}],
    "started": "2026-10-15T20:00:00Z"
  },
  "cfs": {
    "present": true, "enable": 1, "auto_refill": 1,
    "map": {"T1A": "T1A", "T1B": "T1B"},
    "units": [
      {"id": 1, "connected": true, "temp_c": 26, "humidity": 36,
       "slots": [
         {"slot": "A", "name": "T1A", "material_code": "006001", "material_type": "PETG",
          "color": "#ff1e1e", "vendor": "unknown", "remain": "0", "loaded": true}
       ]}
    ],
    "rack": {"material_code": "001001", "color": "#ffffff", "vendor": "-1"}
  },
  "chamber": {"temp_c": 31.2, "target_c": 0, "fan_target_c": 35},
  "faults": [ <active (unacknowledged) fault records> ],
  "power_loss": {"pending": false, "filename": "", "resume_supported": false},
  "light": {"value": 1.0, "idle_off_min": 10, "idle_off_s": 512},
  "confirms": [{"id": "c-3", "action": "cancel", "from": "devsock 192.168.1.20", "expires": "..."}],
  "wifi": {"iface": "wlan0", "state": "COMPLETED", "ssid": "home", "ip": "192.168.1.50", "signal": -55},
  "system": {"hostname": "K2-3EA5", "uptime_s": 12345, "ips": ["192.168.1.50"]}
}
```

- `job.owner`: `k2core` (started through `k2core_print_start` or the hook) or `moonraker`
  (started by Fluidd, Orca or another Moonraker client without the hook), `""` when idle.
- `prep.stage`: `idle`, `checking`, a step name while it runs, `starting`, `done`, `failed`,
  `aborted`.
- `steps[].state`: `pending`, `running`, `done`, `skipped`, `failed`.
- `light.value` is `output_pin LED` as Moonraker reports it (duty 0..1, `null` until
  reported). `light.idle_off_s` is the seconds left before the idle-off fade, `null` when no
  timer runs (light off, printing or paused, prep running, or `light.idle_off_min` 0). A
  `k2core:state` event with reason `light` goes out when the timer starts, stops or fires.
- `color` is `#rrggbb` (lower case). `material_type` is the name from the box's `same_material`
  list, `""` when unknown.

### `k2core_print_start`

Runs the stock-equivalent print start (checks, CFS enable and slot map, resets, and in `stock` mode
homing, Z reference, heating and cleaning), then starts the file. Returns as soon as the checks pass
and the prep is running. Progress comes as `k2core:state` events.

Arguments:

```json
{"filename": "cube.gcode",
 "slot_map": {"T0": "T1C", "T1": "T1A"},
 "skip": ["light"],
 "discard_power_loss": false}
```

- `filename`: relative to the gcodes folder (as Moonraker lists it). Required.
- `slot_map` (optional): tool to physical CFS slot. Keys are `T0`..`T15` or logical names
  `T1A`..`T4D`. Values are physical slots `T1A`..`T4D`. Tools not listed map to themselves. If not
  given, the map stored with `k2core_cfs_map` is used, then identity.
- `skip` (optional): extra step names to skip for this job, on top of `print.skip` in `core.json`.
- `discard_power_loss`: must be true to start while a power-loss resume is pending.

Result when started:

```json
{"started": true, "filename": "cube.gcode", "mode": "macro",
 "steps": ["cfs_enable", "cfs_map", "conflict_check", "light", "reset", "start"],
 "problems": [{"step": "material_check", "severity": "warning", "message": "..."}]}
```

Result when blocked (no error code, nothing was sent to Klipper):

```json
{"started": false, "filename": "cube.gcode",
 "problems": [{"step": "validate", "severity": "error",
               "message": "File max Z 300.0 mm is above the 270.0 mm limit."}]}
```

Errors: 409 when a print or prep is already running or Klipper is not ready, 404 when the file is
missing, 400 for a bad slot map.

Step names (in order) and what they send. Each can be skipped (`print.skip` or `skip`).

| Step | Mode | Klipper commands |
|---|---|---|
| `validate` | both | none (reads the file: model, nozzle, max Z, temps, START_PRINT present) |
| `material_check` | both | none (file `filament_type` per tool against the mapped slot) |
| `power_loss_clear` | both | endpoint `pause_resume/cancel_continue_print`. Left out when `print_stats.power_loss` is 0 (nothing pending; the endpoint was seen not to answer). When the field is missing, a failure is only a warning |
| `cfs_enable` | both | `BOX_ENABLE_CFS_PRINT ENABLE=1` (or `ENABLE=0` for a rack job) |
| `cfs_map` | both | `BOX_MODIFY_TN T1A=T1C`, one per used tool |
| `conflict_check` | both | endpoint `filament_conflict_check {"printing_method":"cfs"}` |
| `light` | both | `SET_PIN PIN=LED VALUE=1` |
| `reset` | both | `WAIT_TEMP_END`, `M220 S100 SAVE1`, `M221 S100 SAVE1`, `M106 S0` |
| `home_xy` | stock | `G28 X Y` |
| `z_reference` | never built | accepted in skip lists only. master-server's `ZDOWN` sequence can't be replayed (`ZDOWN` is not a Klipper command, QUESTIONS.md D5); `home_z` and `home_z_accurate` give the Z reference |
| `platform_check` | stock | endpoint `platform_board_state_get` (logged, warning only) |
| `heat` | stock | `SET_CHAMBER_FAN`, `M104 S140`, `M140 S<bed>`, `PRINT_TEMP_SET EXTRUDER_TEMP=<t> BED_TEMP=<b>` |
| `home_z` | stock | `G28 Z` |
| `nozzle_clean` | stock | `NOZZLE_CLEAR` |
| `wait_temp` | stock | `PRINT_TEMP_SET EXTRUDER_TEMP=<t> BED_TEMP=<b> WAIT_TEMP=1` |
| `home_z_accurate` | stock | `NEXT_HOMEZ_NACCU`, `G28 Z` |
| `bed_mesh` | stock, off by default | `BED_MESH_CALIBRATE GCODE_FILE='<file>'` (mesh for this job only; `CXSAVE_CONFIG` is never sent, QUESTIONS.md C4) |
| `pressure_advance` | stock, only with a PA entry for the material | `M221 S100`, `SET_PRESSURE_ADVANCE ADVANCE=<pa>`, `SET_PRESSURE_ADVANCE SMOOTH_TIME=<st>` |
| `prepared` | stock | `PRINT_PREPARED` |
| `start` | both | `SDCARD_PRINT_FILE FILENAME='<file>'` (or the hook's renamed command) |

In `macro` mode (default) the file's own `START_PRINT` does homing, Z reference, cleaning and
heating, exactly as for a Moonraker job on stock firmware. See DESIGN.md.

On any failure k2core stops sending, runs `TURN_OFF_HEATERS`, records a 9003 fault and sets
`prep.stage` to `failed`. Klipper endpoint calls time out after `print.endpoint_timeout_s` (10 s).
The prep runs on k2core's own context, not the caller's request: only `k2core_print_cancel`
(error "cancelled by k2core_print_cancel") or k2core stopping ("stopped because k2core is
shutting down (signal terminated)") abort it.

### `k2core_print_check`

Same arguments as `k2core_print_start`. Sends nothing to Klipper. Returns
`{"ok": bool, "filename", "mode", "steps": [...], "problems": [...], "file": {...}}` where `file` is
what k2core read from the gcode: `slicer`, `printer_model`, `nozzle_diameter`, `max_z`,
`extruder_temp`, `bed_temp`, `filament_types`, `filament_colors`, `tools_used`,
`multicolor_method`, `has_start_print`.

### `k2core_print_cancel`

No arguments. Aborts a running prep (before the file starts): stops after the current Klipper
command, then `TURN_OFF_HEATERS`. For a print that is already running use Moonraker's
`printer.print.cancel`. Errors: 409 when no prep is running.

### `k2core_print_request` (hook only)

Called by the optional `SDCARD_PRINT_FILE` hook macro (DESIGN.md) with `{"filename": "..."}`.
Does not work with the stock K2 Moonraker (no `register_remote_method`). Runs
`k2core_print_start` with the stored slot map. Not for clients.

### `k2core_cfs_map`

Stores a slot map for the next job that doesn't pass its own (for Orca or Fluidd starts through
the hook, or k2core_print_start without `slot_map`).

```json
{"map": {"T0": "T1C", "T1": "T1A"}}
```

`{"map": {}}` clears it. Returns `{"map": {"T1A": "T1C", "T1B": "T1A"}}` (normalized). The map is
used once and then cleared.

### `k2core_cfs_set`

Sets a slot's material and colour.

```json
{"box": 1, "slot": "B", "material": "006001", "color": "#1b04ae"}
```

- `box`: 1..4 for CFS units, 0 for the external spool rack.
- `slot`: `A`..`D` (ignored for the rack).
- `material`: the 6-digit material code the box uses (for example `006001`), or for spools
  without one a type name (`PLA`, `PETG-CF`) sent as the data as is (CFS slots only). Optional if
  `color` is given.
- `color`: `#rrggbb` or `rrggbb`. Optional if `material` is given.

Sends `BOX_MODIFY_TN_DATA ADDR=<box> NUM=<slot> PART=material_type DATA=<code>` and
`... PART=color_value DATA=0<rrggbb>`, or `FILAMENT_RACK_MODIFY COLOR_VALUE=0<rrggbb>
MATERIAL_TYPE=<code>` for the rack. Refused (403) while printing or paused. Returns `{"ok": true}`.

### `k2core_cfs_action`

```json
{"box": 1, "slot": "A", "action": "refresh"}
```

| action | Sends | Allowed when |
|---|---|---|
| `refresh` | `BOX_INFO_REFRESH ADDR=<box> NUM=<slot mask>` (mask A=1 B=2 C=4 D=8, all = 15 when `slot` is empty) | idle |
| `retry` | `BOX_TNN_RETRY_PROCESS` | paused |
| `clear_error` | `BOX_ERROR_CLEAR` | idle or paused |
| `enable` / `disable` | `BOX_ENABLE_CFS_PRINT ENABLE=1/0` | idle |
| `auto_refill_on` / `auto_refill_off` | `BOX_ENABLE_AUTO_REFILL ENABLE=1/0` | idle |
| `load` (box 1..4, slot A..D) | in order, each awaited (up to `cfs.step_timeout_s`, 300 s): `BOX_LOAD_MATERIAL_HEATING`, `BOX_LOAD_MATERIAL_CUT_MATERIAL`, `BOX_LOAD_MATERIAL_RETRUDE_MATERIAL`, `BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=<T1A..>`, `BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=<T1A..>`, `BOX_LOAD_MATERIAL_END`. The slot must be connected and loaded | idle (not printing or paused), nothing else running |
| `load` (box 0) | `LOAD_MATERIAL` (external rack) | idle |
| `unload` | `BOX_QUIT_MATERIAL` (box and slot ignored) | idle |
| `cancel` | stops a running load or unload after the current step, then `TURN_OFF_HEATERS` | while one runs |

`refresh`, `retry`, `clear_error`, `enable`, `disable` and the auto refill actions return
`{"ok": true, "sent": ["..."]}`. `load` and `unload` return at once with
`{"started": true, "action", "slot", "steps": [...]}` and run in the background: progress is in
`k2core_status.cfs_op` (`{"running", "action", "slot", "step", "stage": running|done|failed|aborted,
"error", "steps", "started"}`) and in `k2core:state` events with reason `cfs_op`. Any error stops
the run, sends `TURN_OFF_HEATERS` and records fault 9008. Off with `cfs.load_unload_enabled: false`
(403). Print starts are refused while one runs, and the idle heater timeout doesn't count it.

### `k2core_fault_list`

`{"limit": 50}` (optional). Returns `{"active": [...], "history": [...]}`, newest first.

### `k2core_fault_clear`

`{"id": "f-..."}` acknowledges one fault, `{"all": true}` acknowledges all. Add
`"clear_motor": true` to also send `MOTOR_CLEAR_ERR_WARN_CODE NUM=0 DATA=5` (only when idle).
Returns `{"cleared": N}`.

### `k2core_power_loss`

`{"action": "discard"}` clears a pending power-loss resume (endpoint
`pause_resume/cancel_continue_print`). `{"action": "resume", "confirm": true}` resumes with
`SDCARD_PRINT_FILE FILENAME='<file>' ISCONTINUEPRINT=True`; it is refused (501) unless
`safety.power_loss_resume` is true in core.json, which is off until verified on a printer. With it
off, the screen must say: "Power-loss resume is not supported. The print must be restarted."

### `k2core_confirm`

`{"id": "c-3", "accept": true}` runs or drops a pending confirm (device socket pause, resume,
cancel). Returns `{"ok": true}`. 404 when the id is unknown or expired.

### `k2core_light`

Fades the chamber light (`output_pin LED`).

```json
{"on": true, "level": 0.6, "ramp_ms": 800}
```

- `level` 0..1 is perceptual brightness: k2core sends duty = level^2.2. `on: false` means 0;
  `on: true` without `level` means 1. One of `on` or `level` is required.
- `ramp_ms` 0..10000, default `light.ramp_ms` (800). 0 sets it at once.
- The fade starts from the pin's current value, uses a smoothstep ease-in-out curve, and is a series of
  `SET_PIN PIN=LED VALUE=<duty>` about 25 times a second, timed by k2core. No `G4` goes into the
  gcode stream, so it never stalls a print. A new request cancels a running fade.

Returns at once: `{"level": 0.6, "ramp_ms": 800}`.

### `k2core_beep`

`{"seconds": 0.2}` (0.05 to 2.0, default 0.1). Runs the beep script when sound is enabled.

### Wi-Fi

k2core talks to wpa_supplicant's control socket (`/etc/wifi/wpa_supplicant/sockets/wlan0`)
directly; `wpa_cli` is not on the printer. Errors read like `wpa_supplicant SET_NETWORK: FAIL`.

| Method | Arguments | Result |
|---|---|---|
| `k2core_wifi_status` | none | `{"iface", "state", "ssid", "bssid", "ip", "freq", "signal"}` (`state` is wpa_supplicant's `wpa_state`, for example `COMPLETED`) |
| `k2core_wifi_scan` | none | `{"networks": [{"ssid", "bssid", "freq", "signal", "secure": bool}]}`, strongest first, one entry per SSID |
| `k2core_wifi_connect` | `{"ssid": "home", "psk": "secret", "hidden": false}` (`psk` empty for an open network) | `{"ok": true, "network_id": 0}`. The passphrase is stored only as the derived WPA key. |
| `k2core_wifi_forget` | `{"ssid": "home"}` | `{"removed": 1}` |

### System

| Method | Arguments | Result |
|---|---|---|
| `k2core_system_info` | none | `{"hostname", "uptime_s", "load", "mem_total_kb", "mem_avail_kb", "disk": {"path", "total_mb", "free_mb"}, "os", "kernel", "k2core_version", "klipper_version", "moonraker_version", "mcu_versions": <raw /tmp/.mcu_version or null>, "ips": [...]}` |
| `k2core_system_reboot` | `{"confirm": true}` | `{"rebooting": true}`. 409 while printing, paused or in prep. |
| `k2core_system_logs` | none | `{"path": "/mnt/UDISK/openk2/logs/k2core-logs-20261015-210000.tar.gz", "bytes": N}`. Local file only, never uploaded. |
| `k2core_system_update` | `{"path": "/mnt/exUDISK/<image>.img", "confirm": true}` | 403 unless `system.allow_local_update` is true. Then runs the stock local update script on a file under the allowed folders, only when idle. |
| `k2core_config_get` | none | the effective `core.json` |

## Device-socket compat (optional)

On by default (`devsock.enabled`), LAN clients only. It serves Creality Print's LAN protocol
(network-cloud.md section 4 and 5), LAN clients only:

- WebSocket on `devsock.ws_port` (9999) any path, and on `devsock.http_port` (80) any path with an
  upgrade header. Full state frame on connect, then `{"connectionCount": N}`, then changed keys
  once a second.
- State keys follow network-cloud.md appendix A: `state` 0 standby, 1 printing, 2 paused (not
  observed on stock), 5 after a finished or cancelled job. Fans: `fan` / `modelFanPct` from
  `output_pin fan0`, `fanCase` / `caseFanPct` from `output_pin fan1`, `fanAuxiliary` /
  `auxiliaryFanPct` from `output_pin fan2` (percent is the pin duty after the firmware fan curve).
- `get` keys answered: `boxsInfo` (appendix A shape, built from the Klipper `box` and
  `filament_rack` status; box 0 plus connected CFS units only, as stock; unit serials are sent empty, temperature ranges, pressure, percent,
  selected and editStatus are 0), `reqHistory` (from Moonraker history), `reqGcodeFile`,
  `reqPrintObjects`, `diskTotalSize`, `diskUsedSize`, `boxConfig`, `materialBinStatus`. Others
  get no reply, as stock.
  `getToken`, `reqProbedMatrix`, `reqPrinterCfg` are never answered.
- `set` keys accepted: `lightSw` (0/1 as stock, faded with the default ramp; k2core also accepts
  `{"lightSw": {"on": 1, "level": 0.5, "ramp_ms": 800}}`), `fan`, `fanCase`,
  `fanAuxiliary` (0/1: `M106 P0|P1|P2 S255` or `M107 P0|P1|P2`, as stock drives them to 100 %),
  `nozzleTempControl`, `bedTempControl`, `boxTempControl` (plain numbers, refused above the limits
  in core.json), `pause`, `stop`, and `modifyMaterial` (appendix A shape: `boxId`, `boxType`, `id`
  0..3 = A..D, `rfid`, `type`, `color` `#0RRGGBB`). For `modifyMaterial` the material is the box
  code `"0" + rfid` when `rfid` is a Creality id (`06001`), else `type`; k2core sends
  `BOX_MODIFY_TN_DATA ... PART=material_type`, `... PART=color_value`, then
  `BOX_INFO_REFRESH ADDR=<box> NUM=<slot mask>`, and pushes a fresh `boxsInfo` to every client
  about a second later. Rack (`boxType` 1) uses `FILAMENT_RACK_MODIFY`. Vendor, name,
  temperatures and pressure are ignored (no documented gcode). Clearing a bay (empty type and
  colour) is refused. Refused while printing, paused, or during a prep, load or unload. The `*FanPct` keys are ignored, as on stock. `pause` and `stop`
  create a confirm (see `k2core_confirm`) unless `devsock.require_confirm` is false. Every other set
  key is refused and logged: `gcodeCmd`, `setPrinterCfg`, `restartKlipper`, `restartFirmware`,
  `resetSystem`, `linuxUpgrade`, `mcuUpgrade`, `exportLog`, motion, print start, and the rest.
- HTTP: `GET /info`, `POST /upload`, `POST /upload/{filename}`, `GET /downloads/gcode/{filename}`.
  Nothing else. No directory listings, no cert or key files, no CORS header.
