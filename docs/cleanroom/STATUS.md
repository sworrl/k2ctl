# Status

| Spec | State | Date |
|---|---|---|
| README.md (index, rules, inventory) | done | 2026-10-15 |
| system-boot.md | done | 2026-10-15 |
| network-cloud.md | done (agent cut off at the very end, file complete) | 2026-10-15 |
| camera-ai.md | done (written by the main session from the camera agent's findings, the agent was stopped before writing) | 2026-10-15 |
| core-ui.md | done | 2026-10-15 |
| klipper-extras.md | done | 2026-10-15 |

| Replacement | Spec ready | Built | Tested off-printer | Shadowed | Switched on |
|---|---|---|---|---|---|
| k2core (os/core) | yes | 2026-10-16, ARMv7 6.5 MB | go test -race, fake Moonraker + fake Klipper | no | 2026-10-16 (first print ran on it) |
| k2screen (os/screen) | yes | 2026-10-16, ARMv7 0.8 MB | desktop PNG walk of every screen | no | 2026-10-16 (first print ran on it) |
| k2cam (os/media) | yes | 2026-10-16, ARMv7 10.2 MB | go test -race, test clip, leak test | no | 2026-10-16 (first print ran on it) |
| slicer profiles (os/slicer) | yes | 2026-10-16 | Orca profile checks, 145 test slices | n/a | n/a |
| openk2 (os/system) | yes | 2026-10-16 | 207 checks under sh and dash, shellcheck clean | no | 2026-10-16 (first print ran on it) |

## First live switch test, 2026-10-16 01:26-01:34 (printer idle, owner present)

- `openk2 install`, dry run, `switch` and `revert` all did what they should. All 14 stock daemons
  stopped and stayed stopped. Klipper and Moonraker pids unchanged. Cloud hosts resolved to 0.0.0.0,
  172.23.88.101 unreachable, adb/9999/80 closed. Revert brought every stock daemon, port and file
  back; no openk2 traces left.
- k2screen: ran with live data, 6 % of one core idle, 5 MB. Rotation 90 is upright (owner checked).
  Touch works with 0..0 absinfo. Bugs: long names overlap in the Files list, no thumbnail/slicer/
  layer data for Creality Print files.
- k2cam: real camera at 1280x720, /snapshot.jpg in 0.7 s via the printer's ffmpeg, WebRTC compat
  endpoint worked with k2eye, 17 MB, 2 % CPU.
- k2core: FAILED to come up. This Moonraker lacks `connection.register_remote_method`; k2core
  treated the -32601 as fatal and looped reconnecting, so its safety duties were not running. Fix
  sent to the builder (registration optional, duties independent of the Moonraker link).
- openk2: false warning "libnss_files not found" (it is at /lib/libnss_files.so.2); `status` prints
  the stock-running list twice.
- k2ctl loses its device-socket features while switched (9999 gone). Light fixed: k2ctl now fades
  `output_pin LED` through Moonraker.

## First print and screen bench, 2026-10-16

- First print on the open stack: dual SSD 5.25" adapter, green PETG T1B, OrcaSlicer 2.4.2 file,
  started by k2core (slot map T0->T1B), 116 min, completed. k2core prep fixes (endpoint timeout,
  power-loss skip) and the false end-of-print runout fix are deployed.
- k2screen on the printer, bench round 3 (full effects): every phase 50-58 fps average, worst
  second 37.5 (everything-at-once, governor shed 1), 16-44 % of one core, zero stalls over 100 ms.
  Klipper ~14 % during the bench. Printer left switched to openk2.

## Screen fixes checked on the printer, 2026-10-16 07:58 MDT

- k2screen 935,272 bytes deployed (binary swap, procd respawn). Progress ring full at 100 % on the
  completed job. The fault banner showed the stale 9002 (false end-of-print runout) and 9003 (first
  prep timeout); both cleared with `k2core_fault_clear` by id, banner gone.
- The "stale job card" and clipped temperature labels seen earlier were bench leftovers in a
  dirty-area-only screen after SIGCONT, not live-data bugs; k2screen now repaints fully on SIGCONT.
- Spec-side note for anyone grabbing the screen: `/dev/fb0` is double-buffered (virtual 480x1600).
  Read the page at `/sys/class/graphics/fb0/pan`'s y offset; the other page is the hidden one, up to
  two frames old.

## Change request: idle power-down, 2026-10-16 (owner: "the chamber light and the screen dont idle off")

Both are requirements for the builders. Facts are in `core-ui.md` section 5, "Panel power on this
kernel".

### k2screen (os/screen)

Observed: with `sleep_min = 1`, k2screen ran its `screen_off_cmd` (`screen.sh off`) on time, after
one minute with no touch, and the panel stayed lit. The timer is fine, the off command is not. [O]

1. Blank by setting the backlight to 0 (`brightness.sh 0`). Wake by setting the user's configured
   brightness again, not a fixed number, so a brightness change in settings survives a sleep.
2. The defaults must work on a K2 with no config edits. Configs written by older builds hold
   `screen_off_cmd = screen.sh off` and `screen_on_cmd = screen.sh on`; treat those exact values as
   the old default and use the new behavior, so existing installs are fixed by the binary swap.
   A custom command the owner typed in still wins.
3. Keep the first touch on a dark panel as wake-only (it must never press a button).
4. While dark, do no rendering work beyond what is needed to notice a touch and keep state current
   (no effects, no camera decode, no model view frames).
5. Wake by itself, without a touch, when a new fault appears, and when a print finishes, is
   cancelled or starts. Then the normal idle timer runs again.
6. Spec-side workaround in place until the swap: the printer's `screen.conf` has
   `screen_off_cmd = brightness.sh 0` and `screen_on_cmd = brightness.sh 80`. With item 2 the new
   binary must handle these too (they are custom values, so they are used as written).

k2screen idle power-down: built 2026-10-16 (ARMv7 936,664 bytes), desktop `--case sleep` checks
pass (16/16) along with the walk and `--case done`; built, not yet tested on the printer.

### k2core (os/core): chamber light idle-off

Today nothing turns the chamber light off: k2core fades it on in the print prep and only a user
turns it off. Required:

1. New settings in the `light` block: `idle_off_min` (default 10; 0 disables) and nothing else
   unless needed.
2. The light is "idle" when `print_stats.state` is not `printing` and not `paused`, and the light
   is on (`output_pin LED` value above 0).
3. Start the timer when the printer becomes idle with the light on, and when the light is turned on
   (by anyone, any path: k2core, k2ctl, the screen, a macro, the console) while idle. Track the LED
   from Moonraker's object status, not only from k2core's own commands, since k2ctl and macros set
   it directly.
4. When the timer runs out, fade the light off with the existing fade path, and log one line.
5. Never turn it off while `printing` or `paused`, and cancel the timer the moment a print starts.
   The prep's light step keeps fading it on at print start, as today.
6. Changing the level while idle (on to a different level) restarts the timer.
7. Report the timer through `k2core_status` (or the equivalent status call): seconds left, or none.

k2core light idle-off: built 2026-10-16 (ARMv7 6,815,896 bytes, `light.idle_off_min`, status
`k2core_status.light.idle_off_s`), go vet and go test -race pass; not yet tested on the printer.

### Idle power-down checked on the printer, 2026-10-16 12:02-12:05 printer time (idle, standby)

- k2core 6,815,896 bytes deployed (binary swap, procd respawn). `k2core_status` showed
  `light.idle_off_s` 589 right after start, light on, `print_stats` standby. At 12:03:21 it logged
  "on at duty 1.000 with no print for 10 min ... fading it off" and faded to 0 in 824 ms. Moonraker
  `output_pin LED` read 0.0 afterwards. [O]
- k2screen 936,664 bytes deployed, the two stopgap lines removed from `screen.conf` (old binary had
  left the panel dark; the new one lit it to `backlight(204)` at start, brightness 80). With
  `sleep_min = 2` the backlight read `backlight(  0)` at 2 min. CPU: 326 ticks per 20 s awake (full
  effects), 25 ticks per 20 s dark. [O]
- Not yet checked on hardware: wake on touch with the new binary, auto-wake on print start, finish
  and new fault. Next print covers the print ones.
- Open: `openk2 revert` while the panel is dark leaves the backlight at 0 under the stock app (stock
  only runs `screen.sh on`). Revert should run `brightness.sh` with a sane level first. For the
  os/system builder.

## Change request: heat and unclog, 2026-10-17 (owner: "i need a heat and unclog mode and set of controls on the screen of the k2")

Trigger: a TPU print from the side spool (CFS off) stopped feeding after 13 min. The stock unload
then cut the filament but left it in the toolhead (fault 852), and the owner had no way on the
screen to heat the nozzle and work the filament out.

### Facts (spec side, 2026-10-17, idle printer) [O][F]

- `extruder.min_extrude_temp` 170 C, `max_temp` 390, `max_extrude_only_distance` 1000 mm,
  `max_extrude_only_velocity` about 212 mm/s, `rotation_distance` 6.9. [O configfile]
- Toolhead filament sensor: `filament_switch_sensor filament_sensor` (`filament_detected`). [O]
- Stock unload from the side spool (`QUIT_MATERIAL`): heat, `BOX_GO_TO_EXTRUDE_POS`, cut
  (`BOX_MOVE_TO_CUT`), then only `G0 E-10 F360` if the sensor still sees filament. 10 mm never
  clears the sensor, so it always ends in key852 for a side spool; the owner has to pull by hand. [F]
- Stock building blocks that worked with CFS off: `BOX_GO_TO_EXTRUDE_POS` (nozzle over the purge
  chute), `BOX_MOVE_TO_CUT` (cutter), `BOX_NOZZLE_CLEAN` (wipe), `SET_PIN PIN=fan0 VALUE=0..255`
  (part fan). All need the printer homed. [F][O print log]
- The TPU purge in the stock load is limited by the filament's max volumetric speed (2 mm3/s,
  under 1 mm/s of filament), so a normal 140 mm flush takes several minutes and looks stuck. [O]

### Requirement: k2core (os/core)

All motion and heater logic for this lives in k2core, so the screen, k2ctl and the device socket
can share it. New agent methods (names up to the builder, document them in API.md):

1. Heat: set a nozzle target (0 = off), clamped to the existing `print.max_extruder_c`.
2. Jog the extruder: extrude or retract a length (1..150 mm) at a speed (0.5..8 mm/s). Refuse below
   `min_extrude_temp` with a clear error. Run long jogs as short segments (no segment over about
   5 s) so a stop takes effect within one segment.
3. Stop: ends any jog or routine after the current segment. Leaves the heater as it is.
4. Positions: purge chute (`BOX_GO_TO_EXTRUDE_POS`), and an access position (head at the front
   middle, bed lowered to at least 100 mm, so the toolhead can be reached by hand). Both only when
   homed; a Home method (`G28`) is allowed only when idle.
5. Routines, each a sequence of steps with a step name, progress and an optional prompt that waits
   for the user ("Pull the filament now" with Done / Again / Cancel). Cancel works at any step.
   - Pull out: heat to the material temperature, push 5 mm, then retract in slow steps (default
     2 mm/s) while prompting the user to pull gently from the top. Ends 30 mm after the toolhead
     sensor clears, or at 150 mm, whichever is first.
   - Purge: at the chute, extrude a length slowly (the material's speed), then wipe.
   - Cold pull: heat to the hot temperature, push 10 mm, set the pull temperature, wait for the
     nozzle to fall to it (part fan on to speed it up), then prompt "pull firmly now" while
     retracting 50 mm. Offer Again. Temperatures per material, editable: PLA 210/90,
     PETG 240/110, ABS/ASA 250/130, PC 270/150, Nylon 250/140, TPU 230/no cold pull (TPU stretches;
     use Pull out).
   - Cut: move to the cutter (`BOX_MOVE_TO_CUT`) after a confirm.
   - Cool down fast: target 0 and part fan at 100 % until the nozzle is under 60 C, then fan off.
6. Material presets (name, hot temperature, pull temperature, slow speed) in the config, with the
   defaults above.
7. Safety:
   - Nothing here while `printing`.
   - While `paused`, only heat and extruder jogs at the purge chute (for a mid-print jam), no other
     moves, cut or routines. Resume stays the owner's normal Resume.
   - Heater watchdog for this mode: if the nozzle has a target set through these methods and there
     has been no command or prompt answer for `unclog.idle_off_min` (default 15), turn the nozzle
     off and log it. The existing idle heater timeout keeps running too.
   - Every routine logs its steps. A routine never leaves the part fan on.
8. Status: the current routine, step, progress, prompt and nozzle temperature/target go out in
   `k2core_status` and as an event, so the screen can follow along.

### Requirement: k2screen (os/screen)

A "Nozzle" screen ("Heat & unclog"), reachable from the home screen's quick actions and from Move.

1. Big live nozzle temperature and target, with a heating bar. Material chips set the target in
   one tap; a number entry for a custom value; an Off button always visible.
2. Extruder: Extrude and Retract buttons, length chips (5, 10, 25, 50, 100 mm) and speed chips
   (Slow 1 mm/s, Normal 3, Fast 6). Greyed out with "heat to 170 C first" while too cold.
   A Stop button that is always visible while anything moves.
3. Position buttons: Purge chute, Access (front), Home (when not homed, idle only).
4. Routine buttons: Pull out, Purge, Cold pull, Cut, Cool down. A routine shows its step, progress
   and prompts in a panel with the prompt's buttons; Cancel always visible.
5. Toolhead filament sensor state shown (filament present or not).
6. Leaving the screen with the nozzle hot shows a small "Nozzle hot, NNN C" chip in the status bar
   that opens this screen; tapping it is the quick way back to Off.
7. While paused, show only heat and jog (as k2core allows). While printing, show the screen read
   only with a note.
8. Wake rules from the idle power-down change still apply; a routine prompt wakes the panel.

`unclog_tune`: owner addition, `sound.unclog_tune` (default `taps`, `""` for none, needs `sound.enabled`) plays in the background when any unclog routine starts, never for plain heat or jogs.

Heat and unclog: built 2026-10-17 (k2core ARMv7 7,209,112 bytes with methods `k2core_unclog_heat`, `_jog`, `_stop`, `_move`, `_home`, `_routine`, `_answer`, `_cancel`, `_material` and status `k2core_status.unclog`; k2screen ARMv7 1,126,224 bytes with the "Heat & unclog" screen), go vet, go test -race and the desktop `--case unclog` pass; built, not yet tested on the printer.

## Change request: feed watchdog, 2026-10-17 (owner: "do any and all methods to detect. if the method is not reliable. weight it less")

Trigger: a TPU print from the side spool stopped feeding 13 min in and the printer never noticed
(no sensor or error event). The nozzle was not clogged (spec side pushed 20 mm through at 240 C
afterwards, it flowed). Goal: detect "commanded extrusion, but filament is not moving" from every
signal we have, weight each by how reliable it is, and act on the combined evidence.

### Facts (spec side, 2026-10-17, during a TPU print) [O][F]

- Commanded feed: `print_stats.filament_used` (mm, cumulative, commanded) and
  `motion_report.live_extruder_velocity` (mm/s) are live during a print. [O]
- The extruder's driver is not readable: the only TMC section is `tmc2208 stepper_z`. No stall or
  load signal from the extruder motor. [O configfile]
- The toolhead sensor (`filament_switch_sensor filament_sensor`) only reports presence; slipping or
  stalled filament still reads present. Klipper's runout handling already pauses on absence. [O]
- CFS: `box.T<n>.measuring_wheel` is a float per CFS unit (seen -106392.34 idle), present only when
  filament is fed through that CFS. Units and sign unknown: calibrate against commanded mm. With
  CFS off (`box.enable` 0, side spool) it does not move. [O]
- Heater power vs flow, TPU first layer, 3 min at 5 Hz: mean flow 0.74 mm/s, `extruder.power`
  0.285 while extruding vs 0.239 while not, but power standard deviation 0.234, best lagged
  correlation with smoothed flow 0.16 at about 14 s lag. Real but weak at low flow; expected to
  grow with volumetric flow. [O]
- Strain gauge `prtouch_v3`: status has `pres_data` (20 values, all 0 during the print),
  `pres_state` true. Its config has `apax_*` settings (Creality's auto pressure-advance
  calibration, which senses nozzle force while extruding), so the sensor responds to extrusion
  force, but no live readout during a print is known. Research item, see detector D4. [O][F]

### Requirement: k2core (os/core) feed watchdog

A new module that every few seconds compares commanded feed with each available measurement and
fuses the results.

1. Windows: evaluate every 5 s over a rolling window (default 30 s). Skip windows with less than
   3 mm commanded (travel, retractions, slow detail). Only while `printing`, never during k2core's
   prep, never in the first 60 s after the print's first extrusion (purge and prime).
2. Detectors. Each gives, per window, evidence e in [-1, +1] (+1 = feed stopped, -1 = feeding fine,
   0 = no opinion) and a confidence c in [0, 1]. Each has a base weight w (config, defaults below).
   - D1 CFS wheel (w 0.9): measured wheel change vs commanded mm for the active CFS unit. Learn the
     scale (wheel units per mm, with sign) during the first minutes of each print, from windows with
     enough flow; c = 0 until calibrated. Ratio under 0.3 = strong stop evidence.
   - D2 external motion sensor (w 0.9): any number of sensors post a cumulative measured length
     (see the evidence method below). Same ratio logic, own calibration. Stale for over 5 s: c = 0.
   - D3 heater power (w 0.15): per print, fit the expected extra heater duty against commanded
     volumetric flow (filament area x velocity), with the lag found by cross-correlation. Evidence
     when the commanded flow is high enough that the expected effect is clearly above the power
     noise, else c = 0. Confidence scales with that signal-to-noise. Never pauses on its own.
   - D4 strain gauge (w 0, off by default): placeholder that reads `prtouch_v3.pres_data` and logs
     whether it ever changes during a print. No evidence until a live readout path is verified on
     hardware. Spec side will investigate and report under QUESTIONS.
   - D5 camera (w 0.3): verdicts from k2eye ("material appearing" / "nozzle moving, no new
     material") posted through the evidence method with their own confidence. Slow, so a verdict
     stays valid for 120 s.
   - D6 toolhead sensor (w 1.0): filament absent while printing = definite. Klipper's runout path
     still acts; the watchdog only records it.
3. Fusion: score S = sum over detectors of w x c x e, as a smoothed value over the last windows.
   Warn when S stays above `warn` (default 0.5) for 2 windows: log, k2core:state event, the
   `sound.fault_tune`, fault entry. Act when S stays above `act` (default 0.8) for 3 windows: do what
   `print.on_problem` says (default pause). Low-weight detectors alone can warn but cannot act unless
   they agree with each other for twice as long.
4. Reliability learning: a method to mark the last warning or pause as a false alarm or as real.
   Keep per-detector hit and false-alarm counts on disk and scale each base weight by
   (hits + 1) / (hits + false alarms + 2), within 0.25x..1.5x of the base. Report the learned
   weights in status.
5. Evidence method (name up to the builder, e.g. `k2core_feed_evidence`), callable through
   Moonraker's `/server/extensions/request` so a small Wi-Fi sensor and k2eye can post without any
   other service:
   `{"source": "esp32:<id>" | "k2eye", "kind": "counter" | "verdict",
     "mm": <cumulative measured mm, counter>, "runout": <bool, optional>,
     "verdict": "feeding" | "not_feeding" | "unknown", "confidence": 0..1, "ts": <unix s, optional>}`
   Unknown sources are accepted and listed in status.
6. Status: per detector (available, calibrated, last e and c, weight, learned weight), the fused
   score, the state (ok / warn / acted) and the last 10 minutes of window scores. A
   `k2core:state` event with reason `feed` on every state change.
7. Config block `feedwatch` with enable (default true), window, warn and act thresholds, per-
   detector weights and enables, and the actions. Document in DESIGN.md, API.md, SAFETY.md.

k2core feed watchdog: built, not yet tested on the printer (2026-10-18; `internal/feedwatch`,
methods `k2core_feed_evidence`, `k2core_feed_feedback`, `k2core_feed_status`, config `feedwatch`,
faults 9020/9021; D3 reworked for the spec side's live facts: 300 s heater window, fan
covariates, no opinion under 3 mm3/s; questions under "From the feed watchdog builder" in
QUESTIONS.md).

### Requirement: sensors and k2eye (outside the clean room, our own code)

- An ESP32 filament motion sensor firmware in `os/sensors/feedwatch/`: supports a BTT SFS v2
  style pulse output plus switch, or an AS5600 magnetic encoder on a wheel, Wi-Fi setup, and posts
  the counter to k2core every second (and on runout). Build and document; hardware not fitted yet.
- k2eye: while printing, a periodic extrusion check from the camera that posts a D5 verdict.

### Heat and unclog, first use on the printer, 2026-10-18 00:30-00:50 (owner at the printer, TPU stuck)

- [O] The owner's taps on the new screen never reached k2core: k2core logged no unclog call at
  all, k2screen logged none either. The owner fell back to the CFS screen's unload (twice):
  `BOX_QUIT_MATERIAL` failed with `macro_retrude_err` (CFS off for this filament), `QUIT_MATERIAL`
  cut and backed out 10 mm. Must fix: find why the screen's unclog actions do not arrive, and make
  every failed call show its error on the screen.
- [O] Spec side ran the pull-out by hand: 230 C, push 5 mm, then 150 mm of retract in 5 mm steps at
  2 mm/s. The toolhead sensor read filament present the whole time: the gears turned and the TPU
  did not move (gears lost grip or TPU wound on the gears). Pull out must detect this: if the
  sensor has not cleared after 60 mm, stop, say the extruder is slipping, and offer "Unlock head"
  and the hand-removal guide below.
- [O] The owner needed the head free to reach the hotend screws and had no way to do it from the
  screen. Spec side sent `M84`.

### Additions to the heat and unclog change request (owner: "This also needs an animation screen")

1. An "Unlock head" button (sends `M84`, marks the axes unhomed; confirm first, refused while
   printing) on the unclog screen and on Move. Shows a warning when the nozzle is above 50 C.
2. An animated guide screen for clearing a stuck filament by hand: simple drawn animations
   (LVGL shapes and motion, no video files) step by step, with Next/Back, the live nozzle
   temperature on every step, and the action buttons the step needs (heat, off, unlock head,
   retract 10 mm, cool down). Steps: heat to the material temperature, unlock the head, move the
   head to the front by hand, pull the filament up from the top while the extruder backs out, if
   it will not move: nozzle off, wait for it to cool under 50 C (wait step with the animation of a
   cooling nozzle), open the toolhead cover, remove the screws holding the hotend/extruder
   (generic wording, no part numbers we have not verified), clear wound or chewed filament from the
   gears, reassemble, home, purge at the chute. Reachable from the unclog screen and offered
   automatically when Pull out detects slipping.
3. The routine panels (Pull out, Cold pull, Purge) get the same style of small animation for the
   current step (filament moving up or down, nozzle heating or cooling, hand pulling).

### Hub mount print start, 2026-10-18 01:31-01:48 (spec side, owner's job) [O]

- The feed watchdog's first real catch: a CFS job (T0 -> T1D) started with an empty toolhead.
  The file (Creality Print, from our own 3MF presets) has no `T<n>` and a blank tool-change
  G-code, so nothing loaded the slot. D6 (toolhead sensor empty) warned at 5 min and paused 10 s
  later. Correct result.
- k2core `cfs_action load` reported "done" while Klipper skipped every step with
  `skip BOX_SET_TEMP due to error: macro_retrude_err` (a leftover from a failed unload earlier).
  `BOX_ERROR_CLEAR` then a second load worked (sensor true, flush logged). Must fix: a load or
  unload is only "done" when the toolhead sensor (and the box state) shows the expected result;
  watch the G-code responses for `skip ... due to error` and `!!` lines and fail the operation
  with that text. Offer clear_error + retry.
- Print start with CFS on and filament already in the toolhead: `filament_conflict_check` fails
  with "filament conflict (extruder, five_way)". Our prep must handle a file with no `T<n>`:
  when the file never selects a tool, make sure the mapped slot is what's in the toolhead (load
  it first if the head is empty, unload/load if another slot is in), then skip the conflict
  check. The `cfs_map` step was not in the step list although a `slot_map` was given; find out
  why and log it.
- `k2core_print_cancel` only cancels a prep (409 "no print start is running" during a print);
  it should cancel a running or paused print too (Moonraker `printer.print.cancel`).
- The toolhead sensor reads `enabled: false` with the CFS on (runout handled by the box), while
  `filament_detected` still follows the filament. D6 must keep using `filament_detected` and
  log the enabled flag.

Heat and unclog fix (2026-10-18, unclog fix builder): root cause on the screen side (Extrude/Retract greyed by k2core's stale `can_extrude` snapshot, and greyed buttons dropping taps without a trace); every call now logged on both sides, refusals and timeouts shown on screen; pull out stops as "extruder slipping" after 60 mm with Unlock head and the hand guide offered; `k2core_unclog_unlock` (M84) on the unclog screen and Move; animated hand-clearing guide and step animations in the routine panels. k2core ARMv7 7,209,112 bytes, k2screen ARMv7 1,151,464 bytes; go test -race, `--case unclog` (44 checks), `--case guide` (17, also against the real k2core via `fake_printer.py --real-k2core`), walk, sleep and done pass. Built, not yet tested on the printer.

CFS print start fix (2026-10-18, print-start builder): root causes as in QUESTIONS.md "From the print-start builder" (no `T<n>` in our files and k2core's prep only mapping named tools, so no `cfs_map` and no load; a CFS cancel emptying the head; skipped load steps counted as done; prints outside k2core unchecked). New: prep step `load_slot` (loads the first extrusion's slot into an empty head after `BOX_ERROR_CLEAR`, swaps a slot k2core loaded, trusts unknown filament and logs it; `conflict_check` left out after it; `notes` give every left-out step's reason); verified loads and unloads (`!!` / `skip ... due to error` from gcode responses and `server.gcode_store`, toolhead sensor afterwards; `clear_error` + retry offered); prints k2core did not start with the CFS on, an empty head and a file extruding before any `T<n>` are paused with fault 9010 "No filament in the toolhead: load <slot> and resume" and `k2core_print_load_resume`; `k2core_print_cancel` cancels running and paused prints; k2screen shows "Load <slot> and resume" (home and fault dialog) and sends every file start and Stop through k2core. k2core ARMv7 7,274,648 bytes, k2screen ARMv7 1,154,392 bytes; go test -race ./... passes, `--case emptyhead` (5 checks), walk, sleep, done, unclog and guide pass. Built, not yet tested on the printer.

### Creality Print 7.3 compatibility and CFS unit ID guard, 2026-10-18 [O]

- **Touchscreen CFS box ID off-by-one (`os/screen`) + unconnected CFS unit guard (`os/core`)**:
  `k2screen` converted k2core's 1-based CFS unit ID (`id: 1`) to 0-based (`0`), while k2ctl's `/api/status` passed `devsock.BoxsInfo`'s 1-based `id: 1` through unchanged; when `scr_cfs.c` sent `bx->id + 1` (`"T2"`), `k2core` forwarded `BOX_INFO_REFRESH ADDR=2 NUM=15` to Klipper for non-existent CFS unit 2, which blocks Klipper's gcode reactor for 5 × 20 min = 100 minutes. Fixed in `os/screen` (`k2core.c` keeps 1-based `1..4` for CFS units and `0` for the external rack; `scr_cfs.c` derives the 1..4 unit from slot labels or `bx->id`) and guarded in `os/core` (`cfsUnitConnected` returns 409 `"CFS unit N is not connected"` before sending `BOX_INFO_REFRESH` or `BOX_MODIFY_TN_DATA`).
- **`k2core` device-socket compat during `prep` (`os/core/internal/devsock`)**:
  While `k2core` runs `prep` (including the ~2.5 min `load_slot` sequence), Klipper's `print_stats` still holds the previous job (`cancelled`, old `filename`), so Creality Print 7.3 showed `Print Abort` at `0%` (`0 / 10000`) for the previous file. `devsock.buildState` now overlays `k2core`'s active `prep` (`state: 1`, `deviceState: 1`, new `printFileName`, `printProgress: 0`, `printJobTime: elapsed`, and `selfTestStep` `7` "Feed" during `load_slot`, `2` "Homing", `3` "Nozzle heating", etc.), routes `stop` during `prep` to `k2core_print_cancel`, falls back to `virtual_sdcard.layer` / `layer_count` instead of `10000`, answers `get reqGcodeList`, and accepts Creality Print 7.3's `bedTempControl: {"num":0,"val":70}`, `setFeedratePct`, `feedInOrOut`, and `refreshBox`.
- **`k2cam` WebRTC SDP offer normalization (`os/media/internal/webrtcsrv`)**:
  Creality Print 7.3's JS strips non-H.264 `a=rtpmap:` lines from its WebKit SDP offer before POSTing to `:8000/call/webrtc_local` while leaving all stripped payload type numbers on the `m=video` line, which pion rejected with `payload type not found`. `normalizeOffer` now strips `m=video` payload types that have no matching `a=rtpmap:<pt>` (and drops orphaned `a=fmtp:` / `a=rtcp-fb:` lines).
- Deployed to printer (`k2core` 7,274,648 bytes, `k2screen` 1,154,552 bytes, `k2cam` 10,813,592 bytes).
