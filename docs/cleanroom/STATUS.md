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
