# Building k2screen

Written 2026-10-16, updated the same day for the effects, page flipping, model views and camera.

## Requirements

- zig 0.13.0 at `~/.local/opt/zig/zig` (from https://ziglang.org/download/0.13.0/). Override with
  `make ZIG=/path/to/zig`.
- git (fetches LVGL and cJSON), make, a host C compiler for the desktop build, python3 for the
  screenshot tools. No cmake.

## Targets

```
make deps     # LVGL v9.2.2 and cJSON v1.7.18 into third_party/ (pinned tags)
make          # build/arm/k2screen: static, stripped, arm-linux-musleabihf, -mcpu=cortex_a7
make sim      # build/sim/k2screen-sim: desktop build, panel in memory, PNG output
make shots    # sim + sample files + fake printer -> shots/*.png
              # (tools/run_shots.py: the full walk, --case sleep (idle power-down checks, no
              # PNGs), then --case done against fake_printer.py --done)
make clean
```

The first build compiles all of LVGL (a few minutes, use `make -j`). `src/lv_conf.h` is the LVGL
config: 32-bit color, libc malloc, Montserrat 12 to 40, lodepng, TJpgDec, QR code, a 48 px shadow
cache and 5 ms timers (frames are paced by the vsync wait). The ARM build is -O2 so clang
vectorizes LVGL's blend loops for NEON.

LVGL's NEON assembly (`src/draw/sw/blend/neon/lv_blend_neon.S`) uses GNU-assembler features
(`.altmacro` token pasting, `.qn`/`.dn` register aliases) that zig's clang assembler rejects, so it
is off by default. To use it: install a GNU ARM assembler and run
`make GNU_AS=arm-linux-gnueabihf-as` (or `arm-none-eabi-as`). The Makefile preprocesses the file
with zig, assembles it with that assembler, links it in and defines `K2_NEON_ASM`, which turns on
`LV_USE_DRAW_SW_ASM = LV_DRAW_SW_ASM_NEON` in `src/lv_conf.h`. Not tried here (no GNU ARM
assembler on this Mac).

Desktop runs:

```
build/sim/k2screen-sim --bench [s]        # offline bench, emulated 60 Hz vsync
build/sim/k2screen-sim --bench 5 --novsync   # headroom: no vsync pacing
build/sim/k2screen-sim --moonraker H:P --k2ctl H:P --camera H:P --shots DIR
K2SCREEN_AREAS=1 ...                      # print every frame's dirty areas (finding redraws)
```

Built 2026-10-16 on macOS (Intel) with zig 0.13.0: `build/arm/k2screen` is 936,664 bytes
(-O2, idle power-down build), `ELF 32-bit LSB executable, ARM, EABI5, statically linked,
stripped`. No compiler warnings in `src/`. The build before the idle power-down was 935,272 bytes;
the first version (-Os, no effects) was 808,712 bytes.

## Layout

```
src/app.h        shared types: settings, printer state, queues, helpers
src/main.c       printer entry point (fbdev loop)
src/sim_main.c   desktop entry point and the screenshot script
src/boot.c       start-up shared by both
src/hal.c        LVGL display (DIRECT mode) + touch, dirty-area rotation (NEON), page flip
src/hal_fbdev.c  /dev/fb0 (two pages, FBIOPAN_DISPLAY, FBIO_WAITFORVSYNC) and evdev
src/hal_sim.c    in-memory 480x1600 panel, emulated vsync, PNG writer
src/fx.c         effects: levels, ambient frame clock, particles, stripe, ring, rolls, sweep,
                 transitions, ripples, shine, FPS/CPU stats, auto-drop, overlay
src/bench.c      --bench (with the stall log)
src/prof.c       stall marks for the bench
src/camera.c     k2cam screen feed client (K2SF stream, single frames), JPEG snapshot fallback
src/gcodehead.c  thumbnail and slicer data from a gcode's own header and config block
src/net.c        HTTP/1.1 and websocket (RFC 6455) clients
src/moon.c       Moonraker JSON-RPC client and status subscription
src/k2ctl.c      k2ctl client: status poll, jobs, estimate, fans, light, PNG thumbnails
src/k2core.c     k2core agent calls and events (os/core/API.md)
src/toolpath.c   streaming gcode parser and the iso/top line rasterizer
src/model.c      the model area: live toolpath, orbiting model, camera
src/ui.c         shell: status bar, nav, toasts, dialogs
src/layout.c     the layout table
src/theme.c      widget styles
src/scr_*.c      one file per screen
src/dialogs.c    number/text entry, CFS profile picker
tools/           sample gcode generator, fake Moonraker + k2ctl + k2cam feed (K2SF), run_shots.py
shots/           screenshots from make shots
```

## Heat & unclog (change request "heat and unclog", 2026-10-17)

`src/scr_nozzle.c` (new screen, `SCR_NOZZLE`, no nav button: `SCR_NAV_COUNT` is the nav bar),
`k2core.c` (`k2core_status.unclog` into `printer_t.uc_*`, `k2core_unclog()`), the status bar's
"Nozzle hot" chip and the prompt wake in `ui.c`, the home quick button "Unclog" (in place of
Fans, which stays in the nav bar), a "Heat & unclog" button on Move, layout rows `nozzle.*`.
`tools/fake_printer.py --idle` simulates the nozzle (heats ~12 C/s, cools 3 C/s, 8 with the
fan), homing, jogs and the routines with their prompts; `k2screen-sim --case unclog [--extra]`
drives it (5 checks, 0 problems). Built 2026-10-17: `build/arm/k2screen` 1,126,224 bytes, no
warnings in `src/`; the walk, `--case sleep` (16/16) and `--case done` still pass. Built, not
yet tested on the printer.

## Heat & unclog fix, slipping, Unlock head, hand guide (2026-10-18)

After the first use on the printer (STATUS.md 2026-10-18: the owner's taps never reached
k2core). Changed: `scr_nozzle.c` (jogs greyed from the live temperature, not k2core's stale
`can_extrude`; every greyed button gated with `btn_gate` so a tap says why; errors in the
extruder card's note; Unlock head, Hand guide; the routine panel's step animation and the
slipping offer), `k2core.c` (one log line per unclog call, `k2core_unclog_cb`, `op.slipping` /
`op.offer` / `unlock_warn_c`, `k2core_seen` only cleared for "no agent" or no link), `moon.c`
(45 s timeout for `server.extensions.request`, `moon_sweep`), `hal_fbdev.c` (a whole tap
between two touch reads is kept), `theme.c` (`btn_gate`), `ui.c` (`ui_toast_quiet`, toast
pointer cleared when the toast is deleted), `scr_move.c` (Unlock head in place of Motors off),
`fx.c` (a coin animation no longer outlives its ring: it crashed the walk on the rotation
rebuild, seen before this change too), new `uca.c` (drawn step animations) and `guide.c` (the
hand-clearing guide). `tools/fake_printer.py`: `fake_calls`, `fake_set` (slip, fail_next,
hang_next, filament), Unlock head, `--real-k2core` (Moonraker-style relay to a real k2core).

Tests: `--case unclog` 44 checks (every button tapped, the call checked at the fake k2core),
`--case guide` 17 checks, both 0 problems; `--case guide` also against the real k2core through
`--real-k2core` (17/17); the walk, `--case sleep` and `--case done` 0 problems. Built
2026-10-18: `build/arm/k2screen` 1,151,464 bytes, no warnings in `src/`. Built, not yet tested
on the printer.

## CFS print start: empty-toolhead pause, start and stop through k2core (2026-10-18)

`k2core.c`: `k2core_print_start` goes to k2core whenever Moonraker is up and `use_k2core` is
on, also before k2core's first status answer; it falls back to `printer.print.start` only when
Moonraker says there is no k2core agent (before, a start in the first seconds, or after a slow
status reply, went straight to `printer.print.start` and skipped k2core's CFS map and load).
`k2core_print_cancel` (Stop on home: a prep or the print), `k2core_print_load_resume`,
`empty_head` and `cfs_op.offer` parsed. `scr_home.c`: with `empty_head` active and the print
paused, the play button reads "Load T1A / and resume" and calls `k2core_print_load_resume`
("Loading T1A" while it runs). The fault dialog of fault 9010 has "Load T1A and resume" in
place of Clear. `tools/fake_printer.py --emptyhead`, `k2screen-sim --case emptyhead` (also in
`tools/run_shots.py`).

Tests: `--case emptyhead` 5 checks, 0 problems (home label, the tap calls
`k2core_print_load_resume {"slot":"T1A","clear_error":true}`, the offer goes after the resume,
Stop calls `k2core_print_cancel`, a start before `k2core_seen` calls `k2core_print_start`); the
walk, `--case sleep`, `--case done`, `--case unclog`, `--case guide` 0 problems (`--case sleep`
"a finished print wakes the panel" and `--case unclog` pull-out failed once each under load and
passed on the rerun: timing, unrelated). Built 2026-10-18: `build/arm/k2screen` 1,154,392
bytes, no warnings in `src/`. Built, not yet tested on the printer.

## Note on LVGL's lodepng

LVGL 9.2 patches its bundled lodepng: `lodepng_decode32()` returns an `lv_draw_buf_t *` (RGBA
bytes in `->data`), not a plain buffer. `png_to_dsc()` in `src/k2ctl.c` handles that. The encoder
is unchanged.

## Sources used

Clean-room: this was built only from the repo docs and public sources listed here.

Repo docs:

- `os/README.md`, `os/core/API.md` (k2core's API, added by the core builder while this was
  being written)
- `docs/cleanroom/core-ui.md`, `docs/cleanroom/README.md`, `docs/cleanroom/LOG.md`,
  `docs/cleanroom/QUESTIONS.md`
- `os/media/README.md` (k2cam's endpoints and the "Screen feed" section: K2SF stream framing)
- k2ctl's own code, for the features ported and the API payloads (`web/src/gcode.worker.ts` for the
  gcode header formats): `web/src/components/ModelCard.tsx`,
  `FlatView.tsx`, `JobCard.tsx`, `LibraryCard.tsx`, `web/src/api.ts`, `web/src/styles.css`,
  `internal/api/server.go`, `internal/api/fans.go`, `internal/jobs/jobs.go`,
  `internal/state/state.go`, `cmd/k2ctl/main.go` (flags only)

Public sources:

- LVGL v9.2.2, https://github.com/lvgl/lvgl (MIT) and its docs
- cJSON v1.7.18, https://github.com/DaveGamble/cJSON (MIT)
- Moonraker docs, https://moonraker.readthedocs.io: websocket JSON-RPC, `server.connection.identify`,
  `printer.objects.subscribe`, `notify_status_update`, file API and Range downloads,
  `server.files.metadata`, agent events (`notify_agent_event`), `server.extensions.request`
- Klipper status reference (`print_stats`, `virtual_sdcard`, `motion_report`, `toolhead`,
  `gcode_move`): https://www.klipper3d.org/Status_Reference.html
- Linux `linux/fb.h` and `linux/input.h` (fbdev incl. `FBIOPAN_DISPLAY` and `FBIO_WAITFORVSYNC`,
  evdev), `setpriority(2)`
- ARM NEON intrinsics (`arm_neon.h`, ARM's public intrinsics reference)
- TJpgDec (ChaN, bundled in LVGL), lodepng (bundled in LVGL)
- RFC 6455 (WebSocket), RFC 7230/7233 (HTTP/1.1, Range)
- zig 0.13.0, https://ziglang.org

Not read: Creality binaries, `re/`, `docs/touchscreen-ui.md`, anything under `/private/tmp`, the
printer itself (no SSH, no Moonraker queries to the real printer). My row is in
`docs/cleanroom/LOG.md`; open questions are under "From the screen builder" in
`docs/cleanroom/QUESTIONS.md`.
