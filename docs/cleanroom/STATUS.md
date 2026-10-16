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
