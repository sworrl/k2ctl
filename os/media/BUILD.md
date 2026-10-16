# Building k2cam, and what it was built from

Written 2026-10-16, author sworrl.

## Clean-room statement

k2cam was written only from:

- this repo's clean-room docs: `docs/cleanroom/camera-ai.md` (the camera spec), `os/README.md`,
  and for context `docs/cleanroom/README.md`, `LOG.md`, `QUESTIONS.md`, plus the camera-related
  passages of `system-boot.md`, `core-ui.md` and `network-cloud.md` (hotplug script names, the
  `main_timelapse.pid` note, timelapse remote method names, the `:8000` signaling note);
- public sources, listed below.

Nothing else was read: no Creality binaries, disassembly or strings, nothing under `re/`, nothing
in the spec side's scratch folders (`/private/tmp/claude-*`), and nothing on the printer. The
printer was not logged into; on-printer testing is left to the spec side.

Later the same day the spec side answered the camera questions in `docs/cleanroom/QUESTIONS.md`
("Answers", M1 to M7). Those answers changed: the M5001 guidance (stock module owns it, per-layer
trigger is the default, `k2cam-m5001.cfg` must not be installed with the stock modules), the
ffmpeg lookup (falls back to `/usr/bin/ffmpeg`, which has the needed codecs), the camera format
notes (H264, MJPG, YUYV, one at a time) and the hotplug-link note.

After the first live test on the printer (2026-10-16, done by the spec side: real camera
streamed, `/snapshot.jpg` in 0.7 s, WebRTC compat worked with k2eye) two changes followed:

- The K2's Moonraker has the `extensions` component but not `connection.register_remote_method`
  (-32601). Registration failure is no longer fatal; k2cam stays connected and answers the same
  methods (plus `k2cam_status`) as agent requests forwarded by `server.extensions.request`.
- A local-only BGRA screen feed for k2screen (`/screen/frame`, `/screen/stream`), decoded by the
  printer's ffmpeg. After the spec side measured decode cost on the K2, `key` (1 fps) became the
  default and `smooth` an opt-in mode under a 40 % CPU cap. Numbers are in README, "Screen feed".

## Public sources

| Source | Used for |
|---|---|
| Linux UAPI `linux/videodev2.h` (kernel 5.4) and the V4L2 API docs (kernel.org) | V4L2 structures, ioctl numbers, mmap streaming |
| `asm-generic/ioctl.h` | ioctl request encoding |
| ITU-T H.264, Annex B and section 7 | NAL unit types, access unit boundaries, SPS layout for profile-level-id |
| RFC 6184 | H.264 RTP payload, `profile-level-id`, `packetization-mode` defaults |
| RFC 8829 (JSEP), RFC 8445 (ICE), RFC 5764 (DTLS-SRTP) | Offer/answer and session behavior |
| draft-ietf-wish-whep | `/whep` endpoint |
| ISO/IEC 14496-12 and -15 (via mediacommon) | MP4 and avcC sample format |
| Moonraker docs: web API, "Agent API", `connection.register_remote_method`, `connection.send_event`, `printer.objects.subscribe` | The timelapse agent |
| Klipper docs: `action_call_remote_method`, `print_stats` (`info.current_layer`) | Macros and layer triggers |
| moonraker-timelapse (public project) | The idea of a per-layer frame macro, named in camera-ai.md section 7 |
| [pion/webrtc](https://github.com/pion/webrtc) v4.2.4 | WebRTC stack (MIT) |
| [bluenviron/gortsplib](https://github.com/bluenviron/gortsplib) v4.16.2 | RTSP server (MIT) |
| [bluenviron/mediacommon](https://github.com/bluenviron/mediacommon) v2.4.1, [abema/go-mp4](https://github.com/abema/go-mp4) v1.4.1 | MP4 writer (MIT) |
| [gorilla/websocket](https://github.com/gorilla/websocket) v1.5.3 | Moonraker websocket (BSD-2) |
| golang.org/x/sys v0.35.0 | Linux syscalls (BSD-3) |
| go2rtc and MediaMTX docs and READMEs | Comparison only (see README, "Why Go with pion and gortsplib") |

## Toolchain

- Go 1.23.4 at `~/.local/opt/go/bin/go`, `GOTOOLCHAIN=local`, `GOPATH=~/.cache/k2os-go`.
- Version pins follow from Go 1.23: pion/webrtc v4.2.5 and later pull pion/dtls releases that need
  Go 1.24, so v4.2.4 is used; gortsplib v4.16.3 is an empty "deprecated, use v5" stub, so v4.16.2
  is the last real v4. Moving to Go 1.24+ allows newer pion and gortsplib v5.
- `go.sum` pins every module. `GOFLAGS=-mod=readonly` in the Makefile keeps builds from changing it.

## Build

```
make deps    # once, downloads modules into ~/.cache/k2os-go
make test    # go test -race ./...
make arm     # build/k2cam-linux-armv7
```

The ARM build is `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '-s -w'`:
a static, stripped ELF for the T113 (Cortex-A7, hard float), no libc needed. Size on 2026-10-16:
10,682,520 bytes.

## Test results (2026-10-16, macOS host)

All packages pass with the race detector (`make test`):

| Package | Covers |
|---|---|
| h264x | Annex-B splitting, access unit grouping on the sample clip (60 frames, 4 keyframes, Main), parameter set insertion, AVCC size |
| hub | GOP burst to new viewers, slow viewer drop and keyframe resync, NextKey, camera generation reset |
| camera | file source, restart after failure, device list, fourcc, ioctl numbers against the kernel header values (64-bit; 32-bit sizes are compile-time checks) |
| webrtcsrv | offer normalisation; pion client end to end over base64 JSON; `.local`-only offer connects; sparse offer answered; bad bodies 400; raw JSON; WHEP POST/DELETE; limit and eviction; 30 connect/disconnect cycles + 10 never-connecting offers with sessions, fds (8 = 8) and goroutines (7 = 7) back to baseline |
| rtspsrv | DESCRIBE with SPS/PPS, SETUP/PLAY over TCP, packets flow, reader released |
| snapshot | no-encoder 501 path; JPEG via ffmpeg under 2 s and under 2 s old; one decode per keyframe |
| timelapse | job to MP4 parsed back (every sample an IDR, 30 fps), crash with half-written frame then resume, bare frame auto-starts, cancel cleans up, no camera, safe job names |
| screen | 440x330 BGRA frame size and letterbox bars, key mode is the default and gives about 1 fps, smooth gives 15 fps and drops to key over the CPU cap (fake CPU clock), `auto`/`full` aliases, shared decoder per size, two-size limit, decoder and ffmpeg exit after the last client |
| moonraker | a Moonraker without remote methods (-32601): stays connected, answers start/frame/finish/status forwarded by `server.extensions.request`, -32601 for unknown methods; fake Moonraker: identify, 4 remote methods, subscribe; print start opens the job; layer frames; macro takes over; pause/resume keeps the job; complete renders and sends the agent event; reconnect |
| api | screen feed local-only (LAN client 403), no token needed locally, frame byte count, stream header parsing and fps pacing, decoder stops after the client leaves; private-range access control (LAN and VPN allowed, internet 403), CORS preflight, token, snapshot endpoints, timelapse HTTP flow and download, path traversal refused |

Re-run after the spec answers (M1 to M7) and again after the live-test changes: all 10 packages
pass with `-race`.

Screen feed CPU, measured on the K2 by the spec side (Cortex-A7, one thread, nice 10, real
720p15 recording scaled to 440 wide): every frame 55 ms each (about 83 % of a core at 15 fps),
keyframes only 108 ms each (about 11 % at 1 fps). So `key` (1 fps) is the default and `smooth`
is opt-in under a 40 % measured cap. These numbers replace the earlier estimate scaled from the
dev Mac. No hardware H.264 decoder is usable on the K2.

Manual checks against the binary playing the test clip: ffmpeg pulled RTSP over TCP and UDP and
`/stream.h264` cleanly; `/snapshot.jpg` gave a 1280x720 JPEG; an HTTP timelapse of 5 frames gave
an MP4 ffmpeg decodes with no errors.
