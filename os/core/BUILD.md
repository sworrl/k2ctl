# Building k2core

Go 1.23, no cgo, one dependency (`github.com/gorilla/websocket` v1.5.3, BSD-2-Clause).

```sh
cd os/core
make test     # go vet + go test -race ./...
make arm      # static ARMv7 binary: bin/k2core-armv7
make build    # host binary: bin/k2core
```

The Makefile uses `go` from `PATH` (or `~/.local/opt/go/bin/go`) with `GOTOOLCHAIN=local
GOPATH=$HOME/.cache/k2os-go`. Override `GO=` elsewhere. The ARM build is
`CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '-s -w'`.
Size on 2026-10-16 (after the light idle-off): 6,815,896 bytes, ELF 32-bit ARM EABI5, statically linked, stripped.
Size on 2026-10-18 (with the feed watchdog, and the heat-and-unclog work in the tree at that time): 7,209,112 bytes.

On the printer: `/mnt/UDISK/openk2/bin/k2core` started by `/etc/init.d/openk2` (system/) with no
arguments. Config `/mnt/UDISK/openk2/core.json` (see DESIGN.md, `core.example.json`). Flags:
`-config <path>`, `-stderr` (log to stderr), `-print-default-config`, `-version`.

Optional Klipper hook: copy `klipper/k2core_hook.cfg` next to `printer.cfg` and add
`[include k2core_hook.cfg]` (DESIGN.md "Moonraker-started prints"). Not on the stock K2 Moonraker: it lacks `register_remote_method`, so prints would fail to start.

## Tests

- Unit tests per package (`internal/*/..._test.go`).
- Integration: `internal/core/integration_test.go` runs the real service against a fake
  Moonraker websocket (identify, method registration, subscribe, gcode scripts, events, agent
  requests relayed like `server.extensions.request`, a dropped connection) and a fake Klipper
  API unix socket. Covers print start with a CFS slot map, a blocked start, a conflict and a gcode
  failure (heaters off, fault 9003), a Klipper `key839` fault, a Klipper shutdown, CFS set and
  refresh, a Moonraker-started job that fails the checks (paused, fault 9005), and the
  `SDCARD_PRINT_FILE` hook after a reconnect.

- Wi-Fi: `internal/wifi/wifi_test.go` runs the manager against a fake wpa_supplicant control
  socket (unix datagram, event lines mixed in): STATUS, SIGNAL_POLL, SCAN (FAIL-BUSY), SCAN_RESULTS,
  ADD/SET/ENABLE/SELECT/REMOVE_NETWORK, SAVE_CONFIG, and checks the passphrase never goes out in
  clear.

## Changes after the spec side's answers (2026-10-16)

From `docs/cleanroom/QUESTIONS.md` "Answers (spec side, 2026-10-16)" and network-cloud.md
appendix A:

- Wi-Fi uses wpa_supplicant's control socket directly (`wpa_cli` is not on the image). Config
  `wifi.ctrl_dir` defaults to `/etc/wifi/wpa_supplicant/sockets`, new `wifi.local_dir` (`/tmp`),
  `wifi.wpa_cli` removed.
- Device socket: fans by index (`fan` P0, `fanCase` P1, `fanAuxiliary` P2; on = `M106 P<n> S255`,
  off = `M107 P<n>`), fan state from `output_pin fan0..2`, `*FanPct` sets ignored as on stock,
  `state` 5 after complete or cancelled, `boxsInfo` answered in the appendix A shape (no serials).
- Stock mode no longer sends `ZDOWN` / `SET_POSITION` / `SAFE_MOVE_Z` (ZDOWN doesn't exist, D5) or
  `CXSAVE_CONFIG` (C4).
- SAFETY.md: Klipper's `idle_timeout` is effectively disabled (C14), so k2core's idle heater-off
  is the only one.

## Changes after the first live test (2026-10-16)

- The stock K2 Moonraker answers `connection.register_remote_method` with -32601. k2core looped
  reconnecting. Registration is now optional: identify is the only required step, calls arrive
  through `server.extensions.request`, events through `connection.send_event`. Test
  `TestNoRemoteMethodRegistration`. The hook docs say it does not work on the stock Moonraker.
- Safety runs while Moonraker is down: state from Klipper's `objects/query` and gcode through
  `gcode/script` on `/tmp/klippy_uds`, loud log once a minute. Test
  `TestSafetyWhileMoonrakerDown`.
- Chamber light fades (owner request): `internal/light`, `k2core_light`, device-socket `lightSw`
  with level and ramp, config `light.*`. Tests in `internal/light` and `TestLightMethod`.
- Light fade fix after the live test: the timing was right, but a cubic ease on the level, raised
  to the 2.2 power, put almost all of the duty change in the middle third, so a 1 s fade looked
  done in about 0.2 s. Now smoothstep, like k2ctl's verified fade. `TestFadeTiming` checks with a
  real clock that the steps span the whole ramp; `TestFadeCurve` checks on a virtual clock that
  the duty is about 0.39 at 0.4 s and 0.10 at 0.6 s (the cubic gave 0.05 at 0.6 s and fails it). Each fade logs its start duty, target and steps.
- Second live measurement still showed the LED reaching the target in about 0.3 s. Against a
  fake Moonraker that answers gcode after 30 ms (each request on its own goroutine), k2core
  never had two SET_PIN in flight and the steps spanned the ramp
  (`TestLightStepsWaitForReplies`), so the cause is not on the k2core side as far as can be
  tested off the printer. The fade is now driven by wall-clock time anyway: each step's duty
  comes from the time since the fade began, each SET_PIN waits for its own reply (2 s timeout),
  and ticks missed while waiting are skipped, not queued (`TestSlowRepliesSkipAhead`). Each
  fade logs the send time of every step and the total, and instant sets are logged too, so the
  printer log shows what was sent when.
- The reported jumps were a measurement artifact (samples 0.3 to 0.5 s apart, not 0.15 s);
  re-measured from one process the fade was smooth (1.0 at 0.30 s, 0.449 at 0.73 s, 0.007 at
  1.24 s for a 1200 ms ramp). The earlier master-server explanation is retracted. Related fix: the fade's start value now comes only from a value that was really
  reported (fresh `objects.query`, else a subscription value that exists). If none is known it
  uses the last duty k2core sent, else it sets the target directly instead of fading from a
  guessed 0 (`TestUnknownStart`, `TestLightStartValue`).

## Changes for the first test print (2026-10-16)

- Device-socket compat on by default, LAN only. New `set modifyMaterial` (appendix A shape) ->
  `BOX_MODIFY_TN_DATA` material and colour, `BOX_INFO_REFRESH`, fresh `boxsInfo` push. Tests
  `devsock.TestWebSocket` (parsing), `TestModifyMaterialPath`.
- CFS load and unload replace the 501, from the spec side's stock-config facts: load =
  `BOX_LOAD_MATERIAL_HEATING`, `_CUT_MATERIAL`, `_RETRUDE_MATERIAL`, `_EXTRUDE_MATERIAL TNN=`,
  `_MATERIAL_FLUSH TNN=`, `_END`; unload = `BOX_QUIT_MATERIAL`; rack = `LOAD_MATERIAL`. Idle only,
  one at a time, 300 s per step, heaters off and fault 9008 on error, `cfs_op` progress, config
  `cfs.*`. Test `TestCFSLoadUnload`.

## Changes after the first print (2026-10-16)

- `power_loss_clear` hung: the endpoint never answered over the Klipper socket. Endpoint calls
  now time out after `print.endpoint_timeout_s` (10 s), and the step is left out when
  `print_stats.power_loss` is 0. Evidence gap added to QUESTIONS.md. Test
  `TestPowerLossSkipAndEndpointTimeout`.
- Prep aborted at about 57 s with "context canceled". The prep context was already the
  service's root context, not the request's, so the cancel came from `k2core_print_cancel` or a
  k2core shutdown (SIGTERM from procd or a redeploy). The cause is now recorded
  (`context.WithCancelCause`) and shown in the fault and `prep.error`, and `main` logs the signal.
  Test `TestPrepCancelCause`.
- Light: fade steps now go over Moonraker HTTP `/printer/gcode/script` with 3 decimals, like
  k2ctl (`light.transport`, default `http`), and `light.readback` logs the pin after each step.
  Test `TestLightHTTPTransport`.

## Changes after the first completed print (2026-10-16)

- False runout 9002 during `END_PRINT` (the end sequence cuts and retracts, emptying the
  toolhead sensor while `print_stats` is still printing). Runout now needs the sensor to empty
  mid-file (progress < 0.995, not near the file end), no k2core load/unload running, and Klipper
  pausing within 60 s. Test `safety.TestNoFalseRunout`.
- `boxsInfo` lists box 0 and connected CFS units only. Test `devsock.TestBoxsInfo`.

## Light idle-off (change request "idle power-down", 2026-10-16)

- New `light.idle_off_min` (default 10, 0 disables, 0..1440). `internal/light.IdleOff` decides
  from the subscribed `output_pin LED` value and `print_stats.state`, once a second in the
  service tick; when it runs out k2core logs one line and fades the light off with the normal
  fade. Held while printing, paused, Klipper not ready, pin value unknown, or a k2core prep or
  CFS load/unload running. `k2core_status.light` = `{value, idle_off_min, idle_off_s}`.
- Tests: `light/idle_test.go` (starts when a print ends with the light on, starts when the light
  is turned on externally while idle, restarts on a level change, cancelled on print start, never
  fires while printing or paused, 0 disables, unknown value, turned on during the fade-off, retry
  after a failed fade), `config.TestLightIdleOff`, `core.TestLightIdleOff` (fake Moonraker reports
  the LED on, status shows the timer, fade to 0 after 10 min of virtual clock).
- Built, not yet tested on the printer.

## Heat and unclog (change request "heat and unclog", 2026-10-17)

- New package `internal/unclog` (engine: segmented jogs, prompts, routines, watchdog clock) and
  `internal/core/unclog.go` (methods `k2core_unclog_heat`, `_jog`, `_stop`, `_move`, `_home`,
  `_routine`, `_answer`, `_cancel`, `_material`; print-state guards; the watchdog in the tick;
  `k2core_status.unclog`). New config block `unclog` and `sound.unclog_tune` (default `taps`).
  `k2core_print_start` and CFS load/unload refuse while an unclog operation runs.
- Tests: `internal/unclog/unclog_test.go` (segmenting, stop after the running segment, pull out
  ending 30 mm after the sensor clears and at 150 mm, cold pull waiting for the pull
  temperature with the fan on and off after, `FORCE_MOVE` fallback, TPU refused, cancel at a
  prompt, cool-down fan off on cancel, watchdog clock) and `internal/core/unclog_test.go`
  against the fake Moonraker (cold refusal, printing and paused guards, homing, access move,
  clamp, print start refused meanwhile, watchdog `M104 S0` after 15 min of virtual clock,
  `unclog_tune` requested on a routine start and not for heat/jog or when `""`).
- Built, not yet tested on the printer.

## Feed watchdog (change request "feed watchdog", 2026-10-17)

- New package `internal/feedwatch` (engine, no I/O but `state_dir/feedwatch.json`), glue in
  `internal/core/feedwatch.go`, config type in `internal/config/feedwatch.go` (`feedwatch`
  block), fault codes 9020 (warning) and 9021 (acted). Methods `k2core_feed_evidence`,
  `k2core_feed_feedback`, `k2core_feed_status`; `k2core_status.feedwatch`; event reason `feed`.
  Subscribes to `motion_report`, `prtouch_v3`, `heater_fan hotend_fan` and `fan_feedback` too.
- Tests on synthetic one-a-second streams (`internal/feedwatch/feedwatch_test.go`): normal
  feeding, CFS wheel stop after and before calibration, external counter stop and runout,
  heater only (warns, never acts), camera alone, camera + heater agreeing, stale counter,
  expired verdict, the skip rules (low commanded, first 60 s, prep, not printing), resume,
  disabled, false-alarm feedback with persistence and the 0.25x..1.5x bounds, evidence
  validation, and the spec side's live facts: a 5-6 min heater power cycle at steady flow
  (0.83 and 2 mm/s) gives D3 no opinion even when the feed really stalls, the same cycle on
  varying flow never warns (six seeds), a part-fan step is fitted as a covariate. Integration
  `TestFeedWatchdogPausesOnCounterStop` (evidence through the agent method, warn, pause through
  `printer.print.pause`, faults, `feed` event, feedback). Config: `TestFeedwatchExampleMatchesDefaults`,
  `TestFeedwatchValidate`.
- Built, not yet tested on the printer.

## Heat and unclog fix, slipping, Unlock head (2026-10-18)

- Every `k2core_unclog_*` call logs one line with arguments and result or error
  (`logUnclogCall`); the Moonraker client answers requests for unknown methods with -32601
  instead of never.
- Pull out stops as "extruder slipping" after `unclog.slip_mm` (60) with the sensor never
  clear (`unclog.ErrSlipping`, `op.slipping`, `op.offer`). New `k2core_unclog_unlock` (M84 with
  `confirm`, refused during a print or another operation, axes marked unhomed, warning at or
  above `unclog.unlock_warn_c`, 50). Status adds `slip_mm`, `unlock_warn_c`.
- Tests: `TestPullOutSlipping`, `TestPullOutClearsBeforeSlip` (unclog), `TestUnclogUnlock`,
  `TestUnclogCallLog`, `TestUnclogPullOutSlippingStatus`, `TestUnknownMethodAnswered` (core);
  `go vet` and `go test -race ./...` pass. Size on 2026-10-18: 7,209,112 bytes (the same byte
  count as the build before; the new strings are in it).
- Built, not yet tested on the printer.

## CFS print start: load_slot, verified loads, empty-toolhead pause (2026-10-18)

After the hub mount print start (STATUS.md 2026-10-18: CFS prints started with an empty
toolhead). Root causes: a file sliced from our presets has no `T<n>`, so nothing in it loads a
slot; k2core's prep only mapped tools the file names (`ToolsUsed`), so a no-`T<n>` file got no
`cfs_map` step even with `{T0: T1D}`; a CFS cancel pulls the filament out, so the next start is
empty; `cfs_action load` counted a returned step as done although Klipper skipped it after an
earlier box error; prints started outside k2core were never checked for an empty head.

- `internal/gcodefile`: `FirstTool`, `ExtrudeBeforeTool`, fast `ReadStart`.
- `internal/prep`: a no-`T<n>` CFS job uses T0 (map pair, material check); new step
  `load_slot` (`Cmd.Op`, run through `prep.OpExec`); `conflict_check` only when `load_slot` is
  skipped; `Plan.Notes` (why a step is left out) and `Plan.LoadSlot`, returned by
  `k2core_print_start` / `_check` and logged.
- `internal/core/headload.go`: verified loads and unloads (`runVerified`: `!!` / `skip ... due
  to error` from `notify_gcode_response` and `server.gcode_store`, then the toolhead sensor
  within 10 s), the slot k2core loaded (`toolhead.slot`), `load_slot`, the empty-toolhead check
  for prints k2core did not start (fault 9010, `empty_head`), `k2core_print_load_resume`, and
  `k2core_print_cancel` for running or paused prints. `cfsops.go`: `cfs_op.verified`,
  `purpose`, `klipper_lines`, `offer`, `retry`; `clear_error` argument on load/unload.
- Config `print.empty_head_pause` (true). Fault 9010; 9008's text says what failed.
- Tests: `gcodefile.TestFirstTool`, `prep.TestLoadSlotNoTool` (and the plan tests updated for
  `load_slot`), integration `TestPrepLoadSlot` (empty head loads the mapped slot after
  `BOX_ERROR_CLEAR`, same slot no load, other slot unload then load, no conflict check),
  `TestCFSLoadVerified` (skip line fails with the text and heaters off, offer and retry
  arguments, retry with `clear_error`, a line only in the gcode store, sensor never confirms,
  unload leaves filament), `TestEmptyHeadOutsidePrint` (pause, fault 9010 text, load while
  paused, `M109 S220`, resume, offer withdrawn), `TestEmptyHeadNoAction` (head full, `T0`
  before extrusion), `TestPrintCancelRunning`. Existing tests that relied on the conflict check
  now skip `load_slot`. `go vet` and `go test -race ./...` pass.
- Size on 2026-10-18: `bin/k2core-armv7` 7,274,648 bytes.
- Built, not yet tested on the printer.

## Clean-room log

| Date | Builder | Sources used |
|---|---|---|
| 2026-10-18 | Implementation agent for sworrl (os/core + os/screen, CFS print start) | `docs/cleanroom/STATUS.md` (hub mount print start 2026-10-18 to the end), `core-ui.md` 9 and 10, `klipper-extras.md` 6 and 17, `QUESTIONS.md`; `os/` itself; Moonraker docs as publicly known (`server.gcode_store`, `notify_gcode_response`, `printer.objects.query`, `printer.print.pause/resume/cancel`); upstream Klipper as publicly known (`M83`/`M82`/`G92` extrusion modes, `M109`, PAUSE through the gcode queue); Go standard library |
| 2026-10-18 | Implementation agent for sworrl (os/core + os/screen, unclog fix) | `docs/cleanroom/STATUS.md` (heat and unclog, first use 2026-10-18, additions), `QUESTIONS.md`; `os/` itself; Moonraker docs (extensions: `server.extensions.request`, agent events); Klipper `M84` as publicly documented; LVGL 9.2 source in `third_party` (indev disabled-state handling); Go standard library |
| 2026-10-15/16 | Implementation agent for sworrl (os/core) | `docs/cleanroom/README.md`, `core-ui.md`, `klipper-extras.md`, `network-cloud.md`, `system-boot.md`, `camera-ai.md`, `QUESTIONS.md` (including the spec side's 2026-10-16 answers), `STATUS.md`, `LOG.md`; network-cloud.md appendix A; `os/README.md`; `os/system/openk2` and `openk2.init` (to avoid overlapping duties); k2ctl's own Go code for style (`internal/moonraker/client.go`); Moonraker docs (external API: extensions/agents, `server.connection.identify`, JSON-RPC notifications); upstream Klipper documentation as publicly known (API_Server.md, G-Codes.md for `TURN_OFF_HEATERS`, Command_Templates.md for `rename_existing` and `action_call_remote_method`; not re-fetched this session); hostap wpa_supplicant control interface protocol (unix datagram socket, text commands); IEEE 802.11i PBKDF2 test vector; RFC 8018 (PBKDF2); RFC 6455 via gorilla/websocket; OpenWrt UCI `system.ntp`; Go standard library docs |
| 2026-10-17 | Implementation agent for sworrl (os/core + os/screen, heat and unclog) | `docs/cleanroom/STATUS.md` (change request "heat and unclog"), `core-ui.md`, `klipper-extras.md` (macro table), `QUESTIONS.md`; `os/core` and `os/screen` themselves; upstream Klipper G-Codes documentation as publicly known (`M104`, `M83`, `SAVE_GCODE_STATE`/`RESTORE_GCODE_STATE`, `FORCE_MOVE`, `SET_STEPPER_ENABLE`, `min_extrude_temp`); Go standard library and LVGL 9.2 docs |
| 2026-10-16 | Implementation agent for sworrl (os/core, light idle-off) | `docs/cleanroom/STATUS.md` (change request "idle power-down"), `QUESTIONS.md`; `os/core` itself; Go standard library docs |

I read only docs/cleanroom/, os/ and public sources. I did not read Creality binaries,
disassembly, re/, or the spec side's scratch material.

Not read: `docs/printer-api.md` (referenced as [api.md] in network-cloud.md for device-socket
set payloads and fan behavior). Those shapes are an open question instead (QUESTIONS.md).
