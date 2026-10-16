# Clean-room specs for the K2 software stack

These docs describe what every closed part of the Creality K2 (F021) software does, from the outside, so
open replacements can be written later by people who never look at Creality's code. This folder is the
spec half only. Nothing here is a replacement yet.

Started 2026-10-15 on firmware with Klipper `09faed31-dirty`, OpenWrt 21.02-SNAPSHOT, Linux 5.4.61.

## Permission

The owner of this printer (Justin, sworrl) authorized a clean-room rewrite of its software on
2026-10-15, for interoperability and a free-software replacement. Nothing excluded. Creality's own
answer to GPL source requests for these parts was that they can only provide compiled files.

## The rules

**Spec side (these docs).** We may watch anything the printer does: running processes, files, ports,
logs, IPC, timings, strings and symbol names in the binaries, and what happens when we use the public
interfaces. The specs only write down behavior and interfaces: purpose, lifecycle, paths, ports,
message and field names, file formats, timings, errors. Every fact says how it was seen and when.
Guesses are marked "inferred".

**What never goes in a spec:** copied code, pseudo-code translated from disassembly, decompiled
listings, copied assets or AI models, secrets (keys, tokens, passwords, certs), or the printer's serial
number (written `<device-id>`).

**Source tags** (from the `cleanroom_spec` skill) on every fact: **[O]** observed on the printer
(logs, processes, traffic, Moonraker queries), **[I]** inferred from a closed binary (symbol and
string names), **[F]** read from a firmware or config file, **[D]** from a standard or datasheet,
**[M]** from mainline or open source (Klipper, Moonraker, OpenWrt, libpeer, LVGL).

**Verify gate.** Anything a replacement depends on (a handshake, an IPC message a daemon must
answer, a gcode sequence) is confirmed on the printer before it's written as fact. What couldn't be
confirmed is listed as an evidence gap in [QUESTIONS.md](QUESTIONS.md).

**Paper trail.** [LOG.md](LOG.md) records who saw what and when. [STATUS.md](STATUS.md) says which
spec sections are done, so building can start early. After each replacement, the spec side runs a
similarity check (structure, naming, constants, comments, step order, data layout) and records it.

**Implementation side (later).** Works only from these docs and public sources (upstream Klipper,
Moonraker, OpenWrt, protocol RFCs). Never from Creality binaries, disassembly, or this folder's
evidence scratch files.

The Creality binaries we analyzed are NOT in this repo and never will be.

## The stack

| Layer | Parts | Open? | Spec |
|---|---|---|---|
| Board firmware | Mainboard MCU (Klipper based), toolhead and leveling MCUs, closed-loop motor drivers, CFS | Klipper parts open, Creality's prtouch and RS-485 objects ship prebuilt, motor and CFS boards closed | [system-boot.md](system-boot.md) (inventory only) |
| Linux and boot | OpenWrt, procd, init scripts, swupdate, partitions | Mostly open, Creality scripts | [system-boot.md](system-boot.md) |
| Klipper host extras | box (CFS), motor_control, prtouch v1/v2/v3, serial_485, filament_rack, auto_addr, mymovie | Closed `.so` modules inside GPL Klipper | [klipper-extras.md](klipper-extras.md) |
| Creality daemons | master-server, display-server, audio-server, Monitor, the IPC between all of them | Closed | [core-ui.md](core-ui.md) |
| Network and cloud | web-server (80, 9999, 9998, 8443), app-server, upgrade-server, wifi-server, device_manager, log_main, mdns, wipe_data, adbd | Closed (adbd and mdns are stock tools) | [network-cloud.md](network-cloud.md) |
| Camera and AI | cam_app, webrtc_local, webrtc (cloud), ai_capture, ai_engine, detection, EMdetection, timelapse | Closed | [camera-ai.md](camera-ai.md) |
| Open parts we keep | Klipper core, Moonraker, nginx, Fluidd | Open | not needed |

## What is closed, exactly

Creality's own GPL repo for the K2 ([CrealityOfficial/K2_Series_Klipper](https://github.com/CrealityOfficial/K2_Series_Klipper))
ships the same closed pieces we found on the printer:

- `klippy/extras/box_wrapper`, `motor_control_wrapper`, `prtouch_v1/v2/v3_wrapper`, `serial_485_wrapper`,
  `filament_rack_wrapper` as compiled `.cpython-39.so`, and `klippy/mymodule/mymovie` the same way.
- `src/prtouch_v2.o`, `src/prtouch_v3.o` and `klippy/chelper/serial_485_queue.o` as prebuilt objects.

Everything else in `/usr/bin` that Creality wrote has no source at all. The full process list on an
idle printer (2026-10-15):

| Process | Started by | Notes |
|---|---|---|
| master-server, audio-server, wifi-server, app-server, display-server, upgrade-server, web-server, Monitor | `/etc/init.d/app` (procd, START=99) | The core set. Monitor watches the rest. |
| cam_app `-i /dev/v4l/by-id/main-video0 -t 0 -w 1280 -h 720 -f 15 -c` | init | Camera capture |
| webrtc_local, webrtc `<device-id> 2` | `/etc/init.d/webrtc` | LAN and cloud camera streaming |
| ai_engine | spawned per check | Exits when done |
| device_manager, log_main, wipe_data, mdns | their own init scripts | |
| klippy.py, klipper_mcu, moonraker.py, nginx | init | Open source |
| dropbear, adbd, ntpd, logd, netifd, wpa_supplicant, udhcpc, ubusd, dbus-daemon | init | OpenWrt and stock tools |
| k2ctl | `/etc/init.d/k2ctl` | Ours, not stock |

Listening ports: 22 dropbear, 80/8443/9998/9999 web-server, 4408 nginx (Fluidd), 5037 adbd, 7125
Moonraker, 8000 webrtc_local, 5353 mdns, and ours: 8085 and 443 k2ctl.

## Findings so far

- **ADB is open on the network.** `adbd` listens on `0.0.0.0:5037`. Not changed yet (specs only).
- **webrtc_local leaks UDP sockets.** About 80 sockets stay bound from finished camera sessions.
- **The stock AI queues plate photos for Creality's cloud** (`/mnt/UDISK/ai_upload`). See
  [../vision.md](../vision.md).
- **Creality's "open source" K2 repo is not complete.** The closed modules above ship only compiled,
  inside a GPL-3.0 project. Public threads about it:
  [Creality forum](https://forum.creality.com/t/where-are-the-required-to-be-released-sources-for-crealitys-modifications-to-klipper-the-k2/30019),
  [CrealityOfficial discussion #126](https://github.com/orgs/CrealityOfficial/discussions/126),
  [Klipper discourse](https://klipper.discourse.group/t/creality-k2-plus-and-gpl-violations/22402/2).

## Order of work

Goal: the whole printer on free software, with as little risk as possible, printing from any FOSS
slicer (mainline OrcaSlicer first).

1. Specs for every layer (in progress).
2. Userland first, Klipper untouched: networking with Creality's cloud cut off, web-server (so Creality
   Print still works if wanted), the touchscreen, master-server, Monitor, camera and AI, updates.
   Each replacement installs with a one-command revert to stock.
3. FOSS slicers: Orca and others print over Moonraker. Add what the K2 needs on top: CFS slot mapping
   for multi-color jobs, metadata and thumbnails, a mainline Orca printer profile.
4. Klipper extras (motors, CFS, probing) last, in shadow mode beside the stock module, compared on real
   prints, switched over only on the owner's go.
5. Board firmware is out of scope.

Replacements are written by people (or agents) who only read this folder and upstream open source.
