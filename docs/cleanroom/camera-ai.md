# Camera, video and AI: clean-room spec

Spec side, 2026-10-15. Written by the main session from the camera spec agent's findings (that agent
was stopped before it could write this file) plus the main session's own observations earlier the
same day. Raw notes and traces stay in the spec side's private scratch folder.

## 0. Legend and sources

- **[O]** observed on the printer: processes, logs, sockets, strace, files, live WebRTC sessions.
- **[I]** inferred from a closed binary (symbol and string names only).
- **[F]** read from a firmware file: init and hotplug scripts, configs.
- **[D]** from a standard: UVC 1.5 (USB Video Class), V4L2 (Linux media API), H.264 (ITU-T H.264,
  Annex B byte stream), WebRTC (RFC 8829 JSEP, RFC 8445 ICE, RFC 5764 DTLS-SRTP, RFC 6184 H.264 RTP).
- **[M]** from open source: [libpeer](https://github.com/sepfy/libpeer) (the stock LAN streamer is
  built on it), [pion/webrtc](https://github.com/pion/webrtc), [go2rtc](https://github.com/AlexxIT/go2rtc),
  [MediaMTX](https://github.com/bluenviron/mediamtx), FFmpeg, ncnn, YOLOv5.

Hardware: Creality K2 (F021), Allwinner T113-i. Chamber camera on USB OTG port `3-1:1.0`, exposed as
`/dev/video0` and linked as `/dev/v4l/by-id/main-video0` [O][F].

## 1. Summary for the implementation team

**Replace:** `cam_app` (capture relay), `webrtc_local` (LAN WebRTC on TCP 8000), `webrtc` (cloud
P2P), and the stock AI chain (`ai_engine`, `ai_capture`, `detection`, `EMdetection`).
**Keep:** the kernel UVC driver and V4L2. The camera encodes H.264 itself, so nothing on the
printer has to encode video [O][F].

Recommended shape:

- One FOSS media service reads H.264 straight from `/dev/video0` (V4L2) and serves it: WebRTC for
  browsers, a JPEG snapshot URL, RTSP for recorders and slicers. go2rtc or MediaMTX already do this
  on ARMv7 [M]. Replace `cam_app` and `webrtc_local` as a pair, so the private frame socket between
  them doesn't need to be matched.
- Keep the stock signaling URL (`POST /call/webrtc_local` on 8000, section 4) as a compatibility
  shim, so Creality Print and k2ctl keep working during the switch.
- Drop the cloud `webrtc` service entirely.
- AI: k2eye already covers the checks off the printer (see `../vision.md`). The stock capture and
  timelapse hooks that master-server drives are the parts a replacement must still answer (section 7).

Biggest risks: master-server expects to drive capture and timelapse (M5001, section 7) through
paths not fully observed yet, and the camera's USB hotplug start (section 3) must keep working
after a camera reset.

## 2. Hardware and device nodes

| Item | Value | Tag |
|---|---|---|
| Camera bus | USB, OTG port, device `3-1:1.0` (chamber camera only on F021) | [F] hotplug script |
| Interface class | `14/1/0` = UVC video control | [F][D] UVC |
| Node | `/dev/video0`, symlink `/dev/v4l/by-id/main-video0` | [O] |
| Formats | Camera offers H.264 directly (the hotplug script checks `v4l2-ctl --list-framesizes H264`) | [F] |
| Mode in use | 1280x720 at 15 fps (F021 override of a 1920x1080 default) | [F][O] |
| Stream | H.264 Main profile, keyframe every 1 s, about 50 KB/s idle scene | [O] |
| Crop for analysis (F021) | 1152x648 centred at (640, 396) | [F] `auto_uvc.sh` |
| Second ("sub") camera | Supported by the scripts (1600x1200 at 5 fps), not fitted on this unit | [F][O] |
| Nozzle camera power | GPIO 162 via `nozzle_cam_power.sh`, chamber camera power via `chamber_cam_power.sh` | [F] see system-boot.md |
| Camera firmware | Camera-side firmware files under `/usr/share/uvc/fw`, version in `/tmp/.cam_version` and `/mnt/UDISK/creality/userdata/config/cam_version.json`, updated by `cam_ota_auto_test.sh` | [F] |

## 3. Lifecycle

| Component | Started by | Restarted by | Tag |
|---|---|---|---|
| `cam_app -i /dev/v4l/by-id/main-video0 -t 0 -w 1280 -h 720 -f 15 -c` | USB hotplug: `/etc/hotplug.d/usb/60-v4l` on `bind` of interface `14/1/0`, which runs `/usr/bin/auto_uvc.sh` with `MDEV=main-video0 ACTION=add` | Nothing. If it dies it stays down until the camera is re-plugged or the script is run again | [F][O] |
| `webrtc_local` | First by `auto_uvc.sh`, together with `cam_app` | Monitor, about 10 s after it exits | [F][O] |
| `webrtc <device-id> <server-index>` | `/etc/init.d/webrtc` (S97). Server index from `user_info.deploy_setting` in the system config, observed 2 | Monitor runs `/etc/init.d/webrtc restart` about 11 s after it exits | [F][O] |
| `ai_engine <cam> <mode>` | master-server, once per check | not resident | [O] |

`cam_app` options: `-i` input node, `-t` main (0) or sub (1) camera, `-w`/`-h` size, `-f` frame
rate, `-c` (purpose not confirmed, evidence gap) [I][O].

A replacement must: start when the camera appears (keep using the hotplug hook, or watch for the
node), restart itself if it exits (the stock `cam_app` has no supervisor, a bug: section 9), and not
depend on Monitor.

## 4. LAN WebRTC (`webrtc_local`, TCP 8000)

Already used by k2ctl and k2eye. Full detail of what our client does is in `../vision.md`.

**Signaling** [O]:

- `POST http://<printer>:8000/call/webrtc_local`, `Content-Type: text/plain`.
- Body: base64 of a JSON object `{"type":"offer","sdp":"<sdp>"}`. Reply: base64 of
  `{"type":"answer","sdp":"<sdp>"}`. One round trip, no trickle (the answer carries all candidates).
- No authentication. Replies carry `Access-Control-Allow-Origin: *`.

**Media** [O]: one video m-line, sendonly from the printer, H.264 payload types 96 and 102. The answer
advertises `profile-level-id=42e01f` (Baseline) although the stream is Main profile, so a strict
receiver may need to ignore the profile mismatch [O][D].

**Offer shape it accepts** [O]: the stock streamer answers any offer, but only runs its own ICE
connectivity checks, and so only starts DTLS, when the offer looks like a browser's:
component-1 IPv4 host candidates with the trailing `generation 0 network-cost 999` fields,
`a=ice-options:trickle`, and a short ufrag/password (4 and 24 characters work). `.local` (mDNS)
candidates must be swapped for the client's real address before sending, or the session never
connects.

**Failure and cleanup** [O]: sessions that connect, and sessions whose ICE fails after starting
(about a 7 s timeout), are cleaned up. Sessions whose ICE never starts (for example an offer with an
unresolvable `.local` candidate) are never cleaned up: each keeps 2 UDP and 2 listening TCP sockets
until the process restarts. The process seen on 2026-10-15 held 21 such sessions (85 sockets). Bug,
section 9.

**Replacement requirements:** serve the same endpoint and formats on 8000 for compatibility. Accept
standard browser offers including trickle-less ones from non-browser clients (pion, aiortc). Time out
and free every session. Optionally add authentication on non-LAN interfaces.

## 5. Frame hand-off between `cam_app` and the streamers

`cam_app` reads H.264 from V4L2 and pushes each access unit to the streamers over a local socket,
`/tmp/delivery_socket100` [O]. Each message is one Annex-B access unit (starts with a start code)
behind a small fixed header. The header begins with a 32-bit little-endian length and a 32-bit
little-endian value 10000, then zero bytes up to the start code [O] strace. Exact header length and
the meaning of the second field: evidence gap Q3.

A replacement that swaps `cam_app` and `webrtc_local` together does not need this socket. Only
needed if one stock half is kept.

## 6. Cloud streaming (`webrtc`)

- Runs as `webrtc <device-id> <server-index>` [O].
- Signaling over secure WebSocket to `api.crealitycloud.com`, path
  `/api/cxy/ws/webrtc/signal/push/<device-id>`. Development hosts are also present [I].
- Purpose: remote viewing from Creality Cloud and the app.

Replacement: none. Drop it. Remote viewing for the owner goes through his own VPN or k2eye.

## 7. Stock AI, capture and timelapse

**Checks** [O][I]:

- master-server runs `ai_engine <cam> <mode>` for each check, modes 0 to 7. The models are ncnn
  YOLOv5 files under `/usr/lib/yolov5` [I][O].
- During a print: one check every 20 s or so [O].
- At print start: one mode 4 check, then 18 foreign-object checks (mode 1) about 3 s apart [O].
- The frame being judged is written to `/mnt/UDISK/ai_image/main_capture.bmp` (1280x720, 24-bit,
  top-down) [O].
- Switches on the device socket: `aiSw`, `aiDetection`, `aiPausePrint`, `aiFirstFloor` [O].
- Results feed master-server's fault handling (pause, popups): see core-ui.md.

**Uploads** [O][I]: photos are queued in `/mnt/UDISK/ai_upload/` (names like
`F021-ywjc-<progress>-<ms>.jpg`, "ywjc" being foreign-object detection), and records go to
`pipe-*.json` files that `log_main` uploads (network-cloud.md). `extras/load_ai.py` in Klipper holds
code that posts photos to a fixed private address on Creality's network, 172.23.88.101:38765 [F].

**Timelapse** [O][I]: the gcode `M5001` asks for one frame, appended to
`/mnt/UDISK/timelapse/main_output.h264`. At the end of the print master-server turns the file into an
mp4 with ffmpeg. The capture file mixes P-frames in with the keyframes, which likely causes visible
glitches (bug, section 9).

**Replacement requirements:**

- Keep `M5001` working (a Klipper macro or a Moonraker timelapse component that grabs a keyframe or
  a JPEG per layer) [M] moonraker-timelapse.
- Write `main_capture.bmp` only if the stock master-server is still running and expects it.
- AI checks run off the printer through k2eye. An on-printer option later: an open YOLO-family model
  trained on public print-failure data, never Creality's models.
- No uploads anywhere unless the owner turns it on.

## 8. Cloud traffic from this layer

| Host | Protocol | From | What | Tag |
|---|---|---|---|---|
| `api.crealitycloud.com` | WSS | `webrtc` | Cloud video signaling, per device | [I] |
| `devdata.cxswyjy.com` | HTTPS | `log_main` (fed by AI records) | AI and device data upload | [I] |
| ident.me, ipecho.net and similar | HTTP(S) | `log_main` | Public IP lookups | [I] |
| 172.23.88.101:38765 | HTTP | `load_ai.py` | Photo posting to a Creality internal address | [F] |

## 8b. Measured costs and a stock start pitfall (added 2026-10-16) [O]

- Software H.264 decode on this CPU (ffmpeg, one thread, 720p Main from the camera, scaled to 440
  wide): 55 ms per frame when decoding every frame (15 fps = about 83 % of one core), 108 ms per
  keyframe with `-skip_frame nokey` (1 fps = about 11 %). `h264_v4l2m2m` is compiled into ffmpeg
  but there is no V4L2 memory-to-memory device. The video engine (`/dev/cedar_dev`) is only usable
  through Creality's closed libraries. `/dev/video1` is a metadata node, not a second stream.
- Stock start pitfall: `auto_uvc.sh` reads the camera's firmware version (`cam_util -i <node> -g`,
  line `FwVersion: <maker>_<date>...`) and writes `/tmp/.cam_version` with `manufactory`,
  `cur_version`, `newest_fw_path`, `can_update`. If the camera is busy at that moment the file
  lacks `manufactory`, and `cam_app` exits at once with "get object manufactory failed!" in
  `/mnt/UDISK/creality/userdata/log/cam_app.log`. The persistent copy is
  `/mnt/UDISK/creality/userdata/config/cam_version.json`. Fix seen to work: camera free, remove
  `/tmp/.cam_version` and the `/var/run/main-video0*.pid` files, run `auto_uvc.sh` add again.

## 9. Bugs to fix, not copy

1. `cam_app` has no supervisor: if it exits, video stays down until a camera re-plug [O].
2. `webrtc_local` never frees sessions whose ICE never starts: about 4 sockets each, unbounded [O].
3. The SDP answer claims Baseline (42e01f) for a Main-profile stream [O].
4. Monitor's respawn leaves `/var/run/main-video0_webrtc_local.pid` pointing at a dead PID [O].
5. The streamer accepts only browser-shaped offers and depends on clients rewriting mDNS candidates
   [O]. A replacement must accept standard offers.
6. Timelapse capture mixes P-frames into a keyframe file [O].
7. Signaling has no authentication and allows any origin [O].
8. A 0-byte `main_capture.h264` is left in `/mnt/UDISK/ai_image` at every start [O].

## 10. Test plan

Run each on the stock stack first as the baseline.

1. Hotplug: unbind and rebind the camera (or power-cycle it via its GPIO script). The service comes
   back with no manual step.
2. Kill test: kill the media service. It is back within 10 s, without Monitor.
3. LAN WebRTC: the k2ctl dashboard (Chrome), Safari, Firefox, k2eye (pion) and Creality Print all
   connect through `POST /call/webrtc_local`. 50 connect/disconnect cycles, including offers with
   unresolvable `.local` candidates. Socket count afterwards back to baseline (`ls /proc/<pid>/fd`).
4. Snapshot: JPEG within 2 s of request, 1280x720, at most 2 s old.
5. RTSP: VLC and OrcaSlicer's camera view (if configured) play the stream.
6. Timelapse: `M5001` on 10 layers gives a playable mp4 with no glitches.
7. CPU: under 15 % of one core while streaming to two clients (the camera does the encoding).
8. Cloud: with the replacement running, no connections to the hosts in section 8 (`/proc/net/tcp`
   over a full print).

## 11. Open questions (hardware)

1. How master-server asks for a capture and for timelapse frames (needs a print with timelapse and
   AI on, while strace runs on `cam_app` and master-server).
2. Purpose of `cam_app -c`.
3. Exact header layout on `/tmp/delivery_socket100` (length, meaning of the value 10000).
4. Answered 2026-10-16 [O]: the node offers MJPG, YUYV and H264 at 640x360, 640x480, 800x600 and
   1280x720, one format at a time. The printer also has `/usr/bin/ffmpeg` with h264 and mjpeg
   decoders and an mjpeg encoder. `M5001` is already defined by a closed module, so a replacement
   must not define it again while the stock modules are loaded.
5. Whether anything else reads `/mnt/UDISK/ai_image/main_capture.bmp` besides `ai_engine`.

## 12. Evidence

All 2026-10-15, idle printer (`print_stats.state` = `complete`) unless noted.

- Process args, ports, socket counts: `ps`, `/proc/<pid>/fd`, `netstat` [O].
- Hotplug and `auto_uvc.sh` contents: read on the printer [F].
- Frame socket: short strace of `cam_app` during a session [O].
- WebRTC behavior: live sessions from k2eye (pion) and the k2ctl dashboard, plus offers shaped
  different ways [O].
- Lifecycle: the camera spec agent stopped `webrtc_local` twice, `webrtc` once and `cam_app` once
  while idle and timed the respawns. `cam_app` had to be started again by hand with the same
  command `auto_uvc.sh` uses [O].
- AI cadence, capture file and uploads: file timestamps during the 2026-10-15 SSD-adapter print [O].
- Cloud hosts: names found in the binaries [I], not contacted.
