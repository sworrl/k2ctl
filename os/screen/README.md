# k2screen

Free touchscreen app for the Creality K2's 480x800 panel. It replaces `display-server`. C, LVGL 9,
Linux framebuffer and evdev touch, one static ARMv7 binary (about 900 KB).

It talks to Moonraker over its websocket (status, files, gcode, k2core's agent methods) and to
k2ctl over HTTP on localhost (CFS bays, fans, light, costs, k2ctl settings). Nothing else: no
Creality IPC, no shared memory, no cloud.

> **Running on the printer since 2026-10-16** (rotation 90 upright, touch fine), including the
> first full print on openk2. Bench round 3 on the printer with full effects: every phase 50 to 58
> FPS, 16 to 44 % of one core, worst second 37.5 (everything at once, governor shed 1), no stalls.
> A real framebuffer grab is in `../../docs/screenshots/openk2/`.

![home](shots/home.png)

## Screens

| Screen | What it does | Talks to |
|---|---|---|
| Home | status bar, job card (glowing progress ring with the cost so far under the percent, time left, layer, speed), nozzle/bed/chamber temps (numbers roll), quick buttons (pause/resume, stop, light, unclog, move, files), the model area (Info, Live, Model, Cam, Lapse) | Moonraker, k2ctl `GET /api/jobs`, k2cam `/timelapse/*` |
| Model area: Live | the job's gcode as a toolpath, iso or top view. Finished moves in the filament colors, the rest as a faint ghost. New moves go on bright and fade into their color as the print grows; the printhead is a pulsing marker at `motion_report.live_position`. A scan line uncovers the model when a file loads | Moonraker file API, `print_stats`, `virtual_sdcard`, `motion_report` |
| Model area: Model | the whole toolpath, turning slowly (auto-orbit) or dragged left/right by hand | same |
| Model area: Camera | the printer camera from k2cam (see "Camera") | k2cam on 127.0.0.1:8000 |
| Files | gcode files newest first, slicer thumbnails, time and weight, cost estimate from k2ctl, Preview and Print (with a confirm that shows the estimate) | Moonraker, k2ctl `POST /api/costs/estimate` |
| Temps | nozzle and bed targets (step buttons, tap the target to type one), presets, cool down | Moonraker (`M104`, `M140`) |
| Move | home all, home XY, jog with 0.1/1/10/50 mm steps, Heat & unclog, Unlock head (confirm first, warns when the nozzle is hot; `k2core_unclog_unlock`, plain `M84` without k2core), emergency stop | Moonraker, k2core |
| Heat & unclog (no nav button: from the home quick button "Unclog", from Move, and the status bar's "Nozzle hot" chip) | big live nozzle temperature and target (tap to type one) with a heating bar, the idle-off countdown, the toolhead filament sensor, Off always there; material chips that heat in one tap (k2core's `unclog.materials`); Extrude/Retract with 5/10/25/50/100 mm and Slow 1/Normal 3/Fast 6 mm/s, greyed while cold, Stop while anything moves; Purge chute, Unlock head, Access (front), Home (when not homed); routines Pull out, Purge, Cold pull, Cut, Cool down in a panel with a small animation of the step, the step, progress, the prompt and its buttons, Cancel always; Hand guide. A greyed button still takes a tap and says why (toast and the extruder card's note); a failed or unanswered k2core call shows its error the same way. Pull out that slips (the sensor never clears) says "Extruder slipping" and offers Unlock head and the Hand guide. Paused: heat, jogs and the purge chute only. Printing: read only. Leaving with the nozzle hot puts "Nozzle hot, 210°" in the status bar; a routine prompt wakes a dark panel | k2core `k2core_unclog_*`, `k2core_status.unclog` |
| CFS | the toolhead card (what is loaded and from where, the toolhead's filament switch, whether prints feed from the CFS or the spool holder, load/unload progress with Stop), the spool holder's guided load and unload (below), every bay with color, type, percent left, which one feeds. Tap a bay to load it, unload the toolhead, set its filament profile, re-read its tag or clear its error | Moonraker (`filament_switch_sensor`, `box`, `filament_rack`); k2ctl `/api/status`, `/api/profiles`, `/api/cfs/{box}/{slot}/material`; k2core `k2core_cfs_action`, `k2core_status.cfs_op` |
| Fans | part, aux, chamber exhaust sliders, off/100 % buttons, light, recommended fans for the loaded filament | k2ctl `/api/fans`, `/api/fans/recommended`, `/api/light` |
| Costs | every past print with filament and electricity cost, totals, failed prints, per-job detail with the materials | k2ctl `GET /api/jobs`, `/api/jobs/{id}/thumb` |
| k2ctl | k2ctl's address with a QR code for a phone, its HTTPS name, whether it's up and its version, and k2ctl's own settings (below) | k2ctl |
| Settings | rotation, brightness, screen-off time, touch fixes, k2ctl HTTPS name, and "Back to the stock screen" (`openk2 revert`, with a confirm, refused while printing) | local file |

Tap the model area (or the Live/Model/Cam tabs) to switch views, swipe left/right on Live and
Camera. Settings can cycle the views on a timer.

### Finish screen

`src/finish.c`. When print_stats goes from printing to complete while the screen is watching,
the whole panel celebrates: confetti in the spectrum colours drifts and sways down, a green ring
with a check pops in, then "Print finished", the file, its duration and cost, and where it fed
from. The one useful button is right there: a job that fed from the spool holder gets "Unload
the spool holder" (opens the Filament page's unload guide) and "Later"; a CFS job gets "Done".
A tap anywhere or 25 s closes it. It never opens for a job that was already finished when the
screen started, and it wakes a blanked panel. Shot: `finish.png`.

### Hand-clearing guide (heat and unclog)

For a filament Pull out cannot move (`src/guide.c`, pictures in `src/uca.c`). Eleven steps, each
with a drawn animation (LVGL shapes and one animation, no image or video files), Back/Next, the
live nozzle temperature at the top and the buttons the step needs: heat to the material
temperature (Heat, Nozzle off), unlock the head (Unlock head), bring the head to the front,
pull the filament up from the top while the extruder backs out (Retract 10 mm, It came out),
let it cool (Nozzle off, Cool down; Next waits until the nozzle is under 50 °C), open the
toolhead cover, free the extruder, clear the gears, put it back together, home (Home), purge at
the chute (Purge, Nozzle off). The wording is generic: no part numbers or screw counts that
were not verified. Opened from the unclog screen's Hand guide button, and offered by the
routine panel when Pull out reports the extruder slipping (opens at Unlock the head).

The animations stop while the panel is dark, at the basic effects level and while the effects
governor sheds everything but the essentials; the picture then holds a still pose. The routine
panels (Pull out, Cold pull, Purge, Cool down) use the same pictures for the current step:
heating, cooling, filament going in or out, a hand pulling, the gears turning without the
filament moving.

### Spool holder guides

`src/wizard.c`. "Load spool holder" on the CFS page (or tapping the holder's tile) opens a
step-by-step guide with a small animated picture of the printer's back: the CFS on top, the
inlet on the hub, the tube down to the toolhead, the spool on its holder. Next only lights when
the printer confirms the step, so the guide cannot be run ahead of the machine:

1. Before you start: the printer must be idle, and if CFS filament is in the toolhead (a bay is
   feeding, or the box module says so) the step offers "Unload it to the CFS" (k2core `unload`,
   `BOX_QUIT_MATERIAL`) and waits for it.
2. Hang the spool (the spool turns in the picture).
3. Push the filament in: a bead travels spool → inlet → hub → toolhead until the toolhead's
   switch (`filament_switch_sensor filament_sensor`) reads filament; after 20 s "Next anyway".
   The switch sits behind the extruder gears, so a hand-fed end that stops at the gears is not
   seen yet: the step offers "Heat the nozzle" (M104 to a temperature for the holder's type)
   and then "Pull 20 mm in with the extruder" (a slow relative `G1 E20 F240`) until it is. The
   heat is turned off again when the guide closes unless a load ran.
4. Tell the printer what it is: opens the profile picker for the holder (k2ctl box type 1), which
   k2core turns into `FILAMENT_RACK_MODIFY` with the generic code for the type when the profile
   has no Creality id; the holder's material sets the loading temperature.
5. Load it: "Start loading" runs k2core's `load` for box 0 (`LOAD_MATERIAL`: heat, purge). The
   status line shows the step and nozzle temperature from `k2core_status.cfs_op`, Stop cancels,
   the nozzle glows and a strand grows in the picture. Next lights on `stage: done`; a failure
   shows the error and "Try again".
6. Ready to print: explains that k2core switches CFS printing off for a TPU job by itself, with
   a button to switch to "spool holder only" (`BOX_ENABLE_CFS_PRINT ENABLE=0`) for every print.

"Unload spool holder" is the other half: release (k2core `unload` for box 0, `QUIT_MATERIAL`:
heat, cut, back the end out), pull it out by hand (waits for the switch to clear), switch CFS
printing back on. A successful load also plays `sound.load_tune` (os/core/API.md).

Shots: `cfs.png`, `load-guide-1-intro.png` … `load-guide-6-done.png`, `unload-guide-3-pull.png`
(the desktop walk drives the steps through `ui_guide_step` / `ui_guide_act` against the fake
printer's 6 s load).

Screenshots of every screen are in [`shots/`](shots/): `home.png`, `home-model-view.png`,
`home-camera-view.png`, `home-portrait.png`, `home-top-view.png`, `files.png`,
`files-creality-print.png` and the rest. `panel-raw-rot90.png` is what actually lands in
`/dev/fb0` with the default rotation. From the finished-job run: `home-complete.png` (full ring at
100 %, fault in the status bar), `fault-dialog.png`, `fault-cleared.png`, `sigcont-repaint.png` and
`home-new-print.png` (the old job's fault no longer shown).

![model view](shots/home-model-view.png)

## Performance

The K2 has two Cortex-A7 cores shared with Klipper, whose host process is timing-critical. The rules
k2screen follows:

- **Only dirty areas are drawn and copied.** LVGL renders in DIRECT mode into one full-size buffer;
  at the end of a frame only the changed areas are rotated (NEON 4x4 transposes for 90/270) into the
  hidden half of the 480x1600 virtual framebuffer, which is then panned in (`FBIOPAN_DISPLAY`) and
  `FBIO_WAITFORVSYNC` waits for the flip. The hidden page is two frames old, so last frame's areas
  are copied too. If the driver has no `FBIO_WAITFORVSYNC`, k2screen waits for the next tick of a
  60 Hz grid itself, so it can never run faster than 60 FPS.
- **The vsync wait paces everything.** LVGL's timers tick every 5 ms, so a frame is ready the moment
  the previous flip returns; animations are time based.
- **NEON:** the rotation is hand-written NEON (checked against the plain version at start-up; it
  falls back if they disagree). LVGL's own NEON blend assembly is written for the GNU assembler,
  which zig's clang assembler can't read, so the default build compiles LVGL's C blend code at -O2
  and lets clang vectorize it for the A7's NEON. With a GNU ARM assembler installed,
  `make GNU_AS=arm-linux-gnueabihf-as` builds LVGL's assembly in and switches
  `LV_USE_DRAW_SW_ASM` to NEON. Worth comparing with `--bench` once someone has that assembler.
- **Nothing redraws when nothing changes.** Every per-tick update compares before it touches a
  widget, and the ambient effects (below) stop after a while. An untouched screen costs about 0.5 %
  of one core.
- **Priorities:** k2screen runs at nice 5. Gcode parsing, full toolpath redraws, orbit frames,
  thumbnails and the camera fetch run in threads at nice 10.
- **Screen changes swap the content at once** (one page render, the same as with no effect) and a
  thin cyan band sweeps across the content area in the direction of travel (200 ms; a soft 28 px
  gradient band in full, a 6 px line in lite, nothing in basic). Each sweep frame redraws only the
  band's strip. Status bar and navigation stay put. (The first version slid whole pages; on the
  K2 that was ~15 ms and 373k px a frame, too much.)
- **The live toolpath is drawn incrementally:** the image keeps the finished part, each frame only
  paints the newest moves and redraws up to ten small boxes around them. The full redraw (about
  0.6 s of CPU on the K2 for 163k moves) happens only on load, iso/top switch or size change, not
  on every layer.
- **The orbit view throttles itself:** each orbit frame is drawn on a worker from at most 40k moves
  (20k in lite), at most 15 frames a second, and the next frame waits 2.5x as long as the last
  one took, so the worker stays under about 30 % of a core whatever the file size. The rest of the
  UI keeps its 60.
- **The camera image only redraws when a new frame arrives** (once a second in key mode).
- **Load governor:** every 250 ms k2screen checks the frame rate while effects are animating
  (transitions included). Two windows in a row under 45 FPS switch off the most expensive extras
  at once (particles, ring orbit, card shine, trail glow, marker pulse, auto-orbit), and two more
  switch off the rest except the essentials (stripe sweep, number rolls, ripples, slides). Five
  calm seconds bring them back one step at a time, and a second with nothing animating clears it at
  once (so an idle screen never sheds). Only if that still isn't enough for 3 s does the effects
  level drop. **Nothing ever rebuilds the screen:** everything is built once and a level change
  (automatic or from Settings) only shows or hides the effect objects. The overlay shows
  `shed1`/`shed2` while active.
- **Cheap glow:** the printhead pulse changes the glow's brightness, not its size, so LVGL's shadow
  cache keeps it; the ring's orbit dashes turn at 20 steps a second.

## Effects

Settings, Effects: **full**, **lite** or **basic**, like the dashboard's effects tier.

| | full | lite | basic |
|---|---|---|---|
| Particle field behind the cards (cards slightly see-through) | yes | | |
| Spectrum stripe under the status bar sweeps while printing | yes | yes | |
| Progress ring: gradient arc, glow, turning orbit dashes, head dot | yes | arc + glow | arc |
| Printhead marker pulses | yes | yes | |
| Numbers roll to new values | yes | yes | |
| Screen change | instant swap + 28 px cyan sweep, 200 ms | swap + 6 px line | instant |
| Button press: ripple + glow | ripple, outline + shadow | ripple, outline | |
| Card shine sweep (job card while printing) | yes | | |
| New moves drawn bright then fading; scan-line reveal on load | yes | trail only | |
| Model view auto-orbit | yes | yes | drag only |

**Ambient effects run for `ambient_s` seconds (default 60) after a touch or a print state change,
then the screen goes still** (particles, stripe sweep, ring orbit, marker pulse, auto-orbit stop;
the toolpath and numbers still update with the print, in plain steps). `ambient_s = 0` keeps them
running.

**Auto-drop:** see the load governor under Performance. A level drop isn't saved; the next start
uses the setting again. Settings shows the level actually running.

**FPS/CPU overlay:** Settings, "FPS / CPU overlay" shows frames per second, k2screen's CPU use (all
threads, percent of one core) and the effects level, bottom left.

## Camera

From k2cam's screen feed (os/media/README.md, "Screen feed"), 127.0.0.1:8000:

1. `GET /screen/stream?w=<w>&h=<h>&fps=15&mode=key|smooth`. Each frame is a 16-byte little-endian
   header (`K2SF`, u16 width, u16 height, u32 payload length, u32 sequence) and then w*h*4 BGRA
   bytes. k2screen checks the magic, size and length of every header; on a bad one it slides
   forward byte by byte until the next `K2SF` (and reconnects after 64 MB of nothing usable).
   Sequence gaps are counted as skipped frames.
2. `GET /screen/frame?w=<w>&h=<h>` (exactly w*h*4 BGRA) if the stream isn't there: polled once a
   second in key mode, up to 15 fps in smooth.
3. `GET /snapshot.jpg` once a second, decoded with TJpgDec, if neither is there.

Settings, "Camera picture": **1 a second (key)**, the default (k2cam decodes only keyframes, about
11 % of a core measured on the K2), or **smooth** (every frame, up to 15 fps, under k2cam's own CPU
cap; k2cam drops it back to key if it goes over). Changing it reconnects. The Camera view's bottom
line shows the mode and the frame rate actually received.

The fetch thread runs at nice 10 and only while the Camera view is on screen (k2cam stops its
decoder 5 s after the last client). Frames are copied into the view's own buffer; only the
picture's area redraws.

## Files from Creality Print

Moonraker has no metadata for Creality Print's gcode, so k2screen reads the file itself when
`server.files.metadata` fails or comes back without a thumbnail, slicer or layer height: the first
256 kB (thumbnail blocks, `; generated by`, layer count, time, height) and the last 64 kB
(`layer_height`, `filament used [g]`), the same comment formats k2ctl's `gcode.worker.ts` reads.
PNG and JPEG thumbnails are decoded; QOI ones are skipped. Long file names wrap to at most two
lines ending in "..." in the list (the size line moves down under them; every row stays 70 px) and
in the detail panel.

### Timelapse so far

The model area's fifth tab, `Lapse` (`src/lapse.c`). k2cam keeps one keyframe per layer of the
running print and serves them as `GET /timelapse/frames` (count) and
`GET /timelapse/frame/<n>.jpg?w=` (os/media/README.md, "Timelapse so far"). While a job runs a
fetch thread (nice 10) asks for the count every 4 s and pulls each new frame once as a JPEG at
the view's width, never more than one every 0.7 s (k2cam decodes each with ffmpeg and refuses
more than two a second). The JPEGs are kept, up to 400 of them (about 10 MB for a long print),
and decoded with TJpgDec for playback: with the tab open the layers play as a loop at 6 fps,
hold on the newest frame for 1.5 s, and start over. The bottom line reads "Timelapse: 23
layers so far   frame 9 / 23". An older k2cam without the endpoint says so. The frames stay
until the next print starts. The fake printer serves 24 drawn frames from `tools/samples/lapse/`
so the screenshot walk covers it (`shots/home-timelapse-view.png`).

### Time left on the job card

`src/job.c`. The ring and the percent are the slicer's M73 progress (`display_status.progress`,
time based) when the file sends it, else bytes read. The time left is the slicer's estimate
scaled by that progress and blended towards the print's own pace as it goes,
`(1-p)*((1-p)*estimate + elapsed)`, so it starts at the slicer's number and ends on the measured
one. The estimate comes with the job on Creality's Klipper (`virtual_sdcard.cur_print_data`); on
stock Klipper k2screen asks `server.files.metadata` and then reads the file's head and tail as
above. "Elapsed over bytes read" alone (the old formula) began at many hours and fell by minutes a
second: the start gcode heats the bed and dwells five minutes, and the first solid layers are slow.

### Money leaving

While a job runs, what it has cost so far (filament plus metered electricity, from k2ctl's
ledger entry for the file) sits under the percent in the ring, `$1.27`. `k2ctl.c` samples
`/api/jobs` every 10 s while printing; between samples the figure climbs at the rate of the last
two samples. Every minor unit that ticks over sends real money floating up out of the figure,
swaying and turning over once as it fades (`fx_money`): the largest coin or note of the region's
currency that the new total is a whole multiple of, so in dollars every cent is a cent, every
fifth a nickel, the 25th a quarter, and at each whole dollar a dollar bill (bigger, slower, and the
figure flinches two pixels). Yen tick by the yen, Canadian dollars by the nickel. The pictures
are photographs of the actual coins and notes, `assets/currency/<iso>/coin_<minor>_32.png` and
`note_<minor>_96.png` (see `assets/currency/README.md` for sources and licences), installed to
`/mnt/UDISK/openk2/share/currency` by the bundle (`assets/brand/k2ctl-icon-{32,64,128}.png`, the
app icon, goes to `share/brand` the same way); a denomination without a picture floats as the
currency's symbol. At the tray's pace (about 55 cents an hour) that is one coin a minute. Off at
the basic effects level, when the governor sheds, and on a dark panel; the ring clips the money
so nothing redraws outside it.

### k2ctl section

Changes k2ctl's settings through k2ctl's own API, nothing is edited behind its back:

| Setting | Endpoint |
|---|---|
| Electricity price, fallback spool price, hotend/bed/base wattage, room temperature, spool price per kg for each type | `GET /api/costs/settings`, `POST /api/costs/settings` (one field per save; k2ctl reprices every past job) |
| Chamber exhaust threshold (0 to 80 °C, 0 = off) | `POST /api/chamber {"fan_threshold": n}` |
| Fans, recommended fans | `GET/POST /api/fans`, `POST /api/fans/recommended` |
| Light | `POST /api/light {"on": bool}` |
| Filament profile per CFS bay (asks before forcing a profile k2ctl marks as not CFS-compatible) | `GET /api/profiles`, `POST /api/cfs/{box}/{slot}/material {"profile": id, "force"?}` |
| Reload the profile catalog | `POST /api/profiles/reload` |
| Version | `GET /api/version` |

**Gaps (k2ctl has no API for these, so the screen can't change them):**

- k2ctl's HTTPS name and TLS. They're command-line flags (`-tls-listen`, `-tls-cert`, `-tls-key`)
  and k2ctl doesn't report its own hostname, so the HTTPS name shown on the k2ctl screen is a
  k2screen setting (`k2ctl_https`) typed in by hand.
- k2ctl's other flags: listen port, Moonraker URL, device socket URL, profiles path, jobs path,
  poll interval.
- Currency symbol and adding a new material type to the price table. `POST /api/costs/settings`
  takes both, but the screen only edits numbers (no text keyboard flow for it yet). Use the web UI.
- Editing a profile's fields or making a new profile. Only reload exists (`/api/profiles/reload`).
- Free-form bay material (vendor, name, color list, temps without a profile). The API takes them;
  the screen only sets a whole profile.
- The web UI's effects tier and camera on/off are browser-local preferences, not k2ctl settings.

## Layout

Every placed rectangle is in one table per orientation in [`src/layout.c`](src/layout.c): name,
x, y, width, height. Change a number and rebuild. The theme (colors, fonts, buttons) is in
`src/ui.h` and `src/theme.c`, taken from k2ctl's dashboard (`web/src/styles.css`).

## Rotation

core-ui.md section 5: the panel is 480x800 portrait and the stock UI uses it rotated (landscape).
It doesn't say which way, so rotation is a setting (Settings, or `rotation` in the settings file):

| rotation | UI | |
|---|---|---|
| 90 (default) | 800x480 landscape | UI's top edge on the panel's right edge |
| 270 | 800x480 landscape | the other way round |
| 0, 180 | 480x800 portrait | uses the portrait layout table |

Touch goes through the same mapping. If touch ends up mirrored or swapped after the rotation is
right, the "Touch fixes" switches flip X, flip Y, or swap the axes.

## Moonraker and k2core

- Identifies as `{"client_name": "k2screen", "type": "display"}`, subscribes to `webhooks`,
  `print_stats`, `virtual_sdcard`, `display_status`, `toolhead`, `gcode_move`, `extruder`,
  `heater_bed`, `fan`, `temperature_sensor chamber_temp`, `temperature_fan chamber_fan` and
  `motion_report` (`live_position`, `live_velocity`). Reconnects every 2 s when the link drops and
  waits for Klippy to be ready before subscribing.
- The model view streams the file from `GET /server/files/gcodes/<file>` into the parser (the file
  is never held in memory). Moves are tagged with their byte offset, so "finished" is exactly
  `file_position` from `virtual_sdcard`. Short moves are merged into chords under a pixel long;
  big files are capped at 3 million segments (about 48 MB) and say "(trimmed)" if they hit it.
- k2core calls follow `os/core/API.md`: `server.extensions.request` with agent `k2core`. Every
  print start (Files screen, finish screen's print again) calls `k2core_print_start` while
  Moonraker is up, even before k2core's first status answer, so k2core's CFS map and
  `load_slot` always run; `printer.print.start` (same as Fluidd/Orca) only when Moonraker
  answers that there is no k2core agent, or with `use_k2core = 0`. Stop on home calls
  `k2core_print_cancel` (it stops k2core's prep too), `printer.print.cancel` without k2core. If k2core blocks a start, its problem list is shown. `k2core:state` events feed
  the prep progress in the status bar and the fault list; `k2core:fault` shows a toast. The status
  bar shows the newest active fault (red for errors, amber for warnings). Tap it for a dialog with
  the full message, when it happened (`time`), whether a print was running, how many more are
  active, and **Clear** (`k2core_fault_clear` with that fault's `id`) or **Close**. After a clear
  the next active fault shows, or none. A fault with `printing: true` from before the current print
  started (taken from `print_stats.total_duration` while it runs, or k2core's `prep.started`) is no
  longer shown once a new print starts; it stays in k2core's list. A pending power-loss resume shows
  "Power-loss resume is not supported. The print must be restarted." with a discard button, as
  API.md asks.
- Empty toolhead: when k2core paused a print because the toolhead was empty with the CFS on
  (`k2core_status.empty_head`, fault 9010), home's play button reads **Load T1A and resume**
  and the fault dialog offers the same in place of Clear. Both call `k2core_print_load_resume`
  (`{"slot": "T1A", "clear_error": true}`); k2core loads and verifies the slot, reheats and
  resumes, and the offer goes away. While it loads the button reads "Loading T1A".
- CFS bays come from k2ctl while k2ctl is up (the profile picker posts k2ctl's own box/slot ids),
  from k2core's status otherwise.

## Safety rules in the UI

- Jog buttons only for homed axes, and the Move screen is locked while printing (except E-stop).
- Z jogs never move more than 10 mm at a time.
- Temp targets are clamped to `nozzle_max` (300) and `bed_max` (110, never above the K2's 115).
- Presets are locked while printing; the step buttons aren't (tuning mid-print).
- Stop, E-stop, print start and revert all ask first.
- Revert is refused while a print is running or paused.
- Heat & unclog: every action goes through k2core, which enforces the rules (nothing while
  printing, only heat/jog/purge chute while paused, jogs refused below `min_extrude_temp`,
  positions only when homed, heater watchdog); the screen greys the same buttons first. A
  greyed button is never silent: the tap shows and logs the reason. Unlock head always asks
  first and warns when the nozzle is at or above 50 °C.
- Every k2core heat-and-unclog call logs one line (`k2screen: unclog <method> <args> -> <result
  or error>`); a call k2core never answers fails after 45 s with "k2core did not answer".

## Install and run

On the printer it lives with the rest of openk2 under `/mnt/UDISK/openk2/` and is started by the
`openk2` init script (`os/system/`).

```
k2screen [-c /mnt/UDISK/openk2/screen.conf] [--moonraker 127.0.0.1:7125] [--k2ctl 127.0.0.1:8085]
```

It touches `/tmp/load_done` once the UI is up (stops the boot animation, core-ui.md 2.6).

Settings file (`key = value`, written by the Settings screen; defaults shown):

```
moonraker = 127.0.0.1:7125
k2ctl = 127.0.0.1:8085
fb = /dev/fb0
touch = /dev/input/event0
rotation = 90
touch_swap_xy = 0
touch_invert_x = 0
touch_invert_y = 0
brightness = 80
sleep_min = 10
view_top = 0
nozzle_max = 300
bed_max = 110
use_k2core = 1
brightness_cmd = brightness.sh %d
screen_on_cmd =       # empty: brightness_cmd with `brightness`
screen_off_cmd =      # empty: brightness_cmd with 0
revert_cmd = openk2 revert
k2ctl_https =
camera = 127.0.0.1:8000
cam_mode = key        # key (1 picture a second) or smooth
fx_level = 2          # 2 full, 1 lite, 0 basic
overlay = 0
ambient_s = 60
view_cycle_s = 0      # model area cycles Live/Model/Camera every N s, 0 = off
locale = auto         # region: auto (from the time zone) or en_US, en_GB, de_DE, fr_FR, ja_JP, ...
currency = auto       # coins and notes shown: auto (k2ctl's symbol read in the region) or USD, EUR, GBP, JPY, ...
number_style = 0      # 0 as the region, 1 1,234.56  2 1.234,56  3 1 234,56  4 1'234.56  5 12,34,567.89
date_style = 0        # 0 as the region, 1 2026-10-17  2 17/10/2026  3 17.10.2026  4 10/17/2026  5 2026/10/17  6 17-10-2026  7 2026. 10. 17.
clock_style = 0       # 0 as the region, 1 14:05  2 14.05  3 14h05  4 9:05 (no leading zero). All 24-hour; there is no AM/PM
clock_seconds = 1     # status bar clock with seconds
temp_unit = 0         # 0 °C, 1 °F (targets are still sent to Klipper in °C)
length_unit = 0       # 0 mm, 1 inches
weight_unit = 0       # 0 grams, 1 ounces
assets = /mnt/UDISK/openk2/share   # currency/<iso>/*.png (the bundle's share/)
```

### Finish tune

Settings has a "Finish tune" row: "beep only", "random" (a different song each time a print
completes), or one of the long tunes k2core knows (`k2core_tunes` `complete_names`), with a
Play button. Picking one calls `k2core_sound`, which saves it into core.json and plays it when
a print completes; Play calls `k2core_beep`. The short alert tunes (start of a print, faults)
are set through `k2core_sound` (`start_tune`, `fault_tune`). The buzzer pin is also the SoC's
pwm6, so k2core plays each note as a hardware square wave (os/core/API.md, `k2core_beep`).

### Region and locale

`src/locale.c`. The region decides how numbers, money, dates and the clock are written; every
piece can be overridden in Settings. "auto" reads the printer's time zone (`/etc/localtime`,
`$TZ`, then OpenWrt's `/etc/config/system`): America/New_York is `en_US`, Europe/Berlin `de_DE`,
Asia/Tokyo `ja_JP`, and so on for 29 regions. Clocks are 24-hour in every style the world uses
(14:05, 14.05, 14h05, 9:05) and never 12-hour: that is a rule of this screen, not an omission.
Money keeps k2ctl's amounts and symbol and writes them the region's way (`1,20 €`, `¥1,234`,
`1'234.56 CHF`), with three decimals under one unit as the dashboard does. Temperatures can show in
°F (targets are still set in °C), lengths in inches, weights in ounces.

The screen blanks after `sleep_min` minutes by setting the backlight to 0 (`screen.sh off` leaves
it lit on this kernel, `docs/cleanroom/core-ui.md` section 5). It wakes at `brightness`, so a
brightness change in Settings survives a sleep. The first tap only wakes it, it never presses a
button. It also wakes by itself for a new k2core fault and when a print starts (or k2core's prep
begins), completes, is cancelled or ends in an error; the idle timer then starts again. While dark
nothing is drawn or copied to the panel, the effects clock and the camera feed stop and the model
view does no work; state keeps updating, so the first frame after waking is current.

`screen_off_cmd = screen.sh off` and `screen_on_cmd = screen.sh on`, the defaults of earlier builds,
are read as empty (the backlight). Any other command is run as written instead of the backlight
step, e.g. `brightness.sh 80` wakes at 80 whatever `brightness` says.

## Desktop build and screenshots

`make shots` builds the desktop version, writes five sample gcode files (`tools/make_samples.py`,
two of them with long names),
starts `tools/fake_printer.py` (a stand-in for Moonraker and k2ctl with a print in progress), and
runs the scripted walk in `src/sim_main.c`. The walk taps the navigation bar through the same
rotation and touch code the printer uses and writes PNGs to `shots/`. It also checks that print
start goes through k2core when it's there and falls back to `printer.print.start` when it isn't
(`tools/fake_printer.py --no-k2core`). A second short run (`fake_printer.py --done`,
`k2screen-sim --case done`) shows a completed job at 100 % with two k2core faults from its end, opens
the fault dialog, clears one, fills both framebuffer pages with magenta and sends SIGCONT (it fails
if any magenta pixel survives), then starts a new print. A fourth run (`fake_printer.py --idle`,
`k2screen-sim --case unclog`, `--extra` for more PNGs) opens Heat & unclog from the home quick
button and from Move, heats PLA, homes, jogs and stops, runs Pull out to its prompt (blanking the
panel first: the prompt must wake it), checks the "Nozzle hot" chip, the paused and printing
limits and cancel at a prompt, and writes `shots/unclog.png` and `shots/unclog-routine.png`.
Since 2026-10-18 it taps every button through the touch path and asks the fake k2core
(`fake_calls`) what arrived: each tap must reach k2core with the right method and arguments,
and a greyed button must send nothing and show why. It also covers Unlock head here and on
Move, pull out slipping with its offers, and a refused and an unanswered call
(`fake_set {"fail_next": ...}`, `{"hang_next": true}`). A fifth run (`--case guide`) walks the
hand-clearing guide: every step, its buttons and calls, the wait for under 50 °C before the
toolhead is opened, no frames drawn while the panel is dark, and writes `shots/guide.png`
(`--extra` writes one PNG per step). A sixth run (`fake_printer.py --emptyhead`,
`--case emptyhead`) starts with a print k2core paused for an empty toolhead: it checks home's
"Load T1A and resume", the fault dialog, that the tap reaches `k2core_print_load_resume`, that
the offer goes after the resume, that Stop calls `k2core_print_cancel`, and that a file start
before k2core's first status answer still goes to `k2core_print_start`
(`shots/home-empty-head.png`, `fault-empty-head.png`, `home-empty-head-loading.png`).

`tools/fake_printer.py --real-k2core` turns the fake into a Moonraker for a real k2core: run
k2core (host build) with `moonraker.url` pointing at the fake's port and it connects as the
agent; the screen's `server.extensions.request` calls are forwarded to it and its events come
back as `notify_agent_event`, the way Moonraker's extensions component does. The fake answers
k2core's own subscribe, query and `printer.gcode.script` (M104, G28, M84, fan and E moves move
its numbers).
See [BUILD.md](BUILD.md).

## Bench results (2026-10-16)

**Printer (first version of the effects, spec side's run):** idle 0 fps 1 % | ambient 57.8/56.8,
23 % | live toolpath 52.3/43.3, 73 % | numbers 55.7/50.2, 31 % | transitions 30.1/22.7, 69 % |
ripples 54.7/47.3, 42 % | orbit 55.5/51.2, 64 % | camera 53.3/40.4, 42 % | everything 34.3/27.6,
99 %. Parse 2.5 s CPU for 163k moves, first full render 628 ms. Klipper stayed at about 14 %.

What changed after it: transitions, live toolpath, orbit, marker pulse, camera and the governor
as described under Performance; the bench's growth phase now adds 245 moves a second (the first
version used ~1600, about 70x a real print) and the camera phases inject frames from their own
thread at key (1 fps) and smooth (15 fps) rates.

**Printer, round 2 (spec side):** idle 0.1/0.0 1 % shed1 | ambient 57.8/56.4 16 % | live toolpath
56.7/48.3 17 % shed1 | numbers 56.2/51.2 26 % | transitions 23.1/4.0 35.5 % (15.35 ms, 373k px a
frame) shed2 | ripples + shine 45.1/0.0 21 % shed2 | orbit 56.7/50.0 44 % | camera key 57.4/56.1
18 % | smooth 56.6/55.1 34 % | everything 55.4/40.4 28 % shed1. Parse 2.6 s, first render 550 ms.

After round 2: the screen change is now the instant swap with the cyan sweep; the governor's last
resort no longer rebuilds the UI (that rebuild was the ~1 s freeze after the transitions phase);
a quiet second clears shedding, so idle doesn't shed; the bench's "min fps" only counts seconds in
which something was animating (with ripples shed, the ripples phase had nothing to draw and showed
0), each phase starts with the governor reset, and any main-loop pass over 100 ms is printed with
what ran in it ("stalls" column).

**Desktop, after round 2** (`k2screen-sim --bench 20`, Mac Intel, emulated 60 Hz vsync, full
effects). The printer's UI cost per frame has been about 3.9x the desktop's.

```
k2screen bench: full, 800x480 logical, panel 480x800 two pages, vsync: emulated 60 Hz
toolpath: 163048 moves, 220 layers from 5.6 MB of gcode, parsed in 211 ms CPU; first full render 91 ms wall (95 ms CPU, worker)

phase                                         avg fps  min fps    cpu %   ms/frame   px/frame  shed stalls
idle (nothing moves)                              0.0        -      0.5          -      23264     0      0
ambient (particles, stripe, ring, pulse)         59.8     57.0      3.8       0.63      15991     0      0
live toolpath growing (245 moves/s) + marker     60.0     59.8      5.1       0.84      29000     0      0
rolling numbers + ring                           59.8     57.0      6.5       1.09      29116     0      0
screen transitions back to back                  59.3     55.3      9.0       1.52      89084     0      0
button ripples + card shine                      59.8     56.2      7.4       1.24      39360     0      0
finished model auto-orbit                        60.0     59.7     11.6       1.94      77065     0      0
camera view, key mode (1 fps)                    59.6     55.0      3.7       0.62      21563     0      0
camera view, smooth mode (15 fps)                60.0     59.8      5.6       0.94      91407     0      0
everything on home at once                       59.3     54.0     12.6       2.12     134318     0      0

cpu % is all k2screen threads together, as a share of one core. min fps: the worst second
in which something was animating. shed: the most the governor switched off (0 none,
1 ambient extras, 2 everything but the essentials). stalls: main-loop passes over 100 ms,
each printed above the table row with what ran in it.
```

## Measuring on the printer

Stop the running k2screen first (it owns the framebuffer), then:

```
k2screen --bench          # 20 s per phase; --bench 5 for a quick run
```

Or pause it instead of stopping it: `kill -STOP <pid>`, run the bench, `kill -CONT <pid>`. On
SIGCONT k2screen redraws the whole screen (and the top layer) into both framebuffer pages, so
nothing the bench left behind stays on the panel. It does the same once at start-up.

It runs offline (fake printer state, a 5.6 MB gcode generated in memory, 163k moves) and prints, per
phase: average FPS, the worst 1 s window, CPU (all k2screen threads, percent of one core), CPU ms per
frame, and pixels copied to the panel per frame. The first line says which vsync path the driver
gave (`pan + FBIO_WAITFORVSYNC`, or software pacing).

What to look at:

- **idle** should be near 0 FPS and under 1 % CPU.
- **every other phase** should hold 45+ (ideally 58 to 60) with the worst window above 45, under
  about 35 % CPU.
- **ms/frame** tells the headroom: under 16 ms leaves time for 60 FPS.
- While it runs, watch Klipper: `top -d 1` for klippy's CPU, and that a running print doesn't stutter
  (no "Timer too close", no MCU lag in `klippy.log`). Best done once idle and once during a print.
- Then the normal app with the overlay on (Settings), during a print, for a few minutes.

## Needs testing on the printer

- Rotation 90 and touch are verified (2026-10-16). Page flipping is new: whether the driver accepts
  panning to the second page, and whether `FBIO_WAITFORVSYNC` works (the start-up log line and the
  bench header say which).
- The bench numbers on the A7, and Klipper's behavior while the effects run.
- The camera feed on the printer, in key and smooth mode (not run: a print was on).
- A Creality Print file's thumbnail and header values on the Files screen.
- Idle power-down (2026-10-16): `brightness.sh 0` darkens the panel after `sleep_min`, touch
  still wakes it at `brightness` with nothing pressed, and a print start, finish, cancel or new
  fault wakes it. `brightness.sh` on the service's PATH. Desktop check: `--case sleep`.
- Nothing else drawing on fb0: `openk2 switch` has to stop `display-server` first.
- Parsing and the first full redraw of a really big file (100 MB, 1M+ moves) on the A7, and memory
  for it (16 bytes per move, plus four 450x358 buffers for the model area views).
- `Home all` sends a plain `G28`. Whether that's safe on the K2 without the stock `ZDOWN` /
  `SAFE_MOVE_Z` sequence is open (QUESTIONS.md, screen builder item 5, and core-ui.md Q11).
- k2ctl's real CFS box/slot ids against the picker's `POST /api/cfs/{box}/{slot}/material`.
- k2core's real error text when it isn't connected (the fallback matches "not found" plus
  "agent"/"method", or JSON-RPC -32601).
- Heat & unclog (2026-10-17): every k2core_unclog method against the real printer, the sensor
  state during a pull out, whether the routine panel reads well at arm's length.
- Heat & unclog fix (2026-10-18): that the screen's taps now arrive (the k2core log has an
  `unclog call` line for each, k2screen's log a `k2screen: unclog` line), the slipping stop on
  a real stuck TPU, Unlock head (M84) hot and cold, the guide's animations and frame rate on
  the A7, and the tap latch in `hal_fbdev.c` (a whole tap between two reads).
- Empty toolhead (2026-10-18): "Load T1A and resume" after a real empty-head pause (fault 9010),
  the load while paused and the resume; a file start right after k2screen starts goes to
  k2core (the k2core log shows the prep).
- Tap sounds: not done. The stock screen asks master-server for a beep; k2core has `k2core_beep`,
  not wired in yet.
