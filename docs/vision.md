# k2eye: let AI look at the printer

k2eye gives Claude, Antigravity (agy), or a vision model running on your own box a secure way to see
the K2's camera and judge how the print is going. It can also watch a print on its own and pause it
when the models agree it's failing.

It runs on a computer next to the printer (the Mac mini here), NOT on the printer. API keys and CLI
logins stay off the printer, and the printer has no video decoder anyway.

> [!CAUTION]
> k2eye listens on `127.0.0.1` only by default, so only this computer can reach it. Every request
> needs a token. If you open it to the LAN, give it a cert (see [Security](#security)). Do NOT forward
> it to the internet. Camera frames of your house and a pause button are not something to put online.

## Contents

- [What you get](#what-you-get)
- [Install](#install)
- [Using it from Claude Code and agy](#using-it-from-claude-code-and-agy)
- [Providers: Claude, Gemini, both, or local](#providers-claude-gemini-both-or-local)
- [The watcher](#the-watcher)
- [Checks](#checks)
- [Security](#security)
- [HTTP API](#http-api)
- [Clean-room notes on the printer's own AI](#clean-room-notes-on-the-printers-own-ai)
- [How the camera is read](#how-the-camera-is-read)
- [Troubleshooting](#troubleshooting)

## What you get

| Piece | What it does |
|---|---|
| **Camera frames** | A JPEG of what the camera sees right now, from the live WebRTC stream (needs ffmpeg) or from the printer AI's own last capture (works without ffmpeg, only during a print). |
| **MCP server** | Tools for Claude Code, agy, Claude Desktop or anything else that speaks MCP: `camera_snapshot`, `printer_status`, `analyze_print`, `watch_events`, `watch_configure`, `pause_print`. |
| **Vision checks** | Print health, first layer, plate clear, nozzle blob. Each one returns the same strict verdict (`ok`, `warn`, `fail`, `unknown`) with issues and a confidence, whatever model answered it. |
| **Watcher** | Checks the camera on a timer during a print, does a first-layer check early on, notifies you on warn/fail, and can pause the print after repeated confident fails. Off by default. |
| **Tokens and audit** | Every client gets its own token with only the scopes it needs. Every request is logged. |

## Install

On the Mac or a Linux box that can reach the printer:

```bash
make eye-install          # same as deploy/k2eye/install.sh
```

That builds `k2eye` into `~/.local/bin`, writes `~/.config/k2eye/config.json` (watcher OFF, nothing
that costs money), makes a token each for Claude Code and agy, starts the daemon at login (launchd on
macOS, systemd on Linux), and registers the MCP server with `claude` and `agy` if they're installed.
Running it again is safe, it keeps what's there.

> [!WARNING]
> **macOS:** the first time the daemon reaches the printer, macOS asks to let k2eye find devices on
> the local network. Allow it (System Settings > Privacy & Security > Local Network). If you miss the
> prompt, the log fills with `no route to host`.

You need **ffmpeg** for live frames (`brew install ffmpeg`, `apt install ffmpeg`, or a static build in
`~/.local/bin`). Without it k2eye falls back to the printer's own capture.

Check it works:

```bash
k2eye snap /tmp/k2.jpg                 # one frame, no daemon needed
k2eye analyze -check print claude      # one verdict from Claude, printed as JSON
```

## Using it from Claude Code and agy

After the install both CLIs have a `k2eye` MCP server. Just ask:

- "look at the printer camera, how's the print doing?"
- "run a first layer check with both claude and gemini"
- "turn on the print watcher, every 3 minutes, pause if it fails"

To add it somewhere else by hand (Claude Desktop, another machine's agent):

```bash
k2eye token add desktop view,analyze > ~/.config/k2eye/desktop.token && chmod 600 ~/.config/k2eye/desktop.token
# stdio, any MCP client that launches a command:
k2eye mcp -token-file ~/.config/k2eye/desktop.token
# or straight over HTTP: POST http://127.0.0.1:8090/mcp with "Authorization: Bearer <token>"
```

Tokens made by the installer can look and analyze, but NOT pause the print or change the watcher. If
you want an agent to be able to pause, give it a token with `control` too.

## Providers: Claude, Gemini, both, or local

Set in `~/.config/k2eye/config.json` under `providers`. The installer writes these:

| Name | Kind | Uses | Key |
|---|---|---|---|
| `claude` | `claude-cli` | The `claude` CLI (Claude Code), model `haiku` | None, uses your Claude login |
| `gemini` | `agy-cli` | The `agy` CLI (Antigravity), model `gemini-3.8-flash-low` | None, uses your agy login |
| `claude-api` | `anthropic` | Anthropic API, `claude-haiku-5-5` | `ANTHROPIC_API_KEY` |
| `gemini-api` | `gemini` | Gemini API, `gemini-flash-latest` | `GEMINI_API_KEY` |
| `local` | `openai` | Any OpenAI-compatible server with vision: Ollama, llama.cpp, LM Studio, vLLM. Default `http://127.0.0.1:11434/v1`, `qwen2.5vl:7b` | None (or set one) |

"Both" is just asking for two providers at once: `"default_providers": ["claude", "gemini"]`, or per
call. They answer in parallel and the `policy` merges them:

- `all` (default): fail only if every provider that answered says fail. Fewer false stops.
- `any`: the worst answer wins. More alarms, fewer misses.

A provider that errors or can't tell doesn't vote. The answer still shows its error.

Keys never go in the config file. Use `key_env` (an environment variable), `key_cmd` (a command that
prints the key, like a vault or `gcloud` call), or `key_file` (a file only you can read).

The CLI providers are slow (Claude ~1 min, agy ~2 min a frame on the Mac mini) and count against your
plan's limits. The API and local kinds are much faster. For a local model, start Ollama, pull a vision
model, and add `"local"` to the providers you use.

## The watcher

Off by default. Turn it on from an agent ("turn on the print watcher") or in the config:

```json
"watch": {
  "enabled": true,
  "interval_s": 180,
  "providers": ["claude"],
  "policy": "all",
  "first_layer": true,
  "pause_on_fail": false,
  "fail_streak": 2,
  "min_confidence": 0.7,
  "notify": true
}
```

While a print runs it does one `first_layer` check around layer 2 to 4, then a `print` check every
`interval_s`. Warn and fail pop a desktop notification and keep the frame. With `pause_on_fail` on, it
pauses through k2ctl after `fail_streak` fails in a row, each at `min_confidence` or better. It never
spends a model call while the printer is idle.

## Checks

| Check | When | Looks for |
|---|---|---|
| `print` | Any time during a print | Spaghetti, a part knocked loose, blob on the nozzle, layer shift, corners lifting, thin extrusion |
| `first_layer` | First 1 to 3 layers | Squish, adhesion, gaps, lines peeling or dragged, curling corners |
| `bed_clear` | Before a print | Anything on the plate the nozzle could hit. The PEI texture is NOT debris. |
| `nozzle` | Toolhead in view | Plastic building up around the nozzle or heater block, filament wrapped on it |

The prompts tell the model where the camera sits (low at the front, looking across the plate), what the
printer says about the job, and the exact JSON to answer with. They're in
`internal/vision/checks/checks.go`.

## Security

- **Tokens.** `k2eye token add <name> <scopes>` prints a token once. Only its SHA-256 is stored
  (`tokens.json`, 0600). Comparison is constant time. Revoke with `k2eye token revoke <name>`.
- **Scopes.** `view` (frames, status, past verdicts), `analyze` (run models, rate limited per token,
  60 an hour by default), `control` (pause, watcher settings). MCP clients only see the tools their
  token allows.
- **Header only.** Tokens in the URL are refused, they end up in logs.
- **No CORS.** A web page in your browser can't read k2eye's replies.
- **Local by default.** `listen` is `127.0.0.1:8090`. To use it from another machine set `listen` to
  the LAN address and `tls_cert`/`tls_key` (the k2ctl Let's Encrypt cert works). k2eye warns if it's
  listening beyond localhost without TLS.
- **Audit log.** `~/.config/k2eye/audit.jsonl`: time, token name, address, path, status. No bodies,
  no tokens.
- **Model CLIs are boxed in.** The frame goes in a private temp folder. Claude Code gets the Read tool
  only, with Bash, Edit, Write and the web tools denied. agy runs in plan mode.
- **Pausing needs `confirm: true`** and the `control` scope.

k2ctl itself (on the printer) is still LAN-only with no auth, same as before. k2eye only talks to it
for status, the capture, and pause.

## HTTP API

All routes but `/healthz` need `Authorization: Bearer <token>`.

| Method | Path | Scope | What it does |
|---|---|---|---|
| GET | `/v1/frame.jpg?w=&source=` | view | A frame. `source` is `auto`, `live` or `printer`. Headers say the source and age. |
| GET | `/v1/status` | view | Job, temps, errors, the printer's own AI switches, camera and watcher state |
| GET | `/v1/checks` | view | The checks and providers available |
| GET | `/v1/events?n=` | view | Latest verdicts, newest first |
| GET | `/v1/events/{id}/frame.jpg` | view | The frame a warn/fail verdict was based on |
| POST | `/v1/analyze` | analyze | `{"check", "providers", "policy", "source"}`, all optional |
| GET, POST | `/v1/watch` | view, control | Watcher settings and state |
| POST | `/v1/pause` | control | `{"confirm": true}` |
| POST | `/mcp` | any | MCP, JSON-RPC 2.0 |

```bash
T=$(cat ~/.config/k2eye/claude.token)
curl -s -H "Authorization: Bearer $T" http://127.0.0.1:8090/v1/frame.jpg -o now.jpg
curl -s -H "Authorization: Bearer $T" -d '{"check":"first_layer","providers":["claude","gemini"]}' http://127.0.0.1:8090/v1/analyze
```

## Clean-room notes on the printer's own AI

The K2 has its own "AI" detection. We didn't copy it, decompile it, or reuse its models. These notes
are only what it does, seen from outside on firmware with Klipper `09faed31` (2026-10-15). k2eye's
checks were written from them.

What the printer shows:

- **Switches** on the device socket (port 9999), visible in k2ctl's `/api/status` under `device` and in
  k2eye's `stock_ai`: `aiSw` (AI on), `aiDetection` (failure detection), `aiPausePrint` (pause when it
  finds one), `aiFirstFloor` (first layer check). On this printer: 1, 1, 1, 0.
- **Capture.** While a print runs, the frame it judges is written to
  `/mnt/UDISK/ai_image/main_capture.bmp`, a 1280x720 24-bit BMP, about every 20 s.
- **Checks run per job.** A checker process starts with the print id and the current layer as
  arguments and exits when it's done. It isn't a long-running service.
- **Plate check before the print.** Files named `F021-ywjc-0.00-<ms>.jpg` show up in
  `/mnt/UDISK/ai_upload/` at the start of a job: 11 frames, about 3 s apart, at 0 % progress. `ywjc`
  is pinyin for 异物检测, "foreign object detection". The folder name says these are queued to go up to
  Creality's cloud.
- **Other names on the touchscreen:** waste chute detection, flow calibration by camera, first layer
  detection, AI pause print on/off.

What k2eye does with that:

| Stock feature | k2eye |
|---|---|
| Foreign object on the plate before a print | `bed_clear` check (on demand, the watcher doesn't run it) |
| Failure (spaghetti) detection | `print` check on a timer |
| First layer detection | `first_layer` check once at layer 2 to 4 |
| AI pause print | `pause_on_fail` after `fail_streak` confident fails |
| Waste chute detection | Not covered, the chamber camera can't see the chute |
| Flow calibration by camera | Not covered |

k2ctl serves the stock capture as `GET /api/camera/capture.jpg` (`?w=` to scale), with
`X-Capture-Age` in seconds. Between prints it goes stale, and the header says so.

> [!NOTE]
> The stock AI uploads plate frames to Creality's cloud. If you'd rather it didn't, turning `aiSw` off
> on the touchscreen stops the stock detection. k2eye then still works from the live stream, but the
> printer capture won't update.

## How the camera is read

The printer only offers H.264 over WebRTC on port 8000, with one HTTP round trip for signaling. k2eye
opens a session with pion (Go), keeps the frames since the last keyframe, and when you ask for a still
it hands that run to ffmpeg, which decodes it and writes the newest frame as JPEG. The session closes
after 90 s without requests, so the printer isn't streaming to us all day.

One gotcha cost an evening: the printer's WebRTC stack (libpeer, `cname:pear`) answers pion's normal
offer and then never does its half of the ICE checks, so DTLS never starts. It only works when the
offer looks like Chrome's: component-1 candidates only, IPv4, short ICE credentials, Chrome's extra
candidate fields and `ice-options:trickle`. See `browserish()` in `internal/vision/camera/camera.go`.

## Troubleshooting

**`no route to host` in `~/Library/Logs/k2eye.log` (macOS).** Local Network permission. Allow k2eye
in System Settings > Privacy & Security > Local Network. If it isn't listed, rebuild with
`make eye-install`: macOS needs the binary's LC_UUID to track the permission, and only the external
linker writes one, which the installer uses.

**Frames say `stale`.** The printer isn't streaming (WebRTC failed) and the printer capture is old
because nothing is printing. Check `k2eye snap -source live /tmp/x.jpg`.

**`agy: ... Individual quota reached`.** Your Antigravity plan's limit. The other providers still vote.

**`analyze limit reached`.** The per-token hourly cap. Raise `limits.analyze_per_hour`.

**Restart the daemon.** macOS: `launchctl kickstart -k gui/$(id -u)/com.falcontechnix.k2eye`.
Linux: `systemctl --user restart k2eye`.
