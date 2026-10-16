# k2core safety duties

Every row of core-ui.md section 11 ("Safety-relevant duties"), who covers it once the stock
daemons are stopped, and how it is tested. "Unit" and "integration" name tests in this folder
(`go test ./...`). "Printer" means a check the spec side must run on the K2 before `switch`.

| Stock duty | Covered by | How k2core does it | Test |
|---|---|---|---|
| Heater runaway and heating-gain checks | Klipper `verify_heater` | nothing to do | Printer: unchanged config |
| Hotend fan while hot | Klipper `heater_fan` | nothing to do | Printer: unchanged config |
| Chamber fan by temperature | Klipper `temperature_fan chamber_fan` | stock mode sends `SET_CHAMBER_FAN` in the `heat` step like master-server. Macro mode leaves it to `START_PRINT`, which turns the chamber fan on (17.3) | Printer: chamber fan target during a macro-mode job |
| Heaters off after stop | k2core | `TURN_OFF_HEATERS` 60 s (`safety.heaters_off_after_cancel_s`) after `print_stats` goes to `cancelled` or `error`, if no print restarted and a target is still above 0. Replaces the stock `breakheater` 3 min after cancel, using the upstream command instead of an unspecified endpoint. Also sent immediately when a print prep fails or is aborted | Unit `safety.TestHeatersOffAfterCancel`, `TestNoCancelActionOnStartup`. Integration `TestPrintStartBlockedAndFailure` (heaters off after a conflict and after a gcode error). Printer: cancel a job from Fluidd, watch targets drop |
| Idle heater timeout | k2core only. Confirmed (QUESTIONS.md C14): Klipper's `idle_timeout` is 99999999 s (gcode `TURN_OFF_HEATERS` + `M84`), so it never fires. k2core's idle heater-off is the only one on the printer; keep `safety.idle_heater_timeout_min` above 0 | `TURN_OFF_HEATERS` after 30 min (`safety.idle_heater_timeout_min`) with a target above 0, no print, no prep, and no target change. Fault 9004 | Unit `safety.TestIdleTimeout`. Printer: set bed 50 C with a 1 min timeout in core.json |
| Heaters while paused (new) | k2core | `TURN_OFF_HEATERS` after 60 min paused (`safety.paused_heater_timeout_min`). Fault 9004 tells the user to reheat before resuming. Whether Creality's `RESUME` (`RESUME_BASE` then `RESUME_EXTERNAL_PROCESS`) reheats is still open (C17) | Unit `safety.TestPausedTimeout` |
| Nozzle filament runout | Klipper `filament_switch_sensor` (`pause_on_runout`) | k2core does not pause (Klipper does). It reports fault 9002 only for a confirmed runout: the sensor goes empty while printing mid-file (`virtual_sdcard.progress` < 0.995 and not within 4 KiB of the file end, so not during `END_PRINT`'s cut and retract), k2core is not running a load or unload, and Klipper pauses within 60 s. Fixed after a false 9002 during `END_PRINT` on the first print | Unit `safety.TestShutdownRunoutPowerLoss`, `TestNoFalseRunout`. Printer: pull filament on a test print |
| CFS errors (jams, empty slot, RFID) | Klipper `box` module pauses | k2core parses `!! {"code":"keyNNN"...}` lines, records 2000+NNN with a readable message, sends `k2core:fault`, beeps. If a fault of severity error happens while printing and the print is still `printing` after 10 s, it records 9006 and, for keys listed in `faults.pause_if_not_paused`, pauses | Unit `faults.TestParseLine`, `TestTable`. Integration `TestFaultFromKlipper`. Printer: test plan step 9 in klipper-extras.md |
| Fault display and acknowledgement | k2core | fault history in `/mnt/UDISK/openk2/state/faults.json` (200 records), `k2core_fault_list`, `k2core_fault_clear` (optional `MOTOR_CLEAR_ERR_WARN_CODE NUM=0 DATA=5` when idle). k2screen shows `k2core:fault` | Unit `faults.TestStore`. Integration `TestFaultFromKlipper` |
| Klipper shutdown or error | k2core (stock master logged it) | fault 9001 with Klipper's `state_message` once per transition. Klipper already turned heaters off | Unit `safety.TestShutdownRunoutPowerLoss`. Integration `TestFaultFromKlipper` |
| Power-loss resume | k2core: prompt yes, resume no | `print_stats.power_loss` pending gives fault 9007 and `power_loss.pending` in status. `k2core_power_loss discard` clears it (`pause_resume/cancel_continue_print`). Resume is refused with "Power-loss resume is not supported. The print must be restarted." until `safety.power_loss_resume` is turned on after verification. A new print start is refused while a resume is pending unless `discard_power_loss` is passed | Unit `safety.TestShutdownRunoutPowerLoss`. Printer: cut power mid-print, check the field and the discard |
| Pre-print homing and Z reference | k2core plus `START_PRINT` | Macro mode: k2core blocks any file that moves before `START_PRINT` or `G28`, or whose `START_PRINT` lacks temps, so the stock macro's `G28`, `NEXT_HOMEZ_NACCU`, `G28 Z` always run. Stock mode: k2core sends `G28 X Y`, `G28 Z`, then `NEXT_HOMEZ_NACCU` + `G28 Z` (accurate home). master-server's `ZDOWN` / `SET_POSITION Z=270` / `SAFE_MOVE_Z` part is left out: `ZDOWN` doesn't exist on this printer (QUESTIONS.md D5) and `SET_POSITION` alone would fake the Z position. Observed Moonraker jobs that fail this check are paused before the first layer | Unit `prep.TestBlocked` ("no home", "no temps"), `gcodefile.TestMoveBeforeHome`. Integration `TestObservedMoonrakerJob`. Printer: macro-mode job after a power-on, check first-layer height |
| Gcode compatibility check | k2core | printer model, nozzle diameter, max Z 270 mm, bed, nozzle and chamber temperature limits, tools versus CFS slots, material types | Unit `prep.TestBlocked`, `TestNoCFSMultiTool` |
| CFS enable, slot map, conflict check | k2core | `BOX_ENABLE_CFS_PRINT`, `BOX_MODIFY_TN`, endpoint `filament_conflict_check` (any true flag stops the start) | Unit `prep.TestMacroPlanWithMap`, `TestRunnerConflictStops`. Integration `TestPrintStart`, `TestPrintStartBlockedAndFailure` |
| Bed stabilize wait, nozzle clean | `START_PRINT` (macro mode) or k2core (stock mode `nozzle_clean`) | bed-stabilize wait is not implemented (off on this unit per core-ui.md 9.3) | Unit `prep.TestStockPlanAndSkip` |
| AI checks and pause on detection | not k2core | k2cam / k2eye (camera-ai.md). Not covered after `switch` until they ship | none here |
| Self-test / first-run wizard | not k2core | k2screen | none here |
| Door or lid sensing | n/a | not present on this unit | |
| Material guard | Klipper `material_guard.cfg` | unchanged; k2core's material check runs before it | Unit `prep.TestBlocked` ("material") |
| Daemon supervision | procd | `/etc/init.d/openk2` respawn (system/). k2core reconnects to Moonraker forever (1 s to 30 s backoff); registration failure never drops the connection | Integration `TestHookAndReconnect`, `TestNoRemoteMethodRegistration` |
| Device socket dangerous commands (network-cloud.md S1, S2, S4, S6, S7) | k2core devsock | on by default, LAN only. Never serves key/cert files, never mints tokens, refuses gcode, config writes, restarts, resets, upgrades. Pause and cancel need a confirm on the screen. Temperatures above the limits are refused | Unit `devsock.TestHTTP`, `TestWebSocket`, `TestAllowedRemote`, `TestBoxsInfo` (no serial sent) |
| CFS load and unload (moves the toolhead and heats) | k2core | only when not printing or paused and nothing else running; each stock step awaited up to 300 s; any error stops the run, sends `TURN_OFF_HEATERS`, fault 9008; `cancel` action; print starts refused meanwhile | Integration `TestCFSLoadUnload` (order, empty slot refused, failure path, refused while printing). Printer: supervised load and unload of one slot |
| Reboot or update during a print | k2core | `k2core_system_reboot` and `k2core_system_update` refuse while printing, paused or in prep, and need `confirm: true`. Local update is off by default | Code review, `sysinfo.TestCheckUpdatePath` |

## If Moonraker is down

k2core stays up and keeps the safety duties running on Klipper's own API socket: state from
`objects/query` every 5 s, heaters-off and pause through `gcode/script`. It logs
`MOONRAKER DOWN` once a minute. Lost meanwhile: Klipper fault lines (they reach k2core through
Moonraker's gcode output), events to the screen, and print starts. Test: integration
`TestSafetyWhileMoonrakerDown` (idle heater-off sent through the Klipper socket with Moonraker
gone). A Moonraker without `register_remote_method` (the stock K2 one) is not an error:
`TestNoRemoteMethodRegistration`.

## If k2core dies

Klipper keeps printing. Heater, runout and CFS protection stay in Klipper. Lost until procd
restarts k2core: fault events, idle and post-cancel heater timeouts, the screen's k2core status.
On restart k2core resubscribes and does not second-guess a job that is already printing. A
post-cancel timer that was running is lost, but the idle timeout (30 min) then applies.
