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
| `k2core:state` | print state change, prep stage change, confirm request added or removed, power-loss state change, wifi change, fault cleared, light idle-off timer started, stopped or fired, heat-and-unclog step, progress, prompt or watchdog change, feed watchdog state change (ok, warn, acted) or feedback. At most 2 per second. | `{"reason": "<why>", "status": <same object as k2core_status>}` |
| `k2core:fault` | each new fault: a Klipper `keyNNN` code, a Klipper shutdown, a runout, a prep failure, a safety action | a fault record, see below |

`reason` values: `print_state`, `prep`, `cfs_op`, `confirm`, `power_loss`, `fault_cleared`, `wifi`,
`klippy`, `startup`, `job_check`, `light`, `unclog`, `feed`, `toolhead` (the slot k2core loaded
changed), `empty_head`, `print_cancel`.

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
  "moonraker": {"connected": true, "remote_methods": false, "gcode_responses": 1234},
  "toolhead": {"filament": true, "sensor_enabled": false, "slot": "T1D"},
  "empty_head": {"active": false, "slot": "", "file": "", "stage": "", "error": "", "fault_id": "", "method": ""},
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
  "unclog": { <see "Heat and unclog" below> },
  "feedwatch": { <see "Feed watchdog" below> },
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
- `moonraker.gcode_responses`: `notify_gcode_response` lines k2core has received. Staying at 0
  while Klipper prints means Moonraker does not send them to agents (QUESTIONS.md k2core 1);
  load/unload checks then rely on `server.gcode_store` alone.
- `toolhead.filament` is `filament_switch_sensor filament_sensor.filament_detected` (`null` until
  reported). With the CFS on, `sensor_enabled` reads false while `filament` still follows the
  filament [O 2026-10-18]. `toolhead.slot` is the slot k2core itself loaded and verified, `""`
  when it does not know (k2core restarted, someone else loaded) and as soon as the sensor reads
  empty. The box status has no field naming the loaded slot, so k2core does not guess one.
- `empty_head`: a print k2core did not start that k2core paused because the toolhead was empty
  with the CFS on (see `k2core_print_load_resume`). `stage`: `pausing` (PAUSE sent; Klipper runs
  it when the command in progress, often `START_PRINT`'s heating, returns), `paused`, `loading`,
  `resuming`, `failed` (`error` says why). `method` is `k2core_print_load_resume`. Cleared when
  the print resumes with filament in the head, or ends. Events: `k2core:state` with reason
  `empty_head`.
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
 "steps": ["cfs_enable", "cfs_map", "load_slot", "light", "reset", "start"],
 "load_slot": "T1C",
 "notes": ["power_loss_clear left out: print_stats.power_loss is 0, nothing to clear",
           "load_slot: the first extrusion uses T1C (the file has no T<n>, so T0); it is loaded unless the toolhead already holds it",
           "conflict_check left out: load_slot leaves filament in the toolhead, and filament_conflict_check always reports a conflict then"],
 "problems": [{"step": "material_check", "severity": "warning", "message": "..."}]}
```

`notes` say why a step is left out (also written to k2core's log): nothing to clear, no map
pair needed, in the skip list, a rack job, the conflict check after `load_slot`.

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
| `cfs_map` | both | `BOX_MODIFY_TN T1A=T1C`, one per used tool whose slot differs from the box map. A file with no `T<n>` (Creality Print from our presets: blank tool-change G-code) counts as using T0, so `{"T0": "T1D"}` gives `BOX_MODIFY_TN T1A=T1D`; before 2026-10-18 such a file got no `cfs_map` step at all |
| `load_slot` | both, CFS jobs | makes sure the toolhead holds the slot the first extrusion uses: the file's first `T<n>` (T0 without one) through the slot map, then the box map. Decided when the step runs, from a fresh read of the toolhead sensor: empty: `BOX_ERROR_CLEAR` then the verified load (`k2core_cfs_action` load steps); filament that k2core loaded as this slot: nothing; filament k2core loaded as another slot: `BOX_ERROR_CLEAR`, `BOX_QUIT_MATERIAL` (verified empty), then the load; filament k2core did not load: trusted as the right slot and logged; the external spool's filament: the step fails (unload it by hand first). A load or unload that is not verified fails the prep (heaters off, fault 9003 with the Klipper text) |
| `conflict_check` | both, CFS jobs, only when `load_slot` is skipped | endpoint `filament_conflict_check {"printing_method":"cfs"}`. Left out after `load_slot`: with filament in the toolhead it always answers "filament conflict (extruder, five_way)" [O 2026-10-18] |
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
`first_tool` (first `T<n>` in file order, -1 none), `extrude_before_tool` (an extruding move
comes before any `T<n>`), `multicolor_method`, `has_start_print`. Also `notes` and `load_slot`
as for `k2core_print_start`.

### `k2core_print_cancel`

No arguments.

- While k2core's prep runs (before the file starts): stops after the current Klipper command,
  then `TURN_OFF_HEATERS` and fault 9003. Returns `{"aborting": true, "what": "prep"}`.
- While a print is running or paused: stops a k2core load first (load-and-resume), then
  Moonraker `printer.print.cancel` (`CANCEL_PRINT` on the Klipper socket when Moonraker is
  down). The follow-up is the same as for any cancel: the safety monitor turns the heaters off
  `safety.heaters_off_after_cancel_s` (60 s) after `print_stats` reads `cancelled`, and
  `END_PRINT` in `CANCEL_PRINT` runs. Returns `{"cancelled": true, "what": "print", "state":
  "printing"|"paused", "heaters_off_after_s": 60}`, plus `"pending": true` when Klipper has not
  answered within `moonraker.call_timeout_s` (the cancel waits behind the command Klipper is
  running, for example `START_PRINT` heating; it still runs). With the CFS on, the cancel pulls
  the filament out of the toolhead [O 2026-10-18].

Errors: 409 when neither a prep nor a print is running, 500 when the cancel call fails.

### `k2core_print_load_resume`

For a paused print, normally one k2core paused for an empty toolhead (`empty_head`, fault
9010). Arguments (both optional):

```json
{"slot": "T1D", "clear_error": true}
```

- `slot`: the physical slot to load. Default: `empty_head.slot`, else the file's first `T<n>`
  (T0 without one) through the box map.
- `clear_error` (default true): `BOX_ERROR_CLEAR` before the load.

With filament already in the toolhead it loads nothing and resumes:
`{"started": false, "loaded": false, "resumed": true, "reason": "..."}`. Otherwise it runs the
verified load in the background (as `k2core_cfs_action` load, `cfs_op.purpose` `resume`),
then, when the paused print had a nozzle target, `M109 S<target>` (the load macros leave the
nozzle at their own temperature), then Moonraker `printer.print.resume`, acknowledges fault
9010 and clears `empty_head`. Returns `{"started": true, "action": "load", "slot", "steps",
"resume_after": true}`. A failed or unverified load does not resume: `cfs_op` fails with
`offer` `["clear_error", "retry"]` and `retry` `{"method": "k2core_print_load_resume",
"arguments": {"slot": "T1D", "clear_error": true}}`, the nozzle is set to 0 (`M104 S0`; the bed
stays on so the part stays stuck; the paused-heater timeout still applies) and fault 9008 is
recorded. The stock box load macros are not documented as refused while paused (the box's own
retry, `BOX_TNN_RETRY_PROCESS`, runs while paused) but this was not yet run on the printer.

Errors: 409 when the print is not paused, k2core is busy, no CFS, the slot is empty, or the
toolhead sensor reports nothing; 403 with `cfs.load_unload_enabled` false.

### Prints k2core did not start (empty toolhead check)

When `print_stats` goes to `printing` (not from `paused`) and the job is not k2core's (owner
`moonraker`: Fluidd, Orca, a Moonraker restart, the owner's own `SDCARD_PRINT_FILE`), and
`print.empty_head_pause` is on (default), k2core checks within the next second:

1. the CFS is present and `box.enable` is 1, else nothing;
2. a fresh read of the toolhead sensor: filament detected (or unknown) means nothing is done;
3. the start of the file (`ReadStart`: up to the first `T<n>`): a file that selects a tool
   before it extrudes is left alone, the box loads that slot at the tool change;
4. otherwise fault 9010 "No filament in the toolhead: load <slot> and resume" (slot = first
   tool, T0 without one, through the box map), `empty_head` set, and Moonraker
   `printer.print.pause`. Klipper runs the PAUSE when the command in progress returns (often the
   file's `START_PRINT`, which heats and homes), before the next file line, so before any
   extrusion from the file.

A print resumed by someone else while `empty_head` is active and the head still reads empty is
paused again the same way. k2core never acts while the toolhead holds filament.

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
  without one a type name (`PLA`, `PETG-CF`). A CFS slot takes the name as the data as is; the
  rack takes codes only, so a name becomes the code of Creality's "Generic <type>" database
  entry (`TPU` and `TPU 95A` -> `000005`, `PLA+` -> `000001`, `PETG-CF` -> `000014`; see
  `internal/cfs` GenericCode), which is what sets its loading temperature. Optional if `color`
  is given.
- `color`: `#rrggbb` or `rrggbb`. Optional if `material` is given.

Sends `BOX_MODIFY_TN_DATA ADDR=<box> NUM=<slot> PART=material_type DATA=<code>` and
`... PART=color_value DATA=0<rrggbb>`, or `FILAMENT_RACK_MODIFY COLOR_VALUE=0<rrggbb>
MATERIAL_TYPE=<code>` for the rack. Refused (403) while printing or paused. Refused (409) when
CFS unit `box` (1..4) is not connected (`box.T<n>.state != "connect"`), or when the material is
flexible filament (TPU, TPE, flex: `internal/materials`), by type name or by a code the CFS
currently reports with such a type; the rack (box 0) takes anything. Returns `{"ok": true}`.

### `k2core_material_rules`

No arguments. Returns `{"families": [...], "cfs_humidity_warn": 40}`: what k2core knows about
each filament family (`name`, `keys`, `cfs` and `cfs_reason`, `flexible`, `nozzle_low_c`,
`nozzle_high_c`, `hygroscopic`, `abrasive`, `enclosure`, `note`). The same table drives every
material check: flexible filament is refused in CFS bays (`k2core_cfs_set`, and a standing fault
9009 when a bay reports it), a flexible job prints from the external spool holder with the CFS
switched off for it (`k2core_print_check` warning, `BOX_ENABLE_CFS_PRINT ENABLE=0`), a
multi-tool job with a flexible tool or a forced-CFS config (`print.cfs: "on"`) is blocked, a
nozzle temperature far outside the family's usual range is a warning, and a hygroscopic filament
in a CFS unit above the humidity line is a warning.

### `k2core_cfs_action`

```json
{"box": 1, "slot": "A", "action": "refresh"}
```

| action | Sends | Allowed when |
|---|---|---|
| `refresh` | `BOX_INFO_REFRESH ADDR=<box> NUM=<slot mask>` (mask A=1 B=2 C=4 D=8, all = 15 when `slot` is empty). Refused (409) when CFS unit `box` (1..4) is not connected (stock `box` retries a missing RS-485 address 5 × 20 min = 100 min and blocks Klipper's gcode queue) | idle, unit connected |
| `retry` | `BOX_TNN_RETRY_PROCESS` | paused |
| `clear_error` | `BOX_ERROR_CLEAR` | not printing (idle or paused) |
| `enable` / `disable` | `BOX_ENABLE_CFS_PRINT ENABLE=1/0` | idle |
| `auto_refill_on` / `auto_refill_off` | `BOX_ENABLE_AUTO_REFILL ENABLE=1/0` | idle |
| `load` (box 1..4, slot A..D) | with `clear_error: true` first `BOX_ERROR_CLEAR`; then in order, each awaited (up to `cfs.step_timeout_s`, 300 s): `BOX_LOAD_MATERIAL_HEATING`, `BOX_LOAD_MATERIAL_CUT_MATERIAL`, `BOX_LOAD_MATERIAL_RETRUDE_MATERIAL`, `BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=<T1A..>`, `BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=<T1A..>`, `BOX_LOAD_MATERIAL_END`. The slot must be connected and loaded | idle (not printing or paused), nothing else running |
| `load` (box 0) | `LOAD_MATERIAL` (external rack: heat for the rack's material, purge). Refused (409) while the toolhead's filament switch reads empty, because the macro then does nothing and returns at once | idle |
| `unload` (box 1..4, or omitted) | `BOX_QUIT_MATERIAL`: cut and retract the CFS filament back to its bay | idle |
| `unload` (box 0) | `QUIT_MATERIAL`: heat, cut and back the external holder's filament out of the extruder; the rest is pulled out by hand | idle |
| `cancel` | stops a running load or unload after the current step, then `TURN_OFF_HEATERS` | while one runs |

`refresh`, `retry`, `clear_error`, `enable`, `disable` and the auto refill actions return
`{"ok": true, "sent": ["..."]}`. `load` and `unload` return at once with
`{"started": true, "action", "slot", "steps": [...]}` and run in the background: progress is in
`k2core_status.cfs_op` and in `k2core:state` events with reason `cfs_op`:

```json
{"running": false, "action": "load", "slot": "T1D", "step": "BOX_LOAD_MATERIAL_HEATING",
 "stage": "failed", "error": "BOX_LOAD_MATERIAL_HEATING: Klipper reported: // skip BOX_SET_TEMP due to error: macro_retrude_err",
 "steps": ["..."], "started": "...", "verified": false, "purpose": "",
 "klipper_lines": ["// skip BOX_SET_TEMP due to error: macro_retrude_err"],
 "offer": ["clear_error", "retry"],
 "retry": {"method": "k2core_cfs_action", "arguments": {"action": "load", "box": 1, "slot": "D", "clear_error": true}}}
```

Load and unload with `load` / `unload` also take `"clear_error": true`. A load or unload is
**done** (`stage` done, `verified` true) only when:

- no step returned an error, and
- no Klipper line starting `!!` and no `skip <CMD> due to error: <err>` line arrived while it
  ran. They are caught from `notify_gcode_response` and, after every step, from Moonraker's
  `server.gcode_store` (lines since the operation started), so the check works even if
  Moonraker sends no gcode responses to agents. The first such line stops the run at that
  step, and
- after the last step the toolhead sensor (fresh `printer.objects.query`) reads filament for a
  load, none for a CFS unload, within 10 s. A rack unload (`QUIT_MATERIAL`) is not required to
  read empty: the rest of the filament is pulled out by hand; the reading is logged.

Otherwise `stage` is `failed` with the reason (the Klipper text, or "the toolhead sensor still
reads empty ..."), `offer` is `["clear_error", "retry"]` and `retry` names the call that
retries with `clear_error` true. `step` is `verify` while the sensor is read. `purpose` is `""`
for these calls, `prep` for the `load_slot` step, `resume` for `k2core_print_load_resume`. A
failure sends `TURN_OFF_HEATERS` (`M104 S0` only for `resume`) and records fault 9008. Off with
`cfs.load_unload_enabled: false` (403). Print starts are refused while one runs, and the idle heater timeout doesn't count it.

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

`{"tune": "E6:90 G6:90 R:60 C7:200"}` plays notes instead: the buzzer (GPIO 164 / pwm6) is
driven at each note's frequency for its length, so a square-wave jingle comes out of it.
Note names C D E F G A B with `#`/`b` and octave 0..8, `R` for a rest, lengths 10..4000 ms, at
most 10 s in all. A preset name works too: `done`, `zarathustra` (Also sprach Zarathustra),
`axelf`, `boingo` (Dead Man's Party, approximate), `ode` (Ode to Joy), `tetris` (Korobeiniki),
`granvals` (the Nokia bars), `williamtell`, `charge`, `encounters`, `wahwah`, plus the library
in `internal/sysinfo/tunes_library.go` (86 in all: 80s hooks, film and TV, Star Trek, cartoons,
game jingles, classical, marches, and short alerts such as `redalert`, `jaws`, `mario1up`,
`westminster`); `k2core_tunes` lists them with titles, kinds and notes. `{"tune": "complete"}` plays whatever `sound.complete_tune` names
(default `done`), which also plays by itself when a print completes (`sound.on_complete`); set
`complete_tune` to `""` for the old plain beep.

Pitch and speed: tunes are moved by whole octaves into the buzzer's clear band (about 1.8 to
4.8 kHz) unless `sound.tune_shift` is a number of semitones; `sound.tune_tempo` scales the
speed (1 as written); `sound.tune_volume` is the PWM duty in percent (1..50, 50 loudest).
`{"tune": "axelf", "shift": "0", "tempo": 1.3, "volume": 20}` tries values for one play.
`{"tune": "start"}`, `{"tune": "fault"}`, `{"tune": "load"}` and `{"tune": "unclog"}` play those configured tunes.

How it sounds: the buzzer pin PF4 is also the SoC's pwm6 output, so each note is a hardware
square wave with an exact period (k2core unexports beep.sh's GPIO 164 for the few seconds a
tune plays and puts it back exported, output, low). Without a PWM chip the pin is toggled
from a real-time thread instead. `tools/k2tone` is the standalone command-line player.

### `k2core_tunes`

No arguments. `{"tunes": {name: {"title", "kind", "notes"}}, "names": [...], "complete_names":
[...], "alert_names": [...], "complete": "<sound.complete_tune>", "start": "<sound.start_tune>",
"fault": "<sound.fault_tune>", "load": "<sound.load_tune>", "unclog": "<sound.unclog_tune>"}`. Kinds: `complete` (a few seconds, the hook of a song),
`alert` (under about two seconds), `fun`. The name `random` picks a different `complete` tune
each time, `random:alert` one of the short ones.

Sounds and when they play: `sound.complete_tune` when a print completes (`on_complete`),
`sound.start_tune` when one starts (`on_start`), `sound.fault_tune` on a fault (`on_fault`,
the old beep when empty), `sound.load_tune` when a filament load (`k2core_cfs_action` load,
a CFS bay or the spool holder) finishes well (`on_load`), `sound.unclog_tune` when a
heat-and-unclog routine starts (`k2core_unclog_routine`: pull out, purge, cold pull, cut,
cool down; never for plain heat or jogs), played in the background so it never holds up the
routine's heater or motion steps (default `taps`, `""` for none, needs `enabled`). Defaults: `done`, `charge`,
`wahwah`, `caissons` (The Army Goes Rolling Along); the owner's printer is set to `random`,
`charge`, `wahwah`, `caissons` with `tune_shift` 12 and `tune_tempo` 1.05.

### `k2core_sound`

`{"complete_tune": "boingo"}`, `start_tune`, `fault_tune`, `load_tune`, `unclog_tune` (a preset name, notes,
`random`, or `""` for the plain beep), `tune_shift` (`auto` or semitones), `tune_tempo`
(0.25..4), `tune_volume` (1..50), and/or `on_start`, `on_complete`, `on_fault`, `on_load`,
`enabled` (bool). Saved into `core.json`'s
`sound` section (the other keys the owner set stay as written) and applied at once. Returns
`{"ok": true, "sound": {...}}`. The touchscreen's Settings use it for the "Finish tune" row.

### Heat and unclog (`k2core_unclog_*`)

The nozzle heat, extruder jogs, toolhead positions and unclog routines behind the screen's
"Heat & unclog" page (STATUS.md change request 2026-10-17). k2ctl and the device socket can use
the same methods. One operation (a jog, a move, homing or a routine) runs at a time; a second
gets 409. Rules, enforced here and not only on the screen:

- Nothing while `printing` (409 "not while printing"). Stop, cancel and answers always work.
- While `paused` only `heat`, `jog` and `move` to `purge` (409 for the rest).
- Jogs are refused below `unclog.min_extrude_c` (170, Klipper's `min_extrude_temp`) or when
  Klipper's `extruder.can_extrude` is false: 409 "nozzle is 25 C: heat to 170 C first
  (min_extrude_temp)".
- `move` and the `purge` and `cut` routines need X, Y and Z homed (`toolhead.homed_axes`);
  `k2core_unclog_home` only when idle.
- Not while a print prep or CFS load/unload runs, and those (and `k2core_print_start`) refuse
  while an unclog operation runs.
- Heater watchdog: a nozzle target set through these methods is turned off (`M104 S0`, one
  log line, the running operation stopped) after `unclog.idle_off_min` (15) minutes with no
  unclog command or prompt answer. The clock only runs while nothing moves (no operation, or
  one waiting at a prompt). `safety.idle_heater_timeout_min` keeps running as well.
- A routine never leaves the part fan on: it is turned off when the routine ends, fails or is
  cancelled.
- Every `k2core_unclog_*` call is logged on one line with its arguments and its result or
  error: `unclog call k2core_unclog_heat {"material":"TPU"} -> {"clamped":false,"ok":true,"target_c":230}`,
  `unclog call k2core_unclog_jog {...} -> error: 409: nozzle is 30 C: heat to 170 C first ...`.
- A request for a method k2core does not have (an older k2core, a typo) is answered with
  `-32601 Method not found: <name>` instead of never; Moonraker waits for an agent's answer
  without a limit, so an unanswered request used to leave the caller waiting for ever.

| Method | Arguments | Result |
|---|---|---|
| `k2core_unclog_heat` | `{"temp_c": 230}` or `{"material": "TPU"}` (the preset's `hot_c`); 0 = off | `{"ok": true, "target_c": 230, "clamped": false}`. Above `print.max_extruder_c` the target is clamped to it. `M104 S<t>`, no wait. |
| `k2core_unclog_jog` | `{"action": "extrude" or "retract", "mm": 1..150, "speed": 0.5..8}` (mm/s, default 3) | `{"started": true, "mm": -25, "speed": 3, "segments": 2}`. Runs as `G1 E<seg> F<speed*60>` + `M400` segments of at most `unclog.segment_s` (5 s) each, inside `SAVE_GCODE_STATE NAME=k2core_unclog` / `M83` ... `RESTORE_GCODE_STATE`, so a paused print's extrusion mode and E position come back. |
| `k2core_unclog_stop` | none | `{"stopping": true or false}`. Ends the jog or routine after the segment that runs now; leaves the heater as it is. |
| `k2core_unclog_move` | `{"to": "purge"}` (`BOX_GO_TO_EXTRUDE_POS`) or `{"to": "access"}` | `{"started": true}`. Access: Z to at least `unclog.access_z` (100 mm; a higher current Z is kept, `axis_maximum` caps it), then the head to `access_x`/`access_y` (130, 10: front middle), `G90` inside a saved gcode state. |
| `k2core_unclog_home` | none | `{"started": true}`, runs `G28`. Idle only. |
| `k2core_unclog_routine` | `{"name": "pull_out" or "purge" or "cold_pull" or "cut" or "cool_down", "material": "PLA", "mm": 50, "speed": 2}` (`mm` purge only, `speed` pull-out retract only) | `{"started": true, "name", "material", "steps": [...]}`. Plays `sound.unclog_tune` in the background. |
| `k2core_unclog_answer` | `{"prompt_id": "p-3", "answer": "done"}` (`prompt_id` optional: the shown prompt) | `{"ok": true}`; 409 when no such prompt or the answer is not one of its buttons. `cancel` cancels the routine. |
| `k2core_unclog_cancel` | none | `{"cancelling": true}`, 409 when nothing runs. Works at any step, including a temperature wait or a prompt. |
| `k2core_unclog_unlock` | `{"confirm": true}` (required: 400 without it) | `{"ok": true, "homed": false, "nozzle_c": 212, "warning": "the nozzle is 212 C: do not touch the hotend until it is under 50 C"}` (`warning` only at or above `unclog.unlock_warn_c`, 50). Sends `M84`: the motors let go so the head can be moved by hand, and k2core marks `toolhead.homed_axes` empty at once (Klipper forgets the position with the motors). 409 while a print is `printing` or `paused`, while another unclog operation, a print prep or a CFS load/unload runs. The screen confirms before calling. |
| `k2core_unclog_material` | `{"name": "PLA", "hot_c": 215, "pull_c": 90, "slow_mm_s": 2}` or `{"name": "X", "delete": true}` | `{"ok": true, "materials": [...]}`, saved as `unclog.materials` in `core.json`. `hot_c` from `min_extrude_c` to `print.max_extruder_c`, `pull_c` 0 (no cold pull) or 40 to below `hot_c`, `slow_mm_s` 0.5..8. |

Routines (each step is logged; `op.step` names it):

| Routine | Steps | What happens |
|---|---|---|
| `pull_out` | `heat`, `push`, `pull`, `check` | Heat to the material's `hot_c` and wait (within 3 C). Push `unclog.pull_push_mm` (5). Retract in segments at `speed` (default `unclog.pull_speed_mm_s`, 2 mm/s) with the guiding prompt "Pull the filament gently from the top while it backs out." (`waiting` false, buttons `done`, `cancel`). It ends `unclog.pull_after_clear_mm` (30) after the point where `filament_switch_sensor filament_sensor` first read empty, or at `unclog.pull_max_mm` (150), whichever is first, or on `done`. Then "Is the filament out of the toolhead?" (`done`, `again`, `cancel`); `again` repeats the pull. The heater stays on. **Slipping:** when the sensor still reads filament after `unclog.slip_mm` (60) of retract in one pass, the gears turn without moving the filament (wound or chewed on the gears, or stuck in the hotend): the pass stops, the routine fails with `op.error` "extruder slipping: the toolhead sensor still sees filament after 60 mm of retract; ...", `op.slipping` true and `op.offer` `["unlock_head", "hand_guide"]`. The heater stays on (the hand guide starts hot). With the sensor not reported, or `slip_mm` 0, there is no check. |
| `purge` | `chute`, `heat`, `purge`, `wipe` | `BOX_GO_TO_EXTRUDE_POS`, heat to `hot_c`, extrude `mm` (default `unclog.purge_mm`, 50) at the material's `slow_mm_s`, `BOX_NOZZLE_CLEAN`. Needs homing. |
| `cold_pull` | `heat`, `push`, `cool`, `pull`, `check` | Heat to `hot_c`, push `unclog.cold_push_mm` (10) at `slow_mm_s`, set `pull_c`, part fan on (`SET_PIN PIN=fan0 VALUE=255`) until the nozzle is at or under `pull_c`, fan off, then "Pull firmly now." while it retracts `unclog.cold_pull_mm` (50) with `FORCE_MOVE STEPPER=extruder` (Klipper refuses `G1 E` below `min_extrude_temp`). If Klipper refuses `FORCE_MOVE` (no `[force_move]` section), or `unclog.cold_pull_move` is `motor_off`, it runs `SET_STEPPER_ENABLE STEPPER=extruder ENABLE=0` and asks the user to pull by hand (`done`, `cancel`). Then "Did the filament come out with a clean tip?" (`done`, `again`, `cancel`); `done` turns the nozzle off, `again` repeats from the heat. 400 for a material with `pull_c` 0 (TPU: "use pull out"). |
| `cut` | `confirm`, `cut` | "Move the head to the cutter and cut the filament?" (`cut`, `cancel`), then `BOX_MOVE_TO_CUT`. Needs homing. |
| `cool_down` | `fan`, `cool`, `fan_off` | `M104 S0`, part fan 100 % until the nozzle is under `unclog.cool_down_c` (60), fan off. |

Heating waits give up after `unclog.heat_timeout_s` (600), cooling waits after
`unclog.cool_timeout_s` (1200); the routine then fails with the reason.

`k2core_status.unclog` (also in every `k2core:state` event; reason `unclog` on each step,
progress, prompt or watchdog change):

```json
{
  "op": {
    "state": "running", "kind": "routine", "name": "pull_out", "material": "TPU",
    "step": "pull", "steps": ["heat", "push", "pull", "check"], "progress": 0.55,
    "detail": "45 mm, sensor clear at 30 mm", "error": "", "moved_mm": -40, "fan_on": false,
    "prompt": {"id": "p-4", "text": "Pull the filament gently from the top while it backs out.",
               "buttons": ["done", "cancel"], "waiting": false},
    "started": "2026-10-17T20:00:00Z",
    "slipping": false, "offer": []
  },
  "nozzle": {"temp_c": 229.8, "target_c": 230, "min_extrude_c": 170, "max_c": 350, "can_extrude": true},
  "filament": true,
  "homed": true,
  "allowed": "all",
  "idle_off_min": 15, "idle_off_s": 840,
  "materials": [{"name": "PLA", "hot_c": 210, "pull_c": 90, "slow_mm_s": 2}],
  "part_fan": 0, "segment_s": 5, "pull_speed": 2, "cool_down_c": 60, "slip_mm": 60, "unlock_warn_c": 50,
  "routines": ["pull_out", "purge", "cold_pull", "cut", "cool_down"]
}
```

- `op.state`: `idle` (never ran), `running`, `done`, `failed`, `cancelled`; `op.kind`: `jog`,
  `move`, `home`, `routine`. `op.prompt` is `null` when none; `waiting` true means the routine
  is stopped until an answer comes.
- `op.slipping`: pull out stopped because the sensor never cleared. `op.offer`: what the
  screen should offer after the operation, `unlock_head` (`k2core_unclog_unlock`) and
  `hand_guide` (the screen's hand-clearing guide); empty otherwise, cleared by the next
  operation.
- `filament`: the toolhead sensor (`null` until reported). `allowed`: `all`, `heat_jog`
  (paused), `none` (printing). `idle_off_s`: seconds left on the heater watchdog, `null` when
  not armed.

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

### Feed watchdog (`k2core_feed_*`)

STATUS.md change request "feed watchdog, 2026-10-17": while printing, every `feedwatch.eval_s`
(5 s) k2core compares the commanded extrusion over the last `feedwatch.window_s` (30 s) with
each measurement it has, weights each detector, fuses the evidence and warns or acts. Design
and rules in DESIGN.md "Feed watchdog". Any client can call these through Moonraker's
`POST /server/extensions/request` (`{"agent": "k2core", "method": "k2core_feed_evidence",
"arguments": {...}}`), so an ESP32 sensor or k2eye needs no other service.

| Method | Arguments | Result |
|---|---|---|
| `k2core_feed_evidence` | `{"source": "esp32:<id>" or "k2eye" or any name (1..64 chars), "kind": "counter" or "verdict", "mm": <cumulative measured mm, counter>, "runout": <bool, optional>, "verdict": "feeding" or "not_feeding" or "unknown", "confidence": 0..1, "ts": <unix s, optional>}` | `{"ok": true}`. 400 on bad arguments. `kind` may be left out when `mm` or `verdict` says which. A counter needs `mm` or `runout`; `runout: true` is definite stop evidence until a post says `false`. A verdict without `confidence` counts 0.5. Windows use k2core's receive time, `ts` is only recorded. Unknown sources are accepted and listed in status (at most 32). One source keeps one kind. |
| `k2core_feed_feedback` | `{"verdict": "false_alarm" or "real", "id": <alarm id, optional: the last alarm>}` | `{"alarm": <alarm>, "status": <feedwatch status>}`. Updates the hit or false-alarm count of every detector that raised that alarm (state_dir `feedwatch.json`); marking the same alarm again with the other verdict moves the count. 400 when there is no alarm. It does not resume a paused print. |
| `k2core_feed_status` | none | the `feedwatch` object below |

`k2core_status.feedwatch`:

```json
{
  "enabled": true, "state": "ok", "phase": "watching", "score": -0.71, "raw": -0.93,
  "warn": 0.5, "act": 0.8, "window_s": 30,
  "detectors": [
    {"id": "D1", "name": "cfs_wheel", "enabled": true, "available": true, "calibrated": true,
     "e": -1, "c": 1, "weight": 0.9, "learned_weight": 0.9, "hits": 0, "false_alarms": 0,
     "note": "unit T1 ratio 0.98"},
    {"id": "D2", "name": "external", ...}, {"id": "D3", "name": "heater", ...},
    {"id": "D4", "name": "strain_gauge", ...}, {"id": "D5", "name": "camera", ...},
    {"id": "D6", "name": "toolhead", ...}
  ],
  "sources": [{"source": "esp32:a1", "kind": "counter", "age_s": 0.4, "posts": 812, "mm": 1630.2,
               "calibrated": true, "scale": 0.93, "e": -1, "c": 1, "note": "ratio 1.01"}],
  "heater_fit": {"fitted": true, "baseline": 0.21, "per_mm3_s": 0.03, "noise": 0.03,
                 "window_noise": 0.004, "lag_s": 12, "correlation": 0.4, "samples": 870,
                 "window_s": 300, "fans": {"fan0": 0.4}},
  "cfs_wheel": {"active_unit": 1, "units": {"T1": {"calibrated": true, "scale": -2.5}}},
  "history": [{"t": "2026-10-17T12:00:05Z", "raw": -1, "score": -0.5, "commanded_mm": 60},
              {"t": "...", "raw": 0, "score": 0, "commanded_mm": 1.2, "skipped": "low_commanded"}],
  "last_alarm": {"id": 3, "kind": "act", "at": "...", "acted_at": "...", "score": 0.97,
                 "contributors": ["cfs_wheel"], "detail": "score 0.97 over 30 s, 60.0 mm commanded; D1 ...",
                 "mark": ""},
  "fan_feedback": {"fan1_speed": 16000}
}
```

- `state`: `ok`, `warn` (fault 9020 recorded, fault tune), `acted` (fault 9021, the action done).
  Back to `ok` on resume, when the print ends, or (from `warn`) when the score stays under
  `warn` for twice `warn_windows`.
- `phase`: `disabled`, `not_printing`, `watching`, or the reason the last window was skipped:
  `prep`, `no_extrusion_yet`, `start_grace`, `filling`, `low_commanded`.
- `e` is evidence -1 (feeding fine) .. +1 (feed stopped), `c` confidence 0..1, from the last
  evaluated window. `learned_weight` = `weight` x 2(hits+1)/(hits+false_alarms+2), within
  0.25x..1.5x.
- `history` holds the last 10 minutes of windows, skipped ones included.

## Device-socket compat (optional)

On by default (`devsock.enabled`), LAN clients only. It serves Creality Print's LAN protocol
(network-cloud.md section 4 and 5), LAN clients only:

- WebSocket on `devsock.ws_port` (9999) any path, and on `devsock.http_port` (80) any path with an
  upgrade header. Full state frame on connect, then `{"connectionCount": N}`, then changed keys
  once a second.
- State keys follow network-cloud.md appendix A, with `state` numbered the way Creality Print
  7.3 reads them: 0 standby, 1 printing, 2 complete, 3 error, 4 cancelled, 5 paused.
  `deviceState` is 1 while printing, paused or in k2core's print `prep`, else 0; the app only
  offers "send and print" when it is 0 (an earlier build sent 5 after a finished job, which the
  app shows as "Printing Paused" and refuses to send to). While k2core's print `prep` runs
  (`cfs_enable`, `cfs_map`, `load_slot`, `light`, `reset`, etc., before `SDCARD_PRINT_FILE` flips
  Klipper's `print_stats`), the socket reports `state: 1` (printing), `deviceState: 1`,
  `printFileName` set to the preparing file, `printProgress: 0`, `curPosition: 0`, `layer: 0`
  (`TotalLayer` from the new file's metadata), `printJobTime` as elapsed prep seconds, and
  `selfTestStep` mapped from the prep stage (`7` "Feed" during `load_slot`, `2` "Homing" during
  `home_xy`/`home_z`/`home_z_accurate`, `3` "Nozzle heating" during `heat`/`wait_temp`, `5`
  "Nozzle cleaning" during `nozzle_clean`, `4` "Bed leveling" during `bed_mesh`, `100` "Ready"
  when `done`, `1` while checking/enabling CFS), so Creality Print shows the new job preparing
  and feeding instead of a stale `state: 4` ("Print Abort") for the previous job.
  `layer` and `TotalLayer` read `print_stats.info.current_layer` / `total_layer` first and fall
  back to Creality Klipper's `virtual_sdcard.layer` and `virtual_sdcard.layer_count`
  (`cur_print_data.metadata.layer_count`), or `0` when unset (never a placeholder `10000`).
  Fans: `fan` / `modelFanPct` from `output_pin fan0`, `fanCase` / `caseFanPct` from
  `output_pin fan1`, `fanAuxiliary` / `auxiliaryFanPct` from `output_pin fan2` (percent is the
  pin duty after the firmware fan curve).
- Every state frame carries `modelVersion` in the stock shape
  (`printer hw ver:<hw>;printer sw ver:<sys>;DWIN hw ver:<board>;DWIN sw ver:<version>;`,
  from `system_version.json` and `fw_printenv board` / `version`; empty fields when unreadable).
  Creality Print's send dialog reads the text after the last `:` just before it sends the
  print command and throws on a missing key, which left it on "Prepare to jump to details".
- After an upload on port 80 the new `retGcodeFileInfo2` is pushed to every client as soon
  as Moonraker lists the file (up to 8 s), as stock does. Creality Print's native side asks
  its device page to confirm the newest listed file is the one it uploaded, with the same
  size, before it sends the print command; without the push that check only passed after
  the page's next reconnect, and the send dialog sat on "will jump to the device page".
- `get` keys answered: `boxsInfo` (appendix A shape, built from the Klipper `box` and
  `filament_rack` status; box 0 plus connected CFS units only, as stock; unit serials are sent empty, temperature ranges, pressure, percent,
  selected and editStatus are 0), `reqHistory` (from Moonraker history), `reqGcodeFile` and
  `reqGcodeList` (both answer with `retGcodeFileInfo2`), `reqPrintObjects`, `diskTotalSize`,
  `diskUsedSize`, `boxConfig`, `materialBinStatus`. Others get no reply, as stock.
  `getToken`, `reqProbedMatrix`, `reqPrinterCfg` are never answered.
- `set` keys accepted: `lightSw` (0/1 as stock, faded with the default ramp; k2core also accepts
  `{"lightSw": {"on": 1, "level": 0.5, "ramp_ms": 800}}`), `fan`, `fanCase`,
  `fanAuxiliary` (0/1: `M106 P0|P1|P2 S255` or `M107 P0|P1|P2`, as stock drives them to 100 %),
  `nozzleTempControl`, `bedTempControl` (a plain number or Creality Print 7.3's
  `{"num": 0, "val": 70}` object), `boxTempControl` (plain numbers, refused above the limits
  in core.json), `setFeedratePct` (`M220 S<pct>`, clamped 1..500), `pause`, `stop` (also aborts a
  running `prep` via `k2core_print_cancel`), `feedInOrOut` (`0` = unload, `1` = load, routed to
  k2core's verified load/unload), `refreshBox` (`{"boxId": 1, "id": 0}`, routed to k2core's
  connected-unit-checked `refresh`), and `modifyMaterial` (appendix A shape: `boxId`, `boxType`, `id`
  0..3 = A..D, `rfid`, `type`, `color` `#0RRGGBB`). For `modifyMaterial` the material is the box
  code `"0" + rfid` when `rfid` is a Creality id (`06001`), else `type`; k2core sends
  `BOX_MODIFY_TN_DATA ... PART=material_type`, `... PART=color_value`, then
  `BOX_INFO_REFRESH ADDR=<box> NUM=<slot mask>`, and pushes a fresh `boxsInfo` to every client
  about a second later. Rack (`boxType` 1) uses `FILAMENT_RACK_MODIFY`. Vendor, name,
  temperatures and pressure are ignored (no documented gcode). Clearing a bay (empty type and
  colour) is refused. Refused while printing, paused, or during a prep, load or unload. The `*FanPct` keys are ignored, as on stock. `pause` and `stop`
  create a confirm (see `k2core_confirm`) unless `devsock.require_confirm` is false.
- Print start, Creality Print's "send and print" (`devsock.allow_print_start`, on by default):
  `colorMatch` `{"path": "<gcodes path>", "list": [{"id": "T1A", "boxId": 1, "materialId": 2}]}`
  is kept for that file for 10 minutes as a slot map (`id` is the file's tool counted like a
  bay, T1A tool 0, T1B tool 1, T2A tool 4; `boxId`/`materialId` the bay, so this one is
  `{"T0": "T1C"}`). `multiColorPrint` `{"gcode": "<gcodes path>"}` and `opGcodeFile`
  `"printprt:<gcodes path>"` then run `k2core_print_start` for that file with the kept map, or
  the stored one, or identity. Every check applies; a refused or blocked start is logged, gets
  fault 9003 (so the screen says why), and nothing moves. Only files inside the gcodes folder
  are accepted; other `opGcodeFile` verbs are refused. `enableSelfTest` is read and ignored.
- `printProgress` is the slicer's M73 progress (`display_status.progress`) when the file sends
  it, else the share of the file read. `printLeftTime` is the slicer's estimate (Creality's
  Klipper carries it in `virtual_sdcard.cur_print_data.metadata.estimated_time`) scaled by that
  progress and blended towards the print's measured pace as it goes:
  `(1-p)*((1-p)*estimate + elapsed)`. Bytes read and elapsed time alone (the old formula, and
  Moonraker's "file" estimate) start at many hours and fall by minutes a second through the
  first solid layers, because the K2 start gcode heats and dwells before the first move.
- Keepalive: a client that has had no frame for 8 s gets `nozzleTemp`, `bedTemp0` and
  `printLeftTime` again. Creality Print's device page drops a socket that is silent for 20 s;
  stock pushes temperatures continuously.
- `reqGcodeFile` and `reqGcodeList` list newest first (Creality Print looks for its upload at entry 0). Every other set
  key is refused and logged: `gcodeCmd`, `setPrinterCfg`, `restartKlipper`, `restartFirmware`,
  `resetSystem`, `linuxUpgrade`, `mcuUpgrade`, `exportLog`, motion, and the rest.
- HTTP: `GET /info`, `POST /upload`, `POST /upload/{filename}`, `GET /downloads/gcode/{filename}`.
  Nothing else. No directory listings, no cert or key files, no CORS header.
