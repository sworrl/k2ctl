# Open questions and evidence gaps

Facts the implementation side needs that the spec side hasn't confirmed yet. Builders ask here and
the answer is written back into the spec, never looked up in the binaries.

## Needs the owner

1. The overlay holds a 1.1.6.7-era `web-server` left over from our wrapper attempt, hiding the
   1.1.7.0 binary. Remove it so the current one runs? (system-boot.md)
2. Test whether `adb connect 192.168.13.215:5037` gives a shell without a key? (system-boot.md)
3. Keep the ~300 MB of old update images in `/mnt/UDISK/creality/upgrade/` as a rollback source?
4. Several flows can only be seen during a live print (print start from the screen, CFS tool
   changes, the AI checks). A short test print while the spec side watches.

## Evidence gaps

See each spec's "Open questions" section.

## From the system scripts (`os/system/`, 2026-10-16)

Safe defaults were picked for each. Answers go back into the specs.

1. Does `/etc/nsswitch.conf` exist on the K2, and is `libnss_files` present? With glibc and no
   nsswitch.conf, hosts lookups go to DNS first and `/etc/hosts` is never read. openk2 writes
   `hosts: files dns` (and removes it on revert). Check: `ls -l /etc/nsswitch.conf /lib/libnss_files*`.
2. Is `iptables` (and the REJECT target) on the image? openk2 uses it only if present.
   Check: `command -v iptables; iptables -L -n`.
3. Does the image's `ip` accept `ip route add unreachable <addr>/32`? Check on the printer.
4. When wifi-server is killed, do `wpa_supplicant` and `udhcpc` keep running? Does wifi-server do
   anything else at boot besides starting them (regdomain, rfkill, ...)? openk2 starts
   `wpa_supplicant -B -i wlan0 -D nl80211 -c /etc/wifi/wpa_supplicant/wpa_supplicant.conf` and
   `udhcpc -b -i wlan0` only when they're not running.
5. How long after a camera plug event can `auto_uvc.sh` start `cam_app` (does it sleep, retry, or
   wait for the node)? openk2's hotplug override stops cam_app and webrtc_local for 30 s after each
   add event, and `openk2 boot` stops them at every start. A start later than that would hold
   `/dev/video0` until the next event.
6. Is procd set to respawn any instance of `/etc/init.d/app` (Monitor in particular)? openk2 stops
   `app` through procd first, so it works either way, but the spec says only "procd does not
   respawn master-server".
7. Does anything other than master-server or app start `log_main` at boot (`report.sh start`)?
8. Does `/usr/bin/report.sh stop` exist as an action? openk2 calls it and then kills by path anyway.

### k2core (os/core), 2026-10-16

Asked by the k2core builder. k2core's current choice is in brackets.

1. Do Moonraker agent connections get `notify_status_update` and `notify_gcode_response`? Fault
   events depend on gcode responses. [k2core subscribes and also re-queries every 5 s; faults need
   the notifications.] Check: run k2core and grep its log for a `keyNNN` fault during a test error.
2. Result shapes of the Klipper endpoints `pause_resume/cancel_continue_print` and
   `platform_board_state_get`, and what `extruder` and `five_way` mean in the
   `filament_conflict_check` answer. [Any true flag stops the start. Platform check is warn-only.]
3. Type and values of `print_stats.power_loss` with and without a pending resume. [Any truthy value
   means pending. Resume is refused until this and item 16 are confirmed.]
4. Does `CXSAVE_CONFIG` restart Klipper the way `SAVE_CONFIG` does? [Only used by the stock-mode
   `bed_mesh` step, off by default.]
5. Does Creality's Klipper fork accept `[gcode_macro SDCARD_PRINT_FILE]` with
   `rename_existing`, and `action_call_remote_method` to an agent? Does Moonraker's
   `printer.print.start` still report success? [Hook is opt-in, `os/core/klipper/k2core_hook.cfg`.]
6. Device-socket `set` payload shapes for `lightSw`, `fan`, `fanCase`, `fanAuxiliary`,
   `nozzleTempControl`, `bedTempControl`, `boxTempControl`, `pause`, `stop` (network-cloud.md
   points to printer-api.md, which builders may not read). Please copy them into network-cloud.md.
   Also which gcode drives the case and auxiliary fans. [Plain numbers only; objects are refused.
   `fan` = `M106 S255/S0`, `modelFanPct` = `M106 S<pct*255/100>`. Case and auxiliary fans refused.]
7. Device-socket `state` numbers: network-cloud.md saw 5 after a finished job, master-server
   uses 3 complete and 5 cancelled. [k2core sends 0 idle, 1 printing, 2 paused, 3 complete,
   5 cancelled.]
8. Reply shape of device-socket `get boxsInfo` (in printer-api.md only). [Not answered.]
9. In the stock `wpa_supplicant.conf`: `ctrl_interface` path and `update_config=1` (needed for
   `wpa_cli save_config`). [k2core uses wpa_cli's default socket dir unless `wifi.ctrl_dir` is set.]
10. The stock CFS load and unload sequence (`LOAD_MATERIAL*` macros or box commands, and their
    parameters, temperatures and order). [k2core_cfs_action load/unload return 501.]
11. `BOX_INFO_REFRESH ADDR= NUM=`: is NUM the slot bit mask (test plan uses 15)? [Mask A=1 B=2
    C=4 D=8.]
12. Is the type name in `box.same_material` present for every loaded slot, including non-RFID
    spools set by hand? [The material check warns, does not block, when the name is missing.]
13. With a job started from Moonraker, does a `PAUSE` sent while `START_PRINT` runs wait for
    `START_PRINT` to finish, and does Creality's `PAUSE` park safely then? [Observer mode pauses
    on blocking problems by default.]
14. On this Klipper fork, does `TURN_OFF_HEATERS` also zero `heater_generic chamber_heater`, and
    does it disturb the box? [k2core uses it for every heaters-off.]
15. Is the chamber light `output_pin LED` in `objects/list`? [devsock `lightSw` reads
    `output_pin LED.value`.]
16. Does a power-loss resume need anything besides `SDCARD_PRINT_FILE FILENAME=... ISCONTINUEPRINT=True`
    (box restore, temperatures, Z)? [Resume off.]
17. Does Creality's `RESUME` reheat the nozzle and bed to the pre-pause targets? k2core turns
    heaters off after 60 min paused; without a reheat, resume would extrude cold. [Default 60 min,
    fault 9004 says to reheat first.]

## From the screen builder (k2screen, 2026-10-16)

1. **Panel rotation direction.** core-ui.md section 5 says the 480x800 portrait panel is "used
   rotated" but not which way. k2screen defaults to 90 (UI top edge on the panel's right edge)
   with 0/90/180/270 in its settings. Which one matches the stock screen? Also: does
   `/dev/input/event0` report coordinates in panel pixels or in its own range, and is either
   axis mirrored?
2. **Framebuffer format.** Is fb0 32 bpp with red at bit 16 (BGRA in memory), and is it
   double-buffered (yoffset panning)? k2screen reads it from FBIOGET_VSCREENINFO and handles
   16 bpp and RGBA too, so this only confirms the default.
3. **Shell helpers.** Are `screen.sh` and `brightness.sh` on the PATH of a procd service (they are
   called as `screen.sh on|off` and `brightness.sh <0..100>`), and does `screen.sh off` keep
   touch events flowing so a tap can wake the panel?
4. **k2core client calls.** Answered by os/core/API.md (`server.extensions.request`, `k2core:state`
   and `k2core:fault` events); k2screen follows it. Still open there: `k2core_cfs_action` load and
   unload are 501, so the screen has no load/unload buttons yet.
5. **Plain G28 on the K2.** The stock prep sequence (core-ui.md 9.3) homes X/Y, then runs `ZDOWN`
   and `SAFE_MOVE_Z` before `G28 Z`. Is a plain `G28` (what k2screen's Home button and Fluidd send)
   safe on this printer, or must the Z reference go through those macros (relates to Q11)?

## From the camera builder (k2cam, 2026-10-16)

Safest behavior picked for now is in brackets.

1. Does the stock Klipper config (or a closed module) already define `M5001`? If it does, a
   `[gcode_macro M5001]` stops Klipper from starting. [`os/media/klipper/k2cam-m5001.cfg` is
   separate and says to check first; k2cam also takes a frame per layer from
   `print_stats.info.current_layer` without any macro.]
2. Is there an `ffmpeg` on the printer, and does `ffmpeg -decoders` list `h264` and
   `ffmpeg -encoders` list `mjpeg`? [k2cam serves `/snapshot.jpg` only if so, `/snapshot.h264`
   always.]
3. Moonraker version on the K2, and does it accept a local agent connection without an API key
   (trusted clients)? The agent API and `connection.register_remote_method` need a recent
   Moonraker. [k2cam retries every few seconds and keeps serving video either way; set
   `moonraker_api_key` if needed.]
4. Moonraker's data folder on the K2 (network-cloud.md mentions `/mnt/UDISK/printer_data/database/`).
   Would the owner like timelapses inside a Moonraker root so Fluidd lists them? [Default is the
   stock `/mnt/UDISK/timelapse`; k2cam lists and serves the files itself.]
5. Camera-ai.md 11.4: `v4l2-ctl --list-formats-ext` on `/dev/video0`. [k2cam reports every format
   the node lists in `/status` under `camera.device.formats`.]
6. If `device_manager` stays running, should k2cam write `/var/run/main_timelapse.pid` so it marks
   the camera online (network-cloud.md, refresh_device_status)? [Off; config `pid_file` does it.]
7. For `system/`: after `switch`, `auto_uvc.sh` must not start `cam_app` on camera hotplug, or it
   holds the node. Is the `main-video0` link made by `60-v4l` itself or by `auto_uvc.sh`? [k2cam
   falls back to `/dev/video0`.]
9. (answered: M1, yes) Does the stock Klipper config or a Creality module define `M5001` (camera-ai.md says it asks for
   a timelapse frame)? `openk2 klipper-check` answers this on the printer; the spec should record it.

## From the slicer builder (`os/slicer/`, 2026-10-16)

1. Is `[octoprint_compat]` enabled in the stock `/usr/share/moonraker/moonraker.conf`? OrcaSlicer's
   Octo/Klipper host and PrusaSlicer's OctoPrint host need it (`GET /api/version`). [README tells
   users to switch to the native Moonraker host type if Test returns 404.]
2. What does the box do with `Tn` when that slot is already loaded: no-op, or a full
   cut/unload/load/flush? Orca, Prusa and Creality Print all emit the first tool twice on
   multi-colour jobs with a plain profile. [Our Orca and Prusa profiles avoid it; the checker warns.]
3. Does this Klipper's `M106` honour `P2`/`P3` (aux and exhaust fans), or does `M106 P2 S0` set the
   part fan? The stock Orca K2 profile emits `P2`.
4. Is `M73` unknown here too (no `display_status`, same as `M117`)? [Profiles set `disable_m73`.]
5. Which metadata parser `metadata.py` picks for a Cura file, and whether it reads `filament_type`
   or `;MINX:` from it.
6. Does the stock screen accept, warn on, or refuse a file without a Creality Print header when the
   job is started from its own file list?

## Answers (spec side, 2026-10-16, idle printer, read-only)

Tags as in README.md. "Needs a print" items stay open below.

**System (os/system)**
- S1 [O]: `/etc/nsswitch.conf` does not exist. `/lib/libnss_files-2.29.so` (+ `.so.2` link) does. glibc 2.29 (`/lib/ld-2.29.so`). Writing `hosts: files dns` is right.
- S2 [O]: no `iptables`, `ip6tables`, `nft`, `fw3` or `fw4` on the image. No firewall at all. Use routes and hosts entries.
- S3 [O]: `ip` is iproute2 5.11.0. `ip route add unreachable <addr>/32` works (tested on 192.0.2.77, removed right after).
- S4 [O]: `wpa_supplicant` and `udhcpc` both have procd (pid 1) as parent, so they are daemonized, not children of wifi-server. Whether wifi-server does more at boot is not observed (needs a stop test).
- S5 [F]: `auto_uvc.sh` starts `cam_app` right away on an add event, then polls up to 15 times 0.4 s (about 6 s) for it, then sleeps 1 s. So within about 8 s of the event. 30 s covers it.
- S6 [O]: procd's `app` service has 8 instances: master-server, audio-server, wifi-server, app-server, display-server, upgrade-server, web-server, Monitor. No respawn parameter shown.
- S7 [F]: only `/usr/bin/report.sh` references `log_main` among init scripts and `/usr/bin/*.sh`.
- S8 [F]: `report.sh` has a `stop` action (start-stop-daemon with a pidfile).
- wpa_supplicant.conf [F]: `ctrl_interface=/etc/wifi/wpa_supplicant/sockets`, `update_config=1`. `wpa_cli` is NOT on the image (k2core must talk to the control socket itself or use ubus).

**k2core**
- C3 [O]: `print_stats.power_loss` is an integer, `0` when nothing is pending. The pending value is not observed yet (needs a power cut mid-print).
- C4 [O]: `CXSAVE_CONFIG` exists, help text "Overwrite config file by cx". Whether it restarts Klipper: unknown. Never call it.
- C5 [O]: `SDCARD_PRINT_FILE` is defined (stock Klipper help text). `[gcode_macro SDCARD_PRINT_FILE]` with `rename_existing` is standard Klipper and should load, untested on this fork. Moonraker has the `extensions` component (agent API) and `octoprint_compat`.
- C6 [O]: device socket set payloads and fan mapping are now in network-cloud.md, appendix A.
- C10 [O][F]: load macros exist. `LOAD_MATERIAL` (no parameters) runs a heating step, a flush step and an end step. `BOX_LOAD_MATERIAL` (no parameters) runs heating, cut, retract, extrude, flush, end. Each step is its own macro (`BOX_LOAD_MATERIAL_HEATING`, `..._CUT_MATERIAL`, `..._RETRUDE_MATERIAL`, `..._EXTRUDE_MATERIAL`, `..._MATERIAL_FLUSH`, `..._END`; `LOAD_MATERIAL_HEATING`, `..._MATERIAL_FLUSH`, `..._END`, plus `LOAD_MATERIAL_CLOSE_FAN2` / `..._RESTORE_FAN2`). Which slot they act on is set beforehand (not observed). Keep load/unload off until a supervised test.
- C14 [O]: `TURN_OFF_HEATERS` is stock ("Turn off all heaters"). `idle_timeout` is 99999999 s with gcode `TURN_OFF_HEATERS` + `M84`, so Klipper's own idle shutoff is effectively disabled: k2core's idle heater-off is the only one.
- C15 [O]: yes, `output_pin LED` is in `objects/list`.
- C17 [F]: `RESUME` is a macro that calls `RESUME_BASE` (Klipper's stock resume, renamed) and then `RESUME_EXTERNAL_PROCESS`. `PAUSE` calls `PAUSE_BASE` then `PAUSE_EXTERNAL` (variable `extrude` = 2.0). Whether the external steps reheat: needs a pause test.

**k2screen**
- D1 [O 2026-10-16, owner looked at the panel]: CORRECTED. k2screen's default `rotation = 90`
  is upright on the real panel; `rotation = 270` showed it upside down. An earlier answer here,
  inferred from how framebuffer dumps looked on a computer, had it backwards: a raw `/dev/fb0` dump
  needs numpy `rot90(k=1)` (90 degrees counter-clockwise) to show what the user sees. Touch works
  with the 0..0 absinfo ranges (the owner's taps landed on the right tabs), so coordinates are panel
  pixels.
- D2 [O]: fb0 is 32 bpp, stride 1920, virtual size 480x1600, so it is double-buffered (pan 0,0 at idle). BGRA in memory per the 2026-09-10 captures.
- D3 [O]: `screen.sh` and `brightness.sh` are in `/usr/bin` (on any service's PATH). Whether touch still wakes the panel after `screen.sh off`: not tested.
- D5 [O]: there is a `homing_override` section and no `safe_z_home`, no `gcode_macro G28`. `G28` goes through Creality's homing override, and the stock `START_PRINT` itself calls plain `G28`. `SAFE_MOVE_Z` exists, `ZDOWN` does not. So a plain `G28` is the normal path. Still home only when idle.

**k2cam**
- M1, M9 [O]: **`M5001` IS already defined** (by a closed module, help "Capture images during printing to generate a time-lapse video."). Never install `k2cam-m5001.cfg` while the stock modules are loaded: a duplicate command stops Klipper from starting. Use the per-layer trigger.
- M2 [O]: `/usr/bin/ffmpeg` exists, with decoders `h264` and `mjpeg` and encoder `mjpeg`. `/snapshot.jpg` can work on the printer.
- M3 [O]: Moonraker has `extensions` (agents) and does not report a version number in `server/info`. Trusted-client settings not checked yet.
- M5 [O]: `/dev/video0` offers `MJPG`, `YUYV` and `H264`, each at 640x360, 640x480, 800x600 and 1280x720. One format at a time on the node.
- M7 [F]: the `main-video0` link is made by `/etc/hotplug.d/usb/60-v4l` itself, before it calls `auto_uvc.sh`.

**Slicers**
- P1 [O]: `octoprint_compat` is on (`GET /api/version` on 7125 returns 200).
- P3 [O][F]: `M106` and `M107` are macros. `M106` reads `P`, `S` and `F` and sets different output pins per `P`, so `P2`/`P3` do reach other fans. Fan index map is in network-cloud.md appendix A.
- P4 [O]: `M73` and `M117` are not defined. Keep `disable_m73`.

**Still open (need a print or a physical test):** S4 (wifi-server extras), C1, C2, C3 pending value, C7, C8, C11, C12, C13, C16, C17 reheat, D1 rotation confirm, D3 wake, M4 and M6 (owner preference), P2, P5, P6, and the owner items 1 to 4 at the top.

## Answers, round 2 (spec side, 2026-10-16 02:00)

- Light, RETRACTED 2026-10-16 05:1x: the claim below was a measurement artifact. It came from
  sampling the pin with a new curl + python process per sample, whose real spacing (0.3-0.5 s) was
  much wider than assumed. Re-measured with timestamped polling from one process: k2core's fade
  (1.0 at 0.30 s, 0.449 at 0.73 s, 0.007 at 1.24 s) and k2ctl's are both smooth on our stack.
  Whether master-server interferes on the stock stack is NOT established. Original (wrong) text:
- Light [O]: with the stock userland running, master-server overrides any change to `output_pin LED`:
  a fade sent as many `SET_PIN PIN=LED` steps (from k2ctl over HTTP or k2core over the agent socket,
  both measured, steps evenly spaced over 1 s per k2core's log) shows the pin at its final 0 or 1
  within ~0.25 s. With the stock userland stopped (openk2 switched, 01:3x) the same k2ctl fade
  measured smooth (0.844, 0.324, 0.134, 0.013, 0.001 over 1.2 s). So smooth fades only work once
  master-server is gone. Not a k2core bug.
- C10 resolved [F][O] 2026-10-16: unload is `BOX_QUIT_MATERIAL` (no params; steps HEATING, CUT_MATERIAL, RETRUDE_MATERIAL, END; checks `filament_switch_sensor filament_sensor.filament_detected`). Load has no slot parameter on the `BOX_LOAD_MATERIAL` wrapper; the slot goes as `TNN=<T1A..>` on `BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL` and `BOX_LOAD_MATERIAL_MATERIAL_FLUSH`, the other steps (HEATING, CUT_MATERIAL, RETRUDE_MATERIAL, END) take none. External rack: `LOAD_MATERIAL`. Not yet run under our control.

### k2core, round 3 (2026-10-16, first print on the open stack)

18. The Klipper endpoint `pause_resume/cancel_continue_print`, called over `/tmp/klippy_uds` with
    `{"id": N, "method": "pause_resume/cancel_continue_print", "params": {}}`, never answered
    (2026-10-16 ~02:50, `print_stats.power_loss` = 0). Does it need parameters, answer only when a
    resume is pending, or answer on a different id? master-server called it at every print start.
    [k2core: 10 s timeout on all endpoint calls; the step is left out when `power_loss` is 0, and
    is warn-only when the field is missing.]
19. Light fades still jump with master-server stopped when sent over the agent websocket, while
    k2ctl's HTTP path is smooth on the same printer. [k2core now sends fade steps over HTTP
    `/printer/gcode/script` with 3 decimals; `light.readback` logs the pin after each step to show
    where any jump happens.]
    Update (k2core, 2026-10-16): question 19 is closed. The jumps were a sampling artifact; the
    re-measured fade (deployed build, HTTP transport) was smooth. HTTP transport (default) and
    readback stay.

## From the k2core builder, light idle-off (2026-10-16)

1. Prep and CFS load/unload: the spec defines idle as "not printing and not paused", but k2core's
   prep fades the light on while `print_stats` is still `standby`, and a stock-mode prep or a CFS
   load can be long. k2core treats its own prep and CFS operations as not idle (no timer). Prints
   started by other clients have no such hold before `printing`. Is that right?
2. `complete`, `cancelled` and `error` all count as idle (only `printing` and `paused` hold the
   light). Should `error` (a fault the owner may want to look at in the chamber) keep the light on?
3. "Turned on" is detected from the reported `output_pin LED` value, sampled once a second. A
   light switched on and off again within a second, or set to the same level it already had, does
   not restart the timer. Assumed fine.
4. If the idle-off fade does not take (the pin still reads above 0 after 30 s), the timer starts
   over and tries again after another `idle_off_min`. No fault is raised. Assumed fine.
5. While Klipper is not `ready` or the pin value is unknown (after a Klipper restart until the
   subscription reports it), there is no timer; it starts fresh, full length, once the value is
   reported. Assumed fine.
6. Range: `idle_off_min` accepts 0..1440. The spec gave no upper bound.
7. Status shape: `k2core_status.light` = `{"value": <duty or null>, "idle_off_min": N,
   "idle_off_s": <seconds left or null>}`, plus a `k2core:state` event with reason `light` when
   the timer starts, stops or fires (not on every restart). k2screen can show or ignore it.

## From the screen builder, idle power-down (2026-10-16)

1. Item 6 workaround vs. item 1: the printer's `screen.conf` holds `screen_on_cmd = brightness.sh 80`.
   It is a custom value, so it is used as written, and every wake goes to 80 whatever the
   brightness slider says. Item 1 (the user's brightness survives a sleep) only applies once those
   two lines are removed or emptied. Should openk2 (or whoever swaps the binary) delete them, or
   should `brightness.sh 0` / `brightness.sh <n>` also count as "old default"?
2. "A print finishes": k2screen also wakes when `print_stats.state` becomes `error` (a print that
   ended in an error). The spec lists finishes, cancelled and starts only. Keep `error`?
3. "Starts": k2screen wakes when `print_stats.state` becomes `printing` from anything except
   `paused` (a resume is not a start), and also when k2core's prep begins (`prep.running` turns
   true), since a k2core start heats for minutes before `printing`. Is waking at prep right?
4. "A new fault": a fault id not seen before in this run. The faults k2core already holds when it
   first answers `k2core_status` are the baseline and do not wake, and neither do faults from an
   earlier print that the status bar hides. A fault that arrives as an event before k2core's first
   status answer is also treated as baseline. Assumed fine.
5. Wake when already lit: the same events restart the idle timer (full `sleep_min` from the
   event). The spec says "then the normal idle timer runs again"; assumed that applies when lit too.
6. Keeping the panel lit while printing: not in the spec, so the timer runs during a print as
   before (a print start and end wake it). Should a print hold the panel on?
7. A k2screen killed while dark (procd restart, `openk2 revert`): a restarted k2screen lights the
   panel at start, but the stock `display-server` after a revert is only known to run
   `screen.sh on` (core-ui.md section 5), which does not touch the backlight. Is a dark panel after
   a revert possible? If so, `openk2 revert` should run `brightness.sh <level>` (spec-side or
   system-scripts fix; k2screen has no exit hook for SIGKILL).
8. While dark, a new job's gcode is not loaded or parsed for the model view; it loads on wake.
   Since a print start wakes the panel this is normally immediate. Assumed fine.

## From the feed watchdog builder (2026-10-17)

1. Score formula. The change request says S = sum of w x c x e, but with its own weights that
   sum can never reach `warn` 0.5 from the heater (0.15) or heater + camera (0.45), or `act`
   0.8 from them even with 1.5x learned weights, so "heater-only warns" and "camera + heater
   agreeing long enough acts" could not happen. Implemented as the weighted mean
   sum w c e / max(sum w c, `min_mass` 0.15), range -1..+1, with `score: "sum"` available for
   the literal formula. `min_mass` keeps weights meaningful for a detector alone: the heater at
   full confidence gives 1.0; after two false alarms (0.075) only 0.5 and no warning. Right?
2. Reliability factor. (hits+1)/(hits+false+2) is 0.5 with no history and never above 1, so
   1.5x could not be reached and every weight would start halved. Implemented as twice that
   (1x with no history, 2/3 after one false alarm, 4/3 after one hit), clamped 0.25x..1.5x.
3. Which detectors an alarm's feedback counts against: every detector that gave stop evidence
   (e > 0, c > 0, weight > 0) in the warning window or the act window of that episode. A warning
   and the act that follows it are one alarm (one mark). Marking again with the other verdict
   moves the count. Feedback does not resume the print.
4. "Low-weight": learned weight under `low_weight` 0.5 (heater, camera by default; a detector
   marked false often enough drops into it). Act needs a non-low-weight detector giving stop
   evidence in the act window, or two low-weight detectors both giving stop evidence with the
   score above `act` for 2 x `act_windows` windows. One low-weight detector alone never acts.
5. Smoothing: exponential, newest window weight 0.5 (`smoothing`). Skipped windows leave the
   score and the counters as they are. Warn returns to ok after 2 x `warn_windows` windows
   under `warn`; `acted` stays until resume or the end of the print. Resume clears the window
   and the state but keeps calibrations.
6. "First extrusion": the first sample while printing with `filament_used` more than 0.1 mm
   above its value when printing began (k2core started mid-print counts that as a start, with
   the grace). After a resume the grace is not reapplied, but the 30 s window must refill.
7. D1 active unit: the unit whose wheel moved in the window; with several, the one nearest its
   calibrated scale; with none, the last active unit (so a stopped wheel is stop evidence).
   Calibration needs 3 windows of at least 6 mm commanded with a moving wheel that agree within
   2x; a print whose feed stops before that gets no D1 opinion. Units and sign of
   `measuring_wheel` come out of the calibration; is the CFS buffer's burst feeding short enough
   that a 30 s window is fair, or does it need a longer one?
8. D1 with `box.enable` 1 but the job printing from the side spool: is `box.enable` 0 reliable
   for every side-spool job (k2core's own prep sets it; a Moonraker-started job may not)? If
   not, a calibrated wheel from an earlier tool would read as stopped. Currently calibrations
   reset per print, so this only matters for multi-material jobs that switch to the side spool.
9. D2 timing uses k2core's receive time, not the sensor's `ts` (clock drift, Wi-Fi delay). A
   counter's `runout: true` is definite stop evidence until a post says false; an omitted
   `runout` keeps the last value. Max 32 sources; a source cannot switch kind.
10. D3 after the spec side's live facts: fitted on at least 10 min (600 samples) before its own
    300 s window, so it speaks 15 min into a print at the earliest; flow must vary (standard
    deviation 0.5 mm3/s) or there is no fit; fans that changed are covariates; noise is the
    spread of 300 s means of the fit residuals (which is how the 5-6 min heater cycle shows);
    no opinion under 3 mm3/s mean flow. The trigger print (0.83 mm/s TPU, 2 mm3/s) would get no
    D3 opinion at all. Fine, given its weight?
11. The fit stops learning once the raw score is positive or the state is not ok, so a stop does
    not teach the fit that no flow is normal. A wrong early fit can therefore keep D3 positive
    for the rest of the print (it still cannot act alone). Acceptable, or refit every N minutes
    regardless?
12. D5 verdicts: the newest verdict from any `verdict` source counts; with no `confidence` it is
    0.5. Should k2eye's verdict be tied to the source name `k2eye` only?
13. D6 toolhead absent is +1 at full weight, so a runout Klipper did not pause for leads to the
    watchdog's own act about 15-20 s later. Klipper normally pauses first and the watchdog then
    stops watching (not printing). Should D6 be record-only (weight 0) instead?
14. Warning sound: fault 9020 goes through the normal fault path, which plays
    `sound.fault_tune` when `sound.on_fault` is on; `feedwatch.warn_sound` plays it when
    `on_fault` is off. Act (9021) plays the fault tune only through `on_fault`.
15. Fault codes 9020 and 9021 were picked to leave room after 9009 for other builders.
16. D4: `pres_data` was all 0 during the print. The engine logs the first change and a count at
    print end; nothing else. Waiting on the spec side's readout research.
17. `fan_feedback` is logged every 5 min while printing and in every alarm detail, and shown in
    status; its field names are passed through as Klipper reports them.

## From the unclog builder (2026-10-17)

1. `min_extrude_temp`: k2core does not read Klipper's `configfile`; it uses `unclog.min_extrude_c`
   (170, from the spec facts) and also refuses when `extruder.can_extrude` reports false. If the
   printer's value changes, core.json has to follow.
2. Cold pull below `min_extrude_temp`: Klipper refuses every extruder move under it, so the
   "retract 50 mm" at 90..150 C cannot be a `G1 E`. k2core uses `FORCE_MOVE STEPPER=extruder`
   (needs `[force_move] enable_force_move: True`, not known on this printer) and, when Klipper
   refuses it, releases the extruder motor (`SET_STEPPER_ENABLE STEPPER=extruder ENABLE=0`) and
   prompts a hand pull. Does the K2 config have `[force_move]`, and is the stepper named
   `extruder`? After a release the next extruder move re-enables it; is that right on the K2?
3. Paused jogs "at the purge chute": k2core allows `move` to `purge` while paused and allows jogs
   while paused without checking where the head is (no chute coordinates in the spec). Should
   jogs while paused require that k2core moved the head to the chute first, or does the stock
   `PAUSE` already park there?
4. Access position: "front middle" was taken as X 130, Y 10 (`unclog.access_x`/`access_y`), with
   Y 0 as the front. Which side is the front in Klipper coordinates on the K2, and is Y 10
   reachable without hitting the cutter or the purge chute? Z "at least 100" keeps a larger
   current Z, capped by `toolhead.axis_maximum`.
5. Home is a plain `G28` (as in the spec). Same open point as the screen builder's item 5: the
   stock `ZDOWN` / `SAFE_MOVE_Z` sequence is not run.
6. Pull out: the spec's "prompt Done / Again / Cancel" was split in two: a guiding prompt while it
   retracts ("Pull gently", Done / Cancel; Done ends the pass early) and a check at the end ("Is
   the filament out?", Done / Again / Cancel; Again runs another pull pass without the push). The
   heater stays on after pull out. The 30 mm after the clear is counted from the end of the
   segment in which the sensor was first seen empty (up to 10 mm late at 2 mm/s).
7. Cold pull end: after Done the nozzle is turned off (nothing is left to extrude at the pull
   temperature). After Again it reheats to the hot temperature and repeats. The cold-pull retract
   speed is a new setting, `unclog.cold_pull_speed_mm_s` (5).
8. Purge: the default length is `unclog.purge_mm` (50); the screen does not ask for a length yet.
   The purge heats to the material's hot temperature first even when a higher target is set.
9. Material slow speeds are not in the spec: PLA, PETG, ABS/ASA 2 mm/s, PC and Nylon 1.5, TPU 0.8
   (from the 2 mm3/s fact). Please confirm.
10. Cut: the spec says "move to the cutter after a confirm". k2core sends only `BOX_MOVE_TO_CUT`
    (no retract after). Does that macro cut by itself, or only move?
11. Watchdog: it counts only while nothing runs or a routine waits at a prompt; a routine heating,
    cooling or moving on its own is treated as activity. A long TPU purge therefore never trips
    it. It also stops the running operation when it fires.
12. Home quick actions had six buttons; "Unclog" replaced "Fans" (Fans stays in the nav bar). The
    screen has no nav-bar entry. OK?
13. The "Nozzle hot" chip shows when the nozzle target is above 0 or it is at 50 C or more, not
    printing, not on the screen, and the nozzle was heated from this screen or k2core's unclog
    watchdog is armed. Tapping it opens the screen (Off is one more tap) rather than turning the
    heater off directly, so a stray tap never cools a nozzle mid-unclog.
14. Prompt answers: the button words are `done`, `again`, `cancel`, `cut`. The screen shows Cancel
    as its own always-visible button and leaves it out of the prompt row.
15. The spec's "status ... as an event": k2core reuses `k2core:state` with reason `unclog` (no new
    event name), at most two per second like the other reasons.

## From the unclog fix builder (2026-10-18)

1. Root cause of "the taps never reached k2core" (found in the desktop test that now taps every
   button): Extrude and Retract were greyed from `k2core_status.unclog.nozzle.can_extrude`, a
   snapshot taken when k2core last answered or sent an event. Heating sends no unclog event,
   so after a chip heated the nozzle the snapshot still said "too cold" and the buttons stayed
   greyed at 230 C; LVGL drops every event on a disabled button, so nothing was sent and
   nothing was logged on either side. Purge chute, Access, Purge and Cut were also greyed
   (not homed), equally silent. Fixed: the live temperature decides, a greyed button still
   takes the tap and shows/logs why, and every call logs a line on both sides. Please confirm
   from the owner which buttons he tapped: if the material chips, Home or Pull out also did
   nothing, there is a second cause the new log lines will show on the next try (candidates
   fixed anyway: a tap lost between two touch reads, a call nobody answered).
2. Unlock head is refused while `paused` as well as `printing` (M84 mid-print loses the
   position the resume needs). The spec says "refused while printing". OK?
3. Unlock head requires `{"confirm": true}` from any client, not only the screen's dialog. OK,
   or should k2ctl/the device socket go through `k2core_confirm` like the other risky actions?
4. M84 also releases Z. On the K2 the bed is on Z: does the bed sink when the motors are off
   (a long drop onto the Z stops), and should Unlock head keep Z held (`SET_STEPPER_ENABLE`
   for X/Y only, if the stepper names are known)? k2core sends plain `M84` as the spec says.
5. Slipping: k2core checks the sensor before each retract segment, so the stop lands at the
   first segment boundary at or after 60 mm (60 mm exactly at 2 mm/s and 5 s segments). The
   heater stays on after slipping (the guide starts hot). Is that what the owner wants, or
   nozzle off?
6. Hand guide wording is generic ("the cover", "the screws that hold the extruder and hotend
   assembly"). If the spec side can verify the K2's real steps (which cover, how many screws,
   whether the hotend must come out to reach the gears), the texts are in `os/screen/src/guide.c`
   `STEPS[]`.
7. The guide's cooling step blocks Next until the nozzle reads under 50 C (the hot parts are
   opened next). There is no override. OK?
8. Move's "Motors off" was replaced by "Unlock head" (the same M84, with a confirm and the hot
   warning; plain `M84` through Moonraker when k2core is not running). OK to drop the old label?

## From the print-start builder (2026-10-18)

Root causes found for "CFS prints start with an empty toolhead and print air": (a) files from
our presets have no `T<n>` and a blank tool-change G-code, so nothing in them loads a slot;
(b) k2core's prep only built map pairs for tools the file names, so a no-`T<n>` file got no
`cfs_map` step even with `{T0: T1D}` (the missing step in the hub mount log), and it never
loaded anything; (c) a CFS cancel pulls the filament out, so the next start is empty; (d)
`cfs_action load` reported "done" for steps Klipper skipped; (e) prints started outside k2core
(no hook on this printer) were never checked. All five are addressed in os/core and os/screen;
these need the spec side or the printer:

1. Box load macros while paused: `k2core_print_load_resume` runs `BOX_ERROR_CLEAR` and the six
   `BOX_LOAD_MATERIAL_*` steps while `print_stats` is `paused`. Nothing in the spec says they are
   refused then (the box's own `BOX_TNN_RETRY_PROCESS` runs while paused), but it was never run.
   Do they run while paused, and does Creality's `RESUME` return the head to the saved position
   after the load moved it to the cut and purge positions?
2. Pausing during `START_PRINT`: k2core sends `printer.print.pause` within about a second of
   `printing`; Klipper runs PAUSE when the command in progress returns (`START_PRINT` heats,
   homes and wipes for minutes). k2core expects it to land before the file's first extrusion line.
   Does Creality's PAUSE macro behave that way (or refuse/defer while `START_PRINT`'s
   `prepare` is in progress)? Check: start a no-`T<n>` CFS file from Fluidd with an empty head.
3. Does Moonraker send `notify_gcode_response` to agent connections (k2core 1 above, still open)?
   k2core now counts them (`k2core_status.moonraker.gcode_responses`) and also reads
   `server.gcode_store` after every load step, so the check works either way. The count after one
   load answers the question.
4. The exact form of the skip line: k2core matches `skip <anything> due to error` anywhere in the
   line (with or without a `//` or `echo:` prefix) and any line starting `!!`. Is there another
   "did nothing" form the box module prints (for example after `macro_extrude_err`)?
5. Which slot is in the toolhead: the box status (klipper-extras.md 6) has no field naming it, so
   k2core only knows slots it loaded itself and trusts unknown filament as the job's slot (logged).
   Is there a box field or endpoint (`filament_state_get`?) that names the slot in the toolhead?
   Its response shape is still Q8.
6. `filament_conflict_check` is now skipped whenever `load_slot` runs, because it fails with any
   filament in the head [O]. Does it ever pass with filament in the head (what does master-server
   do: unload first?), and is anything lost by skipping it?
7. Load verification waits up to 10 s after `BOX_LOAD_MATERIAL_END` for `filament_detected` true
   (fresh query). Is 10 s enough, or does the switch settle later?
8. Rack unload (`QUIT_MATERIAL`) is not required to read empty afterwards (the rest is pulled out
   by hand, the switch may still see it). OK?
9. After a failed load while paused, k2core sets only the nozzle to 0 (`M104 S0`), leaving the bed
   on so the part stays stuck (the paused-heater timeout, 60 min, still turns everything off).
   After a successful load it sends `M109 S<the paused nozzle target>` before RESUME. Does
   Creality's RESUME reheat by itself (C17), making the M109 redundant but harmless?
10. The empty-head check pauses only when the file extrudes before any `T<n>` (or cannot be
    read). A file that selects a tool first is left to the box (observed 2026-10-10: T0 loaded
    T1D at the tool change). Right for every multi-colour file the owner prints?
11. A resume by someone else (Fluidd, the stock screen) while k2core's empty-head offer is active
    and the head still reads empty is paused again. OK, or should k2core only warn then?
