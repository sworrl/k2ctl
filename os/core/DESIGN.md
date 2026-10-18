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
  `load_slot` (below), light and resets, then starts the file. The file's `START_PRINT` does homing,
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

Slot map: tools come from the file's `Tn` lines; a file with none (Creality Print from our
presets: blank tool-change G-code, start G-code `MATERIAL_CHECK CANCEL=1` + `START_PRINT`) uses
T0. Until 2026-10-18 such a file was treated as using no tool, which is why a device-socket
start carrying `{T0: T1D}` had no `cfs_map` step. `Tn` is logical slot `T{n/4+1}{A..D}`. The
physical slot comes from the call's `slot_map`, else the map stored with `k2core_cfs_map`
(used once), else identity. k2core sends `BOX_MODIFY_TN <logical>=<physical>` for each used tool
whose current box map differs, so a map left over from an earlier job never leaks into the next
one. Material check: the file's `filament_type` for each tool against the slot's type name from
`box.same_material`. A mismatch blocks unless `print.allow_material_mismatch`.

### The toolhead and `load_slot` (2026-10-18)

Root cause of "CFS prints start with an empty toolhead and print air": nothing in such a file
loads a CFS slot (no `T<n>`), master-server's screen flow did that before, and k2core's prep
only set the map. Cancelling a CFS print also pulls the filament out of the toolhead, so the
next print starts empty.

`load_slot` (CFS jobs) works out the physical slot the first extrusion uses (the file's first
`T<n>` in file order, T0 without one, through the slot map, then the box map) and, when it
runs, reads the toolhead sensor fresh:

| Toolhead | k2core knows | Does |
|---|---|---|
| empty | | `BOX_ERROR_CLEAR`, verified load of the slot |
| filament | it loaded this slot | nothing |
| filament | it loaded another CFS slot | `BOX_ERROR_CLEAR`, verified `BOX_QUIT_MATERIAL`, verified load |
| filament | it loaded the rack | fails: unload the external spool by hand first |
| filament | nothing (restart, someone else loaded) | trusts it is the slot, logs it |
| sensor unknown | | fails |

"k2core knows" is `toolhead.slot`: set by k2core's own verified loads, cleared by its unloads
and whenever the sensor reads empty. The box status has no field naming the loaded slot
(klipper-extras.md 6), so nothing else feeds it. The conflict check is left out whenever
`load_slot` runs: `filament_conflict_check` answers "filament conflict (extruder, five_way)"
whenever the CFS is on and filament is in the toolhead [O], which after `load_slot` is always.
Every left-out step is named with its reason in the plan's `notes` and the log.

Verified loads and unloads (`runVerified`, shared by `k2core_cfs_action`, `load_slot` and
`k2core_print_load_resume`): Klipper's box module can skip every load step after an earlier
error ("skip BOX_SET_TEMP due to error: macro_retrude_err") and still return normally, so a
returned step proves nothing. k2core collects `!!` and `skip ... due to error` lines from
`notify_gcode_response` while the operation runs and, after each step, from
`server.gcode_store` (in case Moonraker sends gcode responses only to non-agent clients); the
first one fails the operation at that step with the text. After the last step the toolhead
sensor must read filament (load) or none (CFS unload) within 10 s. A failure offers
`clear_error` + retry (`cfs_op.offer`, `cfs_op.retry`).

### Prints k2core did not start

The owner's own restart, Fluidd and Orca start files without k2core, and the hook is not
installed on this printer, so k2core also watches: when `print_stats` goes to `printing` for a
job it did not prep, the CFS is on (`box.enable` 1) and the toolhead sensor reads empty, it
reads the start of the file. A file that selects a tool before it extrudes is left alone (the
box loads at that tool change, as observed 2026-10-10). Otherwise k2core pauses through
Moonraker and raises fault 9010 naming the slot. Klipper queues the PAUSE behind the command it
is running (usually `START_PRINT` heating and homing), so it lands before the file's first
extrusion; k2core waits up to 30 min for that answer. `k2core_print_load_resume` then loads
the slot while paused (verified), sets the nozzle back to the paused target with `M109` and
resumes. It never loads while the toolhead holds filament (it resumes only), and a resume by
someone else with the head still empty pauses again.

`k2core_print_cancel` cancels a running or paused print too (`printer.print.cancel`); the
post-cancel heater timer covers the follow-up as for any cancel.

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
   first layer. A job that is already printing when k2core starts is never checked. The same
   transition runs the empty-toolhead check above.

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

## Heat and unclog

`internal/unclog` (engine) and `internal/core/unclog.go` (agent methods, guards, watchdog),
from the change request "heat and unclog" (STATUS.md, 2026-10-17). All the motion and heater
logic is here so the screen, k2ctl and the device socket share it. API.md "Heat and unclog"
lists the methods.

- One operation at a time (jog, move, home, routine), on the service's root context. The
  engine sends gcode through `Service.gcode` (Moonraker, or Klipper's socket when Moonraker is
  down) and reads the nozzle and `filament_switch_sensor filament_sensor` from the subscribed
  state.
- Extruder moves are cut into segments of at most `unclog.segment_s` (5 s at the asked speed),
  each `G1 E<d> F<f>` then `M400`, so the script call returns when Klipper has run it. A stop or
  cancel never interrupts a segment that was sent (Klipper runs it anyway); it takes effect
  before the next one, so within one segment. Temperature waits, prompts and the gaps between
  segments end at once. The moves run inside `SAVE_GCODE_STATE NAME=k2core_unclog` + `M83` and
  end with `RESTORE_GCODE_STATE`, which keeps a paused print's extrusion mode and E position.
- Routines are a list of named steps with a 0..1 progress, a detail line and an optional
  prompt. A waiting prompt stops the routine until `k2core_unclog_answer`; a guiding prompt
  (pull out's "pull gently", cold pull's "pull firmly") is shown while it moves. Every step,
  gcode, prompt and answer is logged with an `unclog:` prefix.
- Pull out watches the toolhead sensor after every retract segment; the first empty reading
  fixes the clear point and caps the pass at clear + 30 mm (or 150 mm). The next segment is
  shortened to land exactly on the cap. If the sensor still reads filament after
  `unclog.slip_mm` (60) of retract in one pass, the extruder is slipping (2026-10-18 on the
  printer: TPU, 150 mm of retract, the filament never moved): the pass stops before the next
  segment and the run fails with `unclog.ErrSlipping`; `finish` sets `op.slipping` and
  `op.offer` (`unlock_head`, `hand_guide`) so the screen can offer the way out. The heater
  stays on for the hand guide.
- Unlock head (`k2core_unclog_unlock`): `M84` after a `confirm: true`, never during a print
  (printing or paused) or another operation. The snapshot's `toolhead.homed_axes` is cleared
  at once so the status says unhomed before Klipper's next update. The result warns at or
  above `unclog.unlock_warn_c` (50).
- Logging: `registerMethods` wraps every `k2core_unclog_*` handler (`logUnclogCall`) so each
  call is one log line with its arguments and its result or error, refused calls included.
  Before 2026-10-18 a refusal (409) was only in the reply, which made "nothing arrived" and
  "everything was refused" look the same in the log.
- The Moonraker client answers a request for a method it has no handler for with `-32601`.
  It used to hand it to `OnNotify` and never reply, and Moonraker waits for an agent's answer
  without a time limit, so the caller (the screen) waited for ever with nothing logged.
- Cold pull retracts with `FORCE_MOVE` because Klipper refuses any extruder move below
  `min_extrude_temp` (the pull temperatures are 90 to 150 C). Without `[force_move]` it falls
  back to releasing the extruder motor and a "pull by hand" prompt (QUESTIONS.md).
- The part fan (`SET_PIN PIN=fan0`) is only turned on by cold pull and cool down; the run's
  cleanup turns it off on every exit path (done, failed, cancelled, stopped).
- Guards: `printing` refuses everything but stop/cancel/answer and running operations are
  stopped when a print starts printing; `paused` allows heat, jogs and the purge-chute move;
  positions and the purge and cut routines need X, Y and Z homed; home only when idle; a prep
  or CFS load/unload and an unclog operation exclude each other.
- Heater watchdog: armed when a target above 0 is set through these methods (or a routine),
  disarmed when the target goes to 0 by anyone. Every second the service tick checks it; a
  command or a prompt answer restarts it, and it does not count while an operation moves or
  heats on its own (only while idle or at a waiting prompt). When it runs out: `M104 S0`, one
  log line, the operation stopped. `k2core_status.unclog.idle_off_s` shows the time left.
- Sound: `sound.unclog_tune` (default `taps`) starts in its own goroutine when a routine
  starts, through the same player as the other tunes, so it never delays the routine.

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
| `print.empty_head_pause` | true | pause a print k2core did not start when the CFS is on, the toolhead is empty and the file extrudes before any `T<n>` (fault 9010, `k2core_print_load_resume`) |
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
| `sound.enabled`, `sound.on_fault`, `sound.on_complete`, `sound.on_start`, `sound.on_load` | true | |
| `sound.beep_script` | `/usr/bin/beep.sh` | |
| `sound.complete_tune`, `sound.start_tune`, `sound.fault_tune`, `sound.load_tune` | `done`, `charge`, `wahwah`, `caissons` | preset name, notes, `random`, `random:alert`, or `""` for the beep (API.md `k2core_tunes`) |
| `sound.unclog_tune` | `taps` | plays (in the background) when a heat-and-unclog routine starts; preset name, notes, `random`, or `""` for none; needs `sound.enabled` |
| `sound.tune_shift`, `sound.tune_tempo`, `sound.tune_volume` | `12`, 1.05, 50 | semitones (or `auto`), speed factor, PWM duty % 1..50 |
| `cfs.load_unload_enabled` | true | `k2core_cfs_action` load/unload |
| `cfs.step_timeout_s` | 300 | per load/unload step, 30..1800 |
| `light.transport` | `http` | `http`: each fade step is a Moonraker HTTP `POST /printer/gcode/script` (k2ctl's measured-smooth path); `ws`: agent socket |
| `light.readback` | false | debug: read `output_pin LED` after each step and log it |
| `light.ramp_ms` | 800 | default fade time, 0..10000 |
| `light.steps_per_s` | 25 | 1..50 |
| `light.gamma` | 2.2 | perceptual curve, 1..4 |
| `light.idle_off_min` | 10 | fade the light off after this many minutes on with no print running or paused, 0..1440; 0 disables |
| `unclog.idle_off_min` | 15 | nozzle off after this long with no unclog command or answer, when heated through the unclog methods; 0..240, 0 disables |
| `unclog.min_extrude_c` | 170 | jogs refused below it (Klipper's `min_extrude_temp`) |
| `unclog.segment_s` | 5 | longest extruder segment, 0.5..5 s |
| `unclog.pull_push_mm`, `unclog.pull_speed_mm_s`, `unclog.pull_after_clear_mm`, `unclog.pull_max_mm` | 5, 2, 30, 150 | pull out |
| `unclog.slip_mm` | 60 | pull out stops as "extruder slipping" when the toolhead sensor still sees filament after this much retract in one pass; 0..150, 0 disables |
| `unclog.unlock_warn_c` | 50 | `k2core_unclog_unlock` warns at or above this nozzle temperature; 30..150 |
| `unclog.purge_mm` | 50 | purge length when none is given |
| `unclog.cold_push_mm`, `unclog.cold_pull_mm`, `unclog.cold_pull_speed_mm_s` | 10, 50, 5 | cold pull |
| `unclog.cold_pull_move` | `force_move` | `force_move` (falls back to `motor_off` if Klipper refuses it) or `motor_off` (release the extruder, pull by hand) |
| `unclog.cool_down_c` | 60 | cool down ends below this |
| `unclog.heat_timeout_s`, `unclog.cool_timeout_s` | 600, 1200 | heating and cooling waits |
| `unclog.access_x`, `unclog.access_y`, `unclog.access_z` | 130, 10, 100 | access position: head at X/Y, Z at least this |
| `unclog.materials` | PLA 210/90, PETG 240/110, ABS/ASA 250/130, PC 270/150, Nylon 250/140, TPU 230/0 | `{name, hot_c, pull_c, slow_mm_s}`; `pull_c` 0 = no cold pull; `slow_mm_s` 2, 2, 2, 1.5, 1.5, 0.8 (purge speed); edited with `k2core_unclog_material` |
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
| `feedwatch.enable` | true | feed watchdog on |
| `feedwatch.window_s`, `eval_s` | 30, 5 | rolling window, evaluated every 5 s |
| `feedwatch.min_commanded_mm` | 3 | windows with less commanded filament are skipped |
| `feedwatch.start_grace_s` | 60 | no windows this long after the print's first extrusion |
| `feedwatch.warn`, `act` | 0.5, 0.8 | thresholds on the smoothed score |
| `feedwatch.warn_windows`, `act_windows` | 2, 3 | windows in a row above the threshold |
| `feedwatch.smoothing` | 0.5 | weight of the newest window in the smoothed score |
| `feedwatch.score` | `mean` | `mean`: sum w c e / max(sum w c, `min_mass`); `sum`: sum w c e |
| `feedwatch.min_mass` | 0.15 | least divisor in `mean` scoring |
| `feedwatch.low_weight` | 0.5 | detectors with a learned weight under this are low-weight |
| `feedwatch.action` | `on_problem` | `on_problem` (what `print.on_problem` says), `warn`, `pause`, `cancel` |
| `feedwatch.warn_sound` | true | play `sound.fault_tune` on a warning even when `sound.on_fault` is off |
| `feedwatch.filament_diameter_mm` | 1.75 | for volumetric flow |
| `feedwatch.heater_window_s`, `heater_min_flow_mm3_s` | 300, 3 | the heater detector's own window and least flow |
| `feedwatch.camera_valid_s`, `external_stale_s` | 120, 5 | verdict lifetime, counter staleness |
| `feedwatch.calibration_windows` | 3 | agreeing windows to learn a wheel or counter scale |
| `feedwatch.detectors.<name>.enable`, `.weight` | `cfs_wheel` 0.9, `external` 0.9, `heater` 0.15, `strain_gauge` off 0, `camera` 0.3, `toolhead` 1.0 | base weights |

## Feed watchdog

STATUS.md change request "feed watchdog, 2026-10-17" (a TPU print from the side spool stopped
feeding 13 min in and nothing noticed). Package `internal/feedwatch`, glue in
`internal/core/feedwatch.go`, methods in API.md "Feed watchdog".

Each Tick (1 s) k2core hands the engine a sample: `print_stats.state` and `filament_used`,
`motion_report.live_extruder_velocity`, `extruder.power`, `box.enable` and every connected
unit's numeric `box.T<n>.measuring_wheel`, the toolhead filament sensor, `prtouch_v3.pres_data`,
the fan values (`output_pin fan0..2`, `heater_fan hotend_fan.speed`,
`temperature_fan chamber_fan.speed`) and `fan_feedback` (RPMs, logged every 5 min while printing
and in each alarm, no detector). `motion_report`, `prtouch_v3`, `heater_fan hotend_fan` and
`fan_feedback` were added to the subscription.

Windows: every `eval_s` while `printing`. Skipped (counted in history, counters untouched)
during k2core's prep, until the first extrusion and `start_grace_s` after it, until the window
is full, and when less than `min_commanded_mm` was commanded. Commanded mm is the change of
`filament_used` (the positive part of the extruder velocity, integrated, if it is missing). A
steady commanded rate is never evidence of feeding: only measurements give opinions.

Detectors, per window evidence e (-1 feeding .. +1 stopped) and confidence c:

- D1 `cfs_wheel`: only with `box.enable` 1. The unit whose wheel moved is the active one (with
  several, the one nearest its calibrated scale; with none, the last active). Scale (units per
  commanded mm, with sign) learned per print from `calibration_windows` windows with at least
  twice `min_commanded_mm` that agree (same sign, within 2x of the median); c 0 until then,
  then followed slowly in windows that look normal. Normalised ratio under 0.3 gives +1, 0.7 and
  over -1, linear between; c 0.5..1 with the commanded mm.
- D2 `external`: each counter source with its own calibration and the same ratio rule; `runout`
  true is +1 at c 1; no post for `external_stale_s` gives c 0. Sources combine as the
  confidence-weighted mean, c the highest.
- D3 `heater`: fitted per print on at least 10 min of history before its own window:
  power = a + b x flow(t - lag) + sum g x fan for each fan that changed; the lag (0..30 s) by
  the best correlation with 5 s smoothed volumetric flow. No fit when the flow hardly varied.
  Over `heater_window_s` (300 s, because the heater loop cycles power 0.0..0.66 over about
  5 min even at steady flow, spec side 2026-10-17) it compares the measured extra duty with the
  expected b x flow. No opinion under `heater_min_flow_mm3_s`, or when the expected effect is
  under twice the noise of a window mean of the fit residuals; c rises from there to 1 at six
  times. The fit stops learning once the score is positive or the state is not ok.
- D4 `strain_gauge`: off. Logs the first change of `pres_data` during a print and a count at
  the end; never evidence until a live readout is verified.
- D5 `camera`: the newest verdict from any `verdict` source, valid `camera_valid_s`.
  `not_feeding` +1, `feeding` -1, `unknown` no opinion, c the posted confidence.
- D6 `toolhead`: filament absent while printing is +1 at c 1 (Klipper's runout pause still
  acts; k2core does not pause for it before its own act rule). Present says nothing.

Fusion: raw score sum w c e / max(sum w c, `min_mass`) with w the learned weight (or the plain
sum with `score: "sum"`; with the change request's weights that sum can never reach `warn`
from the heater and camera, so `mean` is the default), smoothed as an exponential average
(`smoothing`). Warn: smoothed score above `warn` for `warn_windows` windows: log, fault 9020,
`k2core:state` reason `feed`, the fault tune. Act: above `act` for `act_windows` windows while
warned, and a detector at or over `low_weight` gives stop evidence in that window, or at least
two low-weight detectors give stop evidence above `act` for twice `act_windows` windows: the
action (default `print.on_problem`, pause), fault 9021. Low-weight detectors alone can warn but
never act unless two agree. Resume clears the window and the state; calibrations stay.

Reliability: `k2core_feed_feedback` marks the last alarm as `false_alarm` or `real`; each
detector that gave stop evidence in it gets a false alarm or a hit in
`state_dir/feedwatch.json`. Learned weight = base x 2(hits+1)/(hits+false_alarms+2), within
0.25x..1.5x (no history: 1x). With `min_mass` a detector alone speaks with its learned weight,
so the heater (0.15) marked false twice (0.075) no longer warns alone.

## What k2core does not do

- The stock IPC, shared memory and `device_state_shm` layout: not needed once all stock daemons
  are stopped together.
- AI checks, capture and timelapse (`M5001`): k2cam and k2eye (camera-ai.md).
- Screen blanking, `/tmp/load_done`: k2screen.
- mDNS: a stock responder (umdns or the stock `mdns`) as system/ decides.
- Power-loss resume: off (not testable safely yet).
- Cloud, account binding, firmware download: removed on purpose.
- Process supervision: procd respawn in `/etc/init.d/openk2` replaces Monitor.
