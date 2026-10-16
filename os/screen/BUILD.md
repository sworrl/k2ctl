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
