# k2cam: camera service for the K2

One static binary that replaces the stock `cam_app`, `webrtc_local`, the cloud `webrtc` streamer
and the stock timelapse capture. It reads H.264 straight from the chamber camera and serves it to
everything that wants it. The printer never encodes video: the camera does that itself.

Spec: [`../../docs/cleanroom/camera-ai.md`](../../docs/cleanroom/camera-ai.md). How it was built
and from what: [BUILD.md](BUILD.md).

```
/dev/video0 (UVC, H.264 1280x720 @ 15 fps)
     |  V4L2 mmap, one access unit per buffer
     v
   camera loop  --(hub: fan-out, keyframe cache, drops for slow clients)--+
                                                                          |
   +--------------------+-------------------+-----------------+-----------+---------+
   | WebRTC (pion)      | RTSP (gortsplib)  | HTTP            | timelapse           |
   | :8000              | :8554             | :8000           | keyframe per layer  |
   | /call/webrtc_local | rtsp://.../live   | /snapshot.h264  | -> MP4, pure Go     |
   | /whep              |                   | /stream.h264    | driven by Moonraker |
   +--------------------+-------------------+-----------------+---------------------+
```

## What works

| Need (camera-ai.md) | k2cam | Tested |
|---|---|---|
| LAN WebRTC, same endpoint (section 4) | `POST /call/webrtc_local` on 8000, body base64 of `{"type":"offer","sdp":...}`, reply base64 of `{"type":"answer","sdp":...}`, `text/plain`, CORS `*`. One round trip, all candidates in the answer. Raw JSON bodies get raw JSON back. | pion client end to end |
| Accept browser and non-browser offers (bug 5) | Standard offers from pion, aiortc, browsers. Offers whose candidates are all unresolvable `.local` names connect anyway: our answer has real addresses and we learn the browser's from its checks. Sparse offers (no fmtp, no `a=mid`) get RFC 6184 defaults filled in, and offers where Creality Print 7.3 stripped non-H.264 `a=rtpmap:` lines without cleaning the `m=video` payload type list have their orphaned payload types removed before pion parses them. No rewriting needed on the client. | `.local`-only offer, fmtp-less offer, Creality Print stripped-rtpmap offer |
| Free every session (bug 2) | Closed on DTLS close, ICE failure (5 s disconnected + 10 s), no connection within 15 s, WHEP DELETE, or eviction. At the session limit (8) the oldest never-connected session is evicted; if all are live viewers the new one gets 503. | 30 connect/disconnect cycles + 10 offers that never connect: sessions 0, file descriptors and goroutines back to baseline |
| Honest profile (bug 3) | Answers `profile-level-id=4d001f` (Main) when the offer lists Main (Chrome, pion). Offers with only Baseline/High get their own profile echoed; every common decoder plays the Main stream. | answer check |
| RTSP | `rtsp://<printer>:8554/live` (any path), TCP or UDP (8556/8557), SPS/PPS in the SDP. | gortsplib client, ffmpeg TCP and UDP |
| Snapshot | See [Stills](#stills). | ffmpeg path and no-ffmpeg path |
| Timelapse (section 7, bug 6) | Keyframes only, one per layer, MP4 at the end. See [Timelapse](#timelapse). The frames stored so far can be fetched mid-print as JPEGs ([Timelapse so far](#timelapse-so-far)). | MP4 parsed back, every sample an IDR; crash/resume; Moonraker agent flow; frames read while the recorder appends |
| Supervisor (section 3, bug 1) | Waits for the camera node, restarts on unplug, error or 5 s without frames. A driver stuck in an ioctl for 30 s makes k2cam exit so procd starts a clean process. | file-source restart; V4L2 path needs the printer |
| Touchscreen feed | `/screen/frame` and `/screen/stream`: scaled BGRA via the printer's ffmpeg, local only, 1 fps keyframes by default (about 11 % of a core, measured), opt-in capped `smooth`, decoder runs only while read. See [Screen feed](#screen-feed). | ffmpeg on the dev machine: size, letterbox, 15 fps smooth, 1 fps key, cap fallback, decoder exit |
| Status | `GET /status`: camera state and formats, measured fps, stream counters, WebRTC sessions, RTSP readers, timelapse, Moonraker link, open file descriptors. | |
| No cloud (section 8) | k2cam makes no outbound connection except to Moonraker on 127.0.0.1. No STUN, no TURN. | code review |

## Endpoints (port 8000)

| Method | Path | What |
|---|---|---|
| POST | `/call/webrtc_local` | Stock-compatible WebRTC signaling (base64 JSON) |
| POST, DELETE | `/whep`, `/whep/<id>` | WebRTC with plain SDP (WHEP draft) for OBS, go2rtc, Home Assistant |
| GET | `/status` | JSON status |
| GET | `/snapshot.h264` | Newest keyframe (SPS + PPS + IDR), at most 1.5 s old |
| GET | `/snapshot.jpg`, `/snapshot` | JPEG via the printer's `/usr/bin/ffmpeg` (one keyframe decode); 501 with a pointer to `/snapshot.h264` if no usable ffmpeg |
| GET | `/stream.h264` | Live Annex-B H.264 over HTTP (`ffmpeg -i http://printer:8000/stream.h264`), 4 clients max |
| GET | `/timelapse` | Job state, last result, finished files |
| POST | `/timelapse/start?name=`, `/timelapse/frame`, `/timelapse/finish`, `/timelapse/cancel` | Manual control |
| GET | `/timelapse/files/<name>.mp4` | Download (range requests work) |
| GET | `/timelapse/frames` | The print in progress: how many frames are stored so far (JSON). See [Timelapse so far](#timelapse-so-far) |
| GET | `/timelapse/frame/<n>.jpg[?w=]`, `/timelapse/frame/latest.jpg` | Stored frame `n` (0-based) as JPEG via the printer's ffmpeg, optionally scaled to `w` wide; 8-entry cache, one decode at a time, 429 over 2 decodes/s, 501 without ffmpeg |
| GET | `/screen/frame?w=&h=[&mode=]` | One decoded frame as raw BGRA for the touchscreen, 127.0.0.1 only. See [Screen feed](#screen-feed) |
| GET | `/screen/stream?w=&h=&fps=[&mode=]` | Framed BGRA stream for the touchscreen, 127.0.0.1 only |

Access: only clients from private ranges by default (loopback, RFC 1918, link-local, 100.64/10 for
VPNs like Tailscale, IPv6 ULA). The stock streamer took anyone (bug 7). Set `"allow": ["any"]` to
open it up, or list CIDRs. An optional `token` locks everything behind `Authorization: Bearer`,
`X-K2cam-Token` or `?token=`, but the stock clients (Creality Print, current k2ctl) don't send one,
so it's off by default.

## Stills

The camera node offers `H264`, `MJPG` and `YUYV`, each at 640x360 to 1280x720, but only one format
at a time (spec answer M5). k2cam streams H.264, so there is no JPEG straight from the camera while
it runs. A still means decoding one H.264 keyframe.

So clients get stills like this:

1. **`/snapshot.jpg`** (on the printer). The K2 ships `/usr/bin/ffmpeg` with an `h264` decoder and
   an `mjpeg` encoder (spec answer M2). With `"ffmpeg": "auto"` (the default) k2cam uses the
   `ffmpeg` in PATH, else `/usr/bin/ffmpeg`, checks once that both codecs are there, and decodes one
   keyframe per request (cached per keyframe, one decode at a time, never the stream). Fresh within
   1.5 s of the request. If no usable ffmpeg is found, the endpoint answers 501 and says to use
   `/snapshot.h264`; `/status` `snapshot.jpeg_note` says why.
2. **`/snapshot.h264`** (always). A tiny file holding one keyframe with its parameter sets. It
   decodes on its own: `ffmpeg -i snap.h264 -frames:v 1 snap.jpg`, PyAV, `cv2.VideoCapture`, or
   WebCodecs in a browser. k2eye already decodes the camera off the printer and can take stills from
   this or from its WebRTC session, with no load on the printer.
3. **RTSP or WebRTC**: any player that shows the live view can grab a frame.

Switching the camera to MJPG would give free JPEGs but no H.264 for WebRTC and RTSP, and
switching formats per snapshot would interrupt every viewer, so k2cam doesn't do either.

`main_capture.bmp` for the stock master-server is not written: k2cam runs with the stock daemons
switched off, and the AI checks moved to k2eye.

## Timelapse

What happens during a print, with no Creality daemon involved:

1. k2cam connects to Moonraker as an agent (`server.connection.identify`, type `agent`; the K2's
   Moonraker has the `extensions` component that provides this, spec answer M3). It then tries to
   register the remote methods `k2cam_timelapse_frame`, `_start`, `_finish`, `_cancel` for Klipper
   macros. **The K2's Moonraker has no `connection.register_remote_method`** (it answers -32601,
   found in the 2026-10-16 live test). k2cam logs that once, skips registration, stays connected
   (`/status` `moonraker.remote_methods: false`), and serves the same methods, plus `k2cam_status`,
   as agent requests through Moonraker's extensions component:
   `server.extensions.request {"agent": "k2cam", "method": "k2cam_timelapse_frame", "arguments": {}}`
   (k2core, k2screen or any Moonraker client can call this). `k2cam_timelapse_start` takes an
   optional `name` argument.
2. It subscribes to `print_stats`. A print starting opens a job named after the file
   (`<file>_<YYYYmmdd-HHMMSS>`). Pause and resume keep the job.
3. Frames come from the **per-layer trigger** (the default): every change of
   `print_stats.info.current_layer` (OrcaSlicer sets it with `SET_PRINT_STATS_INFO`). No macro or
   gcode change is needed. On a Moonraker with remote methods, the gcode could also call
   `K2CAM_TIMELAPSE_FRAME` (`klipper/k2cam.cfg`, `action_call_remote_method`) at an exact moment;
   once k2cam sees that call, per-layer frames stop for that print. **On the K2's Moonraker those
   macros can't reach k2cam**, so don't include `k2cam.cfg` there; the per-layer trigger and
   `server.extensions.request` are the ways in.
   Each frame is the next keyframe from the camera (it sends one a second), with SPS/PPS, appended
   to a work file plus an index and synced to disk. Two calls inside the same second store one frame.
4. `complete` renders `<timelapse_dir>/<job>.mp4`. `cancelled`, `error` or back to `standby`
   renders too (set `render_on_cancel: false` to drop those instead). The MP4 is built in Go from
   the stored keyframes: no ffmpeg, no re-encode, every sample a sync sample, 30 fps by default.
   Rendering reads one frame at a time, so a 2000-layer print doesn't need 100 MB of RAM.
5. A Moonraker agent event goes out (`notify_agent_event`, event `timelapse`, data `{"rendered":
   {...}}`) so a UI can show or fetch the file.

If k2cam or the printer restarts mid-print, the job resumes from disk (a half-written frame is
cut off). Frames stop if free space drops under 200 MB. A frame call with no job running starts
one.

**`M5001` belongs to the stock firmware.** It is already defined by a closed Creality Klipper
module (spec answer M1). Do **not** install `klipper/k2cam-m5001.cfg` while the stock modules are
loaded: a second `M5001` stops Klipper from starting. That file is only for a future Klipper
without Creality's modules. Stock-sliced files that call `M5001` keep calling the stock command,
which k2cam never sees; the per-layer trigger still records those prints.

The default output folder is the stock one, `/mnt/UDISK/timelapse`. Moonraker only lists a
`timelapse` root when the moonraker-timelapse component is loaded, so for now the files are listed
and served by k2cam (`/timelapse`, `/timelapse/files/...`). Pointing `timelapse_dir` at a folder
inside a Moonraker root makes them show in Fluidd's file manager too.

The agent never sends gcode and never moves or heats anything.

### Timelapse so far

Other programs (k2screen's progress view, k2eye, a dashboard) can look at the timelapse while
the print is still running, without waiting for the MP4. The work file already holds one
self-contained keyframe per layer (SPS + PPS + IDR), so k2cam serves those frames one at a time:

- `GET /timelapse/frames` answers

  ```json
  {"active": true, "name": "Benchy_20261017-091500", "frames": 212, "missed": 0,
   "started": "2026-10-17T13:15:00Z", "last_frame": "2026-10-17T14:02:31Z",
   "width": 1280, "height": 720}
  ```

  `active` is the live recorder; with no job running it reports the newest set of work files
  still on disk (a job being rendered, or `timelapse_keep_raw` frames), with `started` empty
  and `last_frame` the index file's mtime, else `name` empty and `frames` 0. Finished jobs
  delete their work files, so after the render this goes back to 0. `width`/`height` are read
  from the SPS of the first stored frame (cached per job); with no frame yet they are the
  configured camera size (`width`/`height`, default 1280x720).
- `GET /timelapse/frame/<n>.jpg` returns stored frame `n` (0-based) as `image/jpeg`;
  `/timelapse/frame/latest.jpg` is the newest. `?w=320` scales to that width (16 to 1280,
  height follows; a `w` at or above the picture width means the full frame, nothing is ever
  upscaled). Headers: `X-Frame-Index`, `X-Frame-Count` (frames on disk at that moment),
  `X-Frame-Job`. `latest` is `Cache-Control: no-store`; a numbered frame never changes within
  a job, so it gets `max-age=86400` plus an `ETag` of `"<job>/<n>/<w>"` (honoured for
  `If-None-Match`); a client that caches across prints should key on `X-Frame-Job` or the
  ETag, since `/frame/3.jpg` means a new picture once the next print starts. Status codes: 404
  past the end or with nothing recorded (body says `frames`), 400 for a bad `n` or `w`, 501
  with no usable ffmpeg (same rule as `/snapshot.jpg`), 503 if the decode fails, 429 with
  `Retry-After: 1` over the decode budget. Same client allow-list and token as everything
  else on 8000.

Cost: the picture is decoded by the printer's `/usr/bin/ffmpeg` exactly like `/snapshot.jpg`
(the stored bytes go to stdin, `-vf scale=<w>:-2` when `w` is given), about 100 ms of one
Cortex-A7 core per keyframe, so k2cam keeps the last 8 decoded JPEGs (by job, frame and width),
runs one decode at a time (shared with the snapshot's own decoder), and refuses with 429 when
more than 2 decodes are asked for within a second; cache hits are free and don't count. Video is
never re-encoded. A viewer paging through a print should therefore walk frames at 1 to 2 a
second, or fetch `latest` on a timer; a client that wants every frame at once should wait for
`/timelapse/files/<name>.mp4`.

Reading while recording is safe by construction: the recorder appends a frame's bytes to the
`.h264` and syncs before it appends the 12-byte index record (`timelapse.go`, `Frame`), and the
reader takes the index length at request time rounded down to whole records, so every frame it
can name is fully on disk. There is no `.bgra` variant of these frames: the screen feed's BGRA
decoder is a long-lived ffmpeg fed from the live stream, not a per-frame decode, so k2screen
should fetch the `.jpg` and decode it itself.

## Screen feed

For the touchscreen (k2screen, `os/screen`), which draws pixels and has no video decoder. Both
endpoints answer only clients on 127.0.0.1 (403 otherwise) and need no token.

- `GET /screen/frame?w=440&h=330` returns one frame: exactly `w*h*4` bytes of BGRA (byte order B,
  G, R, A; A is 255), rows top to bottom, no padding. The camera picture is scaled to fit and
  centred on black (16:9 into 440x330 gives a 440x247 picture with 41-row bars). Headers:
  `X-Width`, `X-Height`, `X-Pixel-Format: BGRA`, `X-Frame-Seq`, `X-Frame-Time`. Defaults 440x330,
  limits 16x16 to 1280x720.
- `GET /screen/stream?w=440&h=330&fps=12` sends frames as they are decoded, at most `fps` a
  second (default 15, max 30), until the client disconnects. Each frame is a 16-byte header then
  the pixels:

  | Offset | Size | Field |
  |---|---|---|
  | 0 | 4 | magic `K2SF` (ASCII) |
  | 4 | 2 | width, uint16 little-endian |
  | 6 | 2 | height, uint16 little-endian |
  | 8 | 4 | payload length = width*height*4, uint32 little-endian |
  | 12 | 4 | frame sequence number, uint32 little-endian (gaps mean skipped frames) |
  | 16 | len | BGRA pixels as above |

- `mode=key|smooth` (default `key`).
  - **`key`**: keyframes only, **one picture a second**. The default, because it is the only mode
    that fits comfortably on the K2: measured 108 ms of CPU per keyframe, about **11 % of one
    core**.
  - **`smooth`**: opt-in, for an idle printer when the owner wants moving video. Decodes every
    frame (up to 15 fps) with the deblocking filter skipped (`-skip_loop_filter all`) and ffmpeg's
    fast shortcuts (`-flags2 +fast`). It runs under a **hard CPU cap**, `screen_smooth_cpu_cap`
    (default 40 % of one core), measured from `/proc` every 2 s: the first sample over the cap
    drops that decoder to `key` for the rest of its life (`/status` says why).
  - `auto` and `full`, the names in the first version, still work as `key` and `smooth`.
- `/status` `screen.decoders` shows each decoder's size, requested and current mode, clients,
  frames and measured `cpu_percent` (Linux).

How it works: one ffmpeg child process per requested size (the printer's `/usr/bin/ffmpeg`), fed
the H.264 stream on stdin and writing scaled BGRA to stdout, on one thread at nice 10. In `key`
mode only keyframes are written to it. It starts on the first client, is shared by clients asking
the same size and mode (two at most), and stops 5 s after the last client leaves, so nothing is
decoded while nobody watches. A new client gets a picture at once from the cached keyframe. If
ffmpeg falls behind, the hub drops frames for it and it resumes at the next keyframe; k2cam's own
streaming never waits for it.

**Measured on the K2** (spec side, 2026-10-16: Cortex-A7, `/usr/bin/ffmpeg`, one thread, nice 10,
a real 10 s camera recording, 1280x720 15 fps H.264 Main, scaled to 440 wide):

| Decoding | CPU per frame | At the camera's rate |
|---|---|---|
| Keyframes only (`key`) | 108 ms per keyframe | 1 fps, about 11 % of one core |
| Every frame, full quality | 55 ms per frame | 15 fps, about 83 % of one core |

P-frames depend on the frames before them, so there is nothing in between: more than one
picture a second means decoding all 15, whatever `fps` the client asks for (`fps` only limits
copying). `smooth`'s shortcuts take some of that 83 % off but are not measured on the printer
yet. If it still runs over 40 %, the cap drops it to `key` within about 2 s; in that case the
owner can raise `screen_smooth_cpu_cap` on an idle printer, or watch the live view in a client
that decodes on its own hardware (WebRTC, RTSP).

No hardware decoder is usable: the printer's ffmpeg has `h264_v4l2m2m` compiled in but there is
no V4L2 memory-to-memory device, and the chip's video engine only has Creality's closed driver.
`/dev/video1` is the camera's metadata node, not a second stream.

## Camera lifecycle

- No hotplug hook needed: k2cam polls for the node every second. It tries
  `/dev/v4l/by-id/main-video0` (the stock link), then `/dev/video0`, and only takes a node that
  reports V4L2 capture, streaming and H.264. `"devices": ["auto"]` scans every `/dev/video*`.
- On unplug (poll error, `ENODEV`), a stall (5 s without a frame) or any V4L2 error it stops the
  stream, unmaps and frees the buffers, closes the node and starts waiting again. Viewers stay
  connected and pick the picture back up at the next keyframe.
- If the capture loop makes no progress for 30 s (a driver stuck inside an ioctl), k2cam exits
  with status 3 and procd respawns it.
- If k2cam itself dies, procd's respawn (`/etc/init.d/openk2`, owned by `system/`) restarts it.
  No Monitor.

Note for `system/`: the hotplug rule `/etc/hotplug.d/usb/60-v4l` makes the `main-video0` link
itself, then calls `auto_uvc.sh`, which starts `cam_app` (spec answers M7, S5). After
`openk2 switch`, `cam_app` must not start (it would hold the node and k2cam would see `EBUSY` and
keep retrying). If the rule is ever replaced and the link goes away, k2cam falls back to
`/dev/video0`.

## Running

```
k2cam [-config /mnt/UDISK/openk2/etc/k2cam.json] [-device /dev/video0] [-listen :8000]
      [-rtsp :8554|off] [-timelapse-dir DIR] [-moonraker ws://...|off] [-file test.h264] [-version]
```

All settings live in the JSON config ([k2cam.example.json](k2cam.example.json)); a missing file
means defaults. Logs go to stderr (procd sends them to logd).

Ports: 8000/tcp (HTTP, WebRTC signaling), 8554/tcp and 8556-8557/udp (RTSP), plus one ephemeral
UDP port per WebRTC viewer (`webrtc_udp_ports: "20000-20100"` pins a range for firewalls).

Port 8000 is the stock streamer's port, so `webrtc_local` must be stopped first (the `switch`
script does this).

## Building and testing

```
make test      # unit and integration tests, race detector on
make arm       # build/k2cam-linux-armv7, static, stripped
make run       # play the test clip locally: http://127.0.0.1:18000/ rtsp://127.0.0.1:18554/live
make vet       # host and linux/arm
```

`make run` needs no camera: `-file` plays `internal/testdata/sample.h264` (a 4 s 1280x720 15 fps
Main-profile clip with a 1 s GOP like the camera's, made with ffmpeg's test pattern).

V4L2 structure sizes for 32-bit ARM are checked when the ARM binary compiles (a wrong layout fails
the build), and the ioctl numbers are checked against the kernel header values in a test.

## Why Go with pion and gortsplib, not go2rtc

go2rtc and MediaMTX both do V4L2 to WebRTC/RTSP on ARMv7, and either would stream fine. k2cam is
built on the same libraries instead (pion/webrtc, which go2rtc uses, and bluenviron's gortsplib
and mediacommon, which MediaMTX is built on) because:

- The stock signaling (base64 JSON on `/call/webrtc_local`) isn't either one's API, so a shim
  would sit in front anyway.
- The two things that matter most here are ours to control: the per-session lifetime rules that
  fix the stock socket leak, and the timelapse with its Moonraker agent. Neither tool does the
  latter, so it would be a second process.
- One process, one config, one log, about 10 MB. ffmpeg is only used for JPEG stills and the
  touchscreen feed; streaming and timelapse need none.

The cost is owning about 4,000 lines of Go, comments included, plus 1,400 lines of tests. If a later need fits go2rtc better (two-way audio,
many cameras), k2cam's WHEP and RTSP outputs make it a drop-in source for go2rtc.

## Needs the printer

Nothing here has touched the printer. The spec side should run camera-ai.md section 10 on it:

1. **V4L2 capture on the real camera**: format negotiation, frame rate setting, one access unit per
   buffer, SPS/PPS cadence. `/status` shows formats, measured fps and profile.
2. **Hotplug**: unbind/rebind `3-1:1.0` (or the power script); k2cam should log `waiting`, then
   `streaming` again, with viewers resuming.
3. **Kill test** under procd respawn.
4. **WebRTC from every client**: k2ctl dashboard (Chrome), Safari, Firefox, k2eye, Creality Print;
   50 cycles including `.local`-only offers; `open_fds` in `/status` back to baseline.
5. **Snapshot**: `/snapshot.jpg` through `/usr/bin/ffmpeg` within 2 s, 1280x720, and its CPU cost.
6. **RTSP** in VLC and OrcaSlicer.
7. **Timelapse**: a 10-layer print with the per-layer trigger (Moonraker has the `extensions`
   agent component; whether it trusts the local agent without an API key is still to check). MP4
   plays without glitches. Do not install `k2cam-m5001.cfg`.
8. **CPU** with two viewers (target under 15 % of one core) and memory.
9. **Screen feed**: `curl -s 'http://127.0.0.1:8000/screen/stream?w=440&h=330' >/dev/null` for
   20 s, then `/status` `screen.decoders[0].cpu_percent` (expect about 11 %); the same with
   `mode=smooth` to measure the shortcuts and confirm the 40 % cap drops it to `key`; the decoder
   exits 5 s after the client leaves.
10. **Agent requests**: `server.extensions.request` with `k2cam_status` and `k2cam_timelapse_frame`.
11. **No cloud traffic** over a full print.

Open questions raised for this are in [`../../docs/cleanroom/QUESTIONS.md`](../../docs/cleanroom/QUESTIONS.md).
