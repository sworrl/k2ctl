# Division-of-labor log

Who saw what, and when. The implementation side must be able to show it only had this folder and
public sources.

## Spec side ("dirty room")

| Date | Who | Saw | Wrote |
|---|---|---|---|
| 2026-10-15 | Main session (Claude, for the owner) | Live printer over SSH, process list, ports, Klipper module names, strings in `display-server` (earlier, `re/`), the stock AI capture files, Creality's public GPL repo | README.md |
| 2026-10-15 | Spec agent: system | Init scripts, partitions, update image headers, MCU firmware file names, configs | system-boot.md |
| 2026-10-15 | Spec agent: network and cloud | web-server, app-server, upgrade-server, wifi-server, device_manager, log_main, mdns, wipe_data, adbd: strings, symbols, live sockets, logs | network-cloud.md |
| 2026-10-15 | Main session | Camera agent's findings and its private notes (option list, hotplug script, frame socket trace) | camera-ai.md |
| 2026-10-15 | Spec agent: camera and AI | cam_app, webrtc_local, webrtc, ai_* binaries and files | notes only, stopped before writing |
| 2026-10-15 | Spec agent: core and screen | master-server, display-server, audio-server, Monitor, IPC | core-ui.md |
| 2026-10-15 | Spec agent: Klipper extras | closed `.so` modules' names, Python front files, klippy.log, Moonraker objects | klipper-extras.md |

Raw material (binary copies, traces) stays in the spec side's private scratch folder and is never
copied here or into the repo.

## Implementation side ("clean room")

Each builder adds a row when it starts, with this statement: "I read only `docs/cleanroom/` and
public sources (listed). I did not read Creality binaries, disassembly, `re/`, or the spec side's
scratch material."

| Date | Builder | Component | Public sources used | Statement |
|---|---|---|---|---|
| 2026-10-16 | Implementation agent (for sworrl) | `os/system/` (openk2 install/switch/revert, init script, deploy, tests) | OpenWrt procd/rc.common/UCI/hotplug docs, Moonraker web API docs, Klipper status reference, glibc NSS manual, proc(5), iproute2/busybox `ip`, iptables, ShellCheck. Also k2ctl's own `deploy/deploy.sh` and `deploy/k2ctl.init`. Details in `os/system/BUILD.md` | I read only `docs/cleanroom/` and public sources (listed). I did not read Creality binaries, disassembly, `re/`, or the spec side's scratch material. (Once, by mistake, a directory listing of the session scratchpad showed file names; no file there was opened.) |
| 2026-10-16 | Implementation agent (for sworrl) | `os/core/` (k2core: Moonraker agent, print prep, safety, faults, Wi-Fi, system, device-socket compat, tests) | Moonraker external API docs (agents, extensions, identify, notifications), upstream Klipper docs (API_Server, G-Codes, Command_Templates), hostap wpa_cli, IEEE 802.11i PBKDF2 vector, RFC 8018, gorilla/websocket (RFC 6455), OpenWrt UCI, Go stdlib. Also os/README.md, os/system scripts, k2ctl's own Go code for style. Details in `os/core/BUILD.md` | I read only docs/cleanroom/, os/ and public sources. I did not read Creality binaries, disassembly, re/, or the spec side's scratch material. |
| 2026-10-16 | Builder: screen (k2screen) | `os/screen/` | LVGL 9.2.2 (github.com/lvgl/lvgl) and its docs, cJSON 1.7.18, Moonraker docs (moonraker.readthedocs.io: websocket JSON-RPC, printer objects, file API, agent events), Klipper status reference (print_stats, virtual_sdcard, motion_report, toolhead, gcode_move), Linux fbdev and evdev headers, RFC 6455, zig 0.13 | I read only `docs/cleanroom/`, `os/README.md`, `os/core/API.md`, `os/media/README.md` and public sources (listed; later also ARM NEON intrinsics, Linux fbdev pan/vsync ioctls, TJpgDec), plus k2ctl's own code for the features to port (`web/src/components/ModelCard.tsx`, `FlatView.tsx`, `JobCard.tsx`, `LibraryCard.tsx`, `web/src/api.ts`, `web/src/styles.css`, `internal/api/*.go`, `internal/jobs/jobs.go`, `internal/state/state.go`, flag list in `cmd/k2ctl/main.go`, `web/src/gcode.worker.ts`). I did not read Creality binaries, disassembly, `re/`, `docs/touchscreen-ui.md`, or the spec side's scratch material. |
| 2026-10-16 | Builder: camera (k2cam) | `os/media/` | Linux V4L2 UAPI (videodev2.h) and docs, ITU-T H.264, RFC 6184, RFC 8829, RFC 8445, RFC 5764, WHEP draft, ISO BMFF/avcC, Moonraker docs (agent API, remote methods, objects.subscribe), Klipper docs (action_call_remote_method, print_stats), pion/webrtc, bluenviron gortsplib and mediacommon, abema/go-mp4, gorilla/websocket, golang.org/x/sys, go2rtc/MediaMTX READMEs (comparison). Details in `os/media/BUILD.md`. | I read only `docs/cleanroom/` and public sources (listed). I did not read Creality binaries, disassembly, `re/`, or the spec side's scratch material. |
| 2026-10-16 | Builder: slicer | `os/slicer/` (OrcaSlicer, PrusaSlicer, Cura profiles, check_gcode.py) | OrcaSlicer source and profiles at commit 109d09e (resources/profiles/Creality*, src/libslic3r GCode.cpp, GCodeWriter.cpp, PrintConfig.cpp, Preset.cpp, PresetBundle.cpp, src/slic3r/Utils/OctoPrint.cpp and Moonraker.cpp, scripts/orca_profile_tool.py, .claude/skills/orca-profiles docs, PR template) and its nightly profile validator; PrusaSlicer source at 30ef591 (PrintConfig.cpp, GCode.cpp, GCodeWriter.cpp); Cura at 5bea2f8 (fdmprinter/fdmextruder definitions, creality_k1max, StartSliceJob.py, CreateThumbnail.py); Moonraker docs (octoprint_compat) and metadata.py; GitHub pages of Cura2MoonrakerPlugin and Cura-OctoPrintPlugin. Details in `os/slicer/BUILD.md` | I read only `docs/cleanroom/klipper-extras.md` (sections 1, 6, 17-19), `docs/cleanroom/core-ui.md` (gcode validation and thumbnail notes), `os/README.md`, the tails of `LOG.md` and `QUESTIONS.md` (to add to them) and public sources (listed). I did not read Creality binaries, disassembly, `re/`, or the spec side's scratch material, and did not connect to the printer. |
| 2026-10-16 | Builder: screen (k2screen), bug fixes | `os/screen/` (progress ring at 100 %, full repaint at start-up and on SIGCONT, dismissible k2core fault banner with Clear/Close and hiding a finished print's faults once a new print starts, two-line file names in the Files list; fake printer `--done` case and shots) | LVGL 9.2.2 source (`lv_arc.c`, `lv_draw_sw_arc.c`, `lv_draw_arc.c`, `lv_label.c` long-dot logic, `lv_text_get_size`), POSIX sigaction(2) and signal-safety(7), timegm(3) | I read only `os/` (`os/screen/`, `os/core/API.md`, `os/core/internal/faults/codes.json` for the fault codes the fake printer sends) and `docs/cleanroom/LOG.md` (to add this row), plus public sources (listed). I did not read `re/`, `docs/touchscreen-ui.md`, Creality binaries or disassembly, and did not connect to the printer. |
