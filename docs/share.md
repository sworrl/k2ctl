# Share my print status

A one-way, opt-in feed from the printer to a small relay you host, and a widget for your
website that shows the fun part of a print: the model growing as a wireframe, the camera
picture, the timelapse so far, progress and time left. Nothing personal leaves the LAN and
nothing can come back: the relay has no path to the printer and no control endpoints.

```
 printer LAN                                  your web host                    anyone's browser
 ┌───────────┐  UDP + TCP, outbound only ┌──────────────────┐  HTTPS, read only  ┌────────────┐
 │ k2ctl     │ ────────────────────────▶ │ k2share (relay)  │ ◀───────────────── │ widget.js  │
 │ publisher │  sealed datagrams + blobs │ stores the latest │  GET status / pics │ on your    │
 └───────────┘  (encrypted, signed)      │ per channel       │  (optional view key)│ site       │
```

k2ctl stays LAN-only as before (README: no auth, no ports forwarded). The publisher is the one
thing that talks out, it only talks to the relay you paired, and it only sends the allow-listed
fields below. Turn it off and the relay keeps the last picture until you clear it.

## Pairing

On the relay host: `k2share channel new --name "The Means"` prints a pairing link, once:

```
k2share2://status.example.com:8787/c_3fX9...#K_Qm7p...
```

- `status.example.com:8787` is where the listener takes the feed: UDP and TCP on that port.
- `c_...` is the channel id: 16 random bytes, base64url, 22 chars. It is in the widget URL, so
  it is not a secret, but it is unguessable.
- `K_...` is the channel key: 32 random bytes, base64url. It encrypts the feed (below). The relay
  keeps it (it has to decrypt), k2ctl keeps it in `share.json` (0600), never in `/api/status`;
  `GET /api/share` shows only whether one is set.

Paste the link into the dashboard (Share page), the desktop app, or `POST /api/share/link`. That
is the whole pairing: nothing is copied from the printer to the server. On its first contact the
printer sends a `hello` carrying its own Ed25519 public key (generated on the printer, the private
half never leaves it) inside the encrypted stream; the relay pins that key to the channel. From
then on every message must be signed by it, so even someone holding the channel key (a hacked
relay, a sniffed public key) cannot forge a frame. To move a channel to another printer, revoke
and pair again.

`--private` also mints a view key `v_...`: the widget URL then carries it as `#k=v_...` (the
fragment never reaches a server log) and the relay serves the channel only with it. Without it
the channel is readable by anyone who has the id, which is what a public website widget wants.
The embed snippet also carries the printer's public key (`data-pubkey`), so the widget verifies
every signature itself: a compromised relay can show nothing the printer did not sign.

## The feed: sealed datagrams and sealed blobs

The printer pushes; the relay only listens. There is no TLS on this leg and none is needed: every
message is encrypted and authenticated with XChaCha20-Poly1305 under a session key derived from
the channel key, and signed with the printer's Ed25519 key. Small, frequent things (the status
heartbeat, job start and end) go as UDP datagrams, so a lost packet costs nothing and silence is
a signal in itself. Big things (the toolpath, pictures) go over one TCP connection per blob to
the same port, sealed the same way, because a 2 MB toolpath over UDP would mean rewriting TCP.

Keys. `K` is the 32-byte channel key. The publisher picks a random 16-byte session id `S` when it
starts and derives `Ks = HKDF-SHA256(K, salt = S, info = "k2share-v2 session")`. The nonce of
message `seq` is the 24 bytes `S || seq` (seq a big-endian u64, strictly increasing within the
session, starting at 1), so no nonce ever repeats and a replay is a lower seq. A new session
starts with a signed `hello`; after it, datagrams from the old session are dropped.

Datagram, at most 1200 bytes:

```
"K2S2"  u8 ver=2  u8 type  channel id (16)  session S (16)  seq (u64 BE)    = 46 bytes, plaintext, the AEAD associated data
XChaCha20-Poly1305( Ks, nonce = S || seq, aad = header, plaintext = body || Ed25519 signature(64) )
```

The signature covers `header || body`. The relay decrypts with `Ks` (it recomputes it from `K`
and `S`), then verifies the signature with the pinned key (or, for the first `hello` of a channel
with no key yet, with the key inside the hello, which it then pins).

The `ack` (type 7) goes the other way under the same `Ks`, so it must not reuse a nonce the
printer used: its nonce is `S || (seq with the top bit set)` and it carries no signature (the
relay has no signing key and an ack grants nothing). `internal/share/wire` implements all of
this for both sides (`SealDatagram`/`OpenDatagram`, `SealAck`/`OpenAck`, `SealBlob`/`OpenBlob`).

Types and bodies (JSON, UTF-8):

| type | body | when |
|---|---|---|
| 1 `hello` | `{"pubkey": "<32 bytes base64url>", "printer": "k2ctl", "version": "...", "caps": ["udp","tcp"]}` | session start; repeated every 60 s so a listener restarted later still learns the session |
| 2 `status` | the allow-listed status object below | every 2 s while printing or paused, every 20 s otherwise, and on every change |
| 3 `job_start` | `{"job": <u32 job seq>, "model": {"layers": N, "height_mm": H}, "filament": [...]}` | a print starts; also clears the previous job's blobs on the relay |
| 4 `job_end` | `{"job": <u32>, "state": "complete" \| "cancelled" \| "error"}` | a print ends |
| 5 `bye` | `{}` | the publisher is turned off or k2ctl stops cleanly |
| 6 `blob_ready` | `{"job": <u32>, "kind": "path" \| "camera" \| "lapse", "n": <frame>, "id": "<blob id>", "size": <bytes>, "sha256": "<hex>"}` | after a blob was stored over TCP, so a listener that missed the TCP side can ask for it to be resent |
| 7 `ack` (relay to printer) | `{"seq": <last seq seen>, "lost": <count>}` | every 10 datagrams and after every hello: the publisher learns UDP works and how lossy it is |

Blob over TCP: `PUT /p/{id}/blob/{blob id}` on the same host:port (plain HTTP, no TLS), headers
`X-K2S2-Session: <S base64url>`, `X-K2S2-Seq: <seq>`, `X-K2S2-Kind: path|camera|lapse`,
`X-K2S2-Index: <frame n, lapse only>`, `X-K2S2-Job: <job seq>`, body =
`XChaCha20-Poly1305(Ks, nonce = S || seq, aad = BlobAAD, plaintext = bytes || signature(64))` with

```
BlobAAD = "blob" || channel id (16) || S (16) || seq (u64 BE) || u8 len(kind) || kind || index (u32 BE) || job (u32 BE)
```

and the signature over `BlobAAD || bytes`. The seq is drawn from the same counter as the
datagrams. The relay answers 204, 401 (bad seal, bad signature, or a replay), 409 (unknown
session: send a hello first), 413 (over the caps), 400 (a blob id that does not match the
content), 404 (no such channel). Blob ids are the first 16 bytes of the SHA-256 of the
plaintext, base64url, so a resend is idempotent. Because a blob arrives later than the datagrams
sent after it (an 8 MB path takes a while), the replay rule for a blob is not "seq above the last
datagram" but "seq above the blob it replaces" (same session), which is what a replay violates.
A blob whose job is older than the channel's current job is dropped (204, nothing stored); one
with a newer job switches the channel to that job (the `job_start` was lost) and clears the old
blobs first. A `status` blob (the TCP fallback) is counted on the shared seq like a datagram.

When UDP cannot get through (no `ack` within 30 s of a hello, twice), the publisher sends the
datagram bodies as blobs of kind `status` instead, one per heartbeat, over TCP. It keeps trying
UDP once a minute.

## What the listener knows about liveness

The relay keeps, per channel: the pinned public key, the current session, the last seq, the
last heartbeat time, the loss count (gaps in seq), and the current job seq. It derives a
`link` for the viewers:

| `link` | meaning | widget shows |
|---|---|---|
| `live` | a valid message in the last 10 s (30 s when the last status was not printing or paused: an idle printer heartbeats every 20 s) | the live view |
| `stale` | 10 to 60 s since the last valid status | the last picture, "last seen 25 s ago" |
| `lost` | over 60 s, no `bye` | the last picture dimmed, "printer offline since 14:02" |
| `ended` | `job_end` received, still hearing heartbeats | the finished state (progress 100 % or the reason) |
| `off` | `bye` received, or 10 minutes of silence | "sharing is off" |

The widget treats seq gaps as lost packets (shown only in its debug line), never as an outage.
Pictures and the path carry the job seq they belong to: a blob for an older job is dropped, so a
new print never shows the last print's camera picture.

Anything a listener receives that it cannot decrypt, verify, or that replays an old seq is
dropped and counted, never stored. Bodies are capped (status 16 KB, camera 400 KB, path 8 MB,
lapse frame 400 KB).

## What is published (the allow-list)

`status.json`, at most every 5 s while printing and every 60 s otherwise, only when changed:

| field | type | from |
|---|---|---|
| `seq` | int | increments per publish |
| `updated` | RFC3339 UTC | publish time |
| `state` | `idle` `printing` `paused` `complete` `cancelled` `error` | print_stats |
| `progress` | 0..100, one decimal | M73 when the file has it, else bytes |
| `layer`, `total_layers` | int, 0 when unknown | print_stats.info |
| `elapsed_s`, `time_left_s` | int | print_duration, the blended estimate (k2core's) |
| `nozzle_c`, `bed_c`, `chamber_c` | int | temperatures, rounded |
| `filament` | `[{"type": "PLA", "color": "#1e88e5"}]` | the file's header, per tool |
| `model` | `{"layers": N, "height_mm": 10.0}` | the toolpath |
| `has_path`, `has_camera`, `lapse_frames` | bool, bool, int | what else is on the relay |

Never published: file names, job titles, the printer's host name, IP, serial or firmware,
costs and prices, the ledger, CFS slot names, Klipper objects, free-text errors, timestamps of
when a job started (only elapsed and left), positions.

`path.bin`: the toolpath as `internal/toolpath` encodes it (doc.go): extrusion segments in
0.01 mm, layer, tool, feature type, byte offset; colours and feature names; no header text.
Published once per job, gzip, under 8 MB (decimated to 300 000 segments). The widget draws
segments up to the current progress.

`camera.jpg`: k2cam's `/snapshot.jpg` scaled to 640 wide, every 15 s while printing, only when
`include_camera` is on. It is the room behind the printer as well as the print: it is off until
you turn it on.

`lapse/<n>.jpg`: k2cam's `/timelapse/frame/<n>.jpg?w=640`, each new frame once, one every 2 s
at most, when `include_lapse` is on.

A new job (`job_start`, or a blob tagged with a newer job) clears `path.bin`, `camera.jpg` and
`lapse/` on the relay. The relay also keeps its own `inventory` of what it actually holds (below),
separate from the publisher's signed `has_path`/`has_camera`/`lapse_frames`.

## Relay API (`cmd/k2share`)

Ingress is the sealed feed above: UDP datagrams and `PUT /p/{id}/blob/{blob id}` on the feed
port (`-feed :8787`, plain). The relay re-applies the status allow-list after decrypting: unknown
keys are dropped. A `job_start` clears the previous job's path, camera and lapse. There is no
other way to write.

View, served on the web port (`-listen :8788`, behind Caddy or nginx with TLS, or `-tls-cert`
/`-tls-key`), public or with `?k=<view key>` / `X-View-Key`, per-IP token bucket 10 r/s burst 30:

| path | notes |
|---|---|
| `GET /c/{id}/status.json` | the last status plus `link` (live, stale, lost, ended, off), `last_seen` (RFC3339), `job` (seq), `lost` (seq gaps), `ended` (the job_end state while heartbeats continue), `pubkey`, `inventory` (`has_path`, `has_camera`, `lapse_frames` = highest index + 1, `lapse_first` = lowest index still stored, `path_etag`, `camera_etag`: what GET will return), `sig` (the printer's signature of that status, base64url) and `signed` (the exact bytes it signed, base64url: the 46-byte header + body for a datagram, `BlobAAD` + body for a TCP status blob) so the widget can verify; `Cache-Control: no-store`, `ETag` = the relay's status counter plus the link state (the link moves with the clock), 304 on `If-None-Match` |
| `GET /c/{id}/key` | `{"pubkey": "<base64url>"}`, the pinned printer key (the embed snippet carries it too); 404 before the first hello |
| `GET /c/{id}/camera.jpg` | 404 when none; `ETag` by content; `Last-Modified` for the widget's live dot |
| `GET /c/{id}/path.bin` | the bytes exactly as the printer sealed them (the signature covers them), so a gzip path is sent raw with `X-K2S2-Encoding: gzip` and the widget inflates it after verifying (`DecompressionStream`); `?inflate=1` asks for the transparent `Content-Encoding: gzip` form instead, for a browser without an inflater, which then cannot verify; `ETag` by content |
| `GET /c/{id}/lapse.json` | `{"frames": N, "first": F, "job": J}` (frames F..N-1 exist; older ones were evicted) |
| `GET /c/{id}/lapse/{n}.jpg` | `Cache-Control: max-age=86400` (a frame never changes within a job; the job sequence is in the ETag) |

Every blob GET carries `X-K2S2-Sig` and the fields of its `BlobAAD` as `X-K2S2-Session`,
`X-K2S2-Seq`, `X-K2S2-Kind`, `X-K2S2-Index`, `X-K2S2-Job`, so the widget can rebuild the signed
bytes; they are in `Access-Control-Expose-Headers`.
| `GET /c/{id}/events` | SSE: `status` events with the JSON, 25 s keepalive; the widget uses it when available and polls every 5 s otherwise |
| `GET /widget.js` | the embeddable widget, self-contained (three.js vendored), `Cache-Control: max-age=3600` |
| `GET /widget/{id}` | a full page with the widget, for a link or an iframe; its favicon is `/k2ctl-icon.png` |
| `GET /k2ctl-icon.png` | the k2ctl app icon (128 px, embedded in the binary): the widget page's favicon and the badge the widget shows beside "verified", `Cache-Control: max-age=86400` |
| `GET /healthz` | 200 |

CORS: `Access-Control-Allow-Origin: *` on `/c/*`, `/widget.js` and `/k2ctl-icon.png` (read-only, public data).
Nothing under `/c/` or `/widget` ever accepts a POST. The relay does not log client IPs by
default (`-log-ips` turns it on for abuse debugging).

Storage: `<data>/channels/<id>/{channel.json, status.json, camera.jpg, path.bin, lapse/NNNN.jpg}`,
written atomically (temp file + rename), at most 600 lapse frames and 64 MB per channel (oldest
lapse frames go first; a blob that cannot fit even then is 413). `channel.json` (0600) holds the
name, the channel key `K` (the relay has to decrypt with it), the SHA-256 of the optional view
key, the pinned printer key, and the session state (session id, last seq, last seen, loss count,
job seq, ended/bye flags), saved on every accepted message so a restarted relay cannot be fed a
replay. `status.json` is the allow-listed status plus `sig` and `signed`.

Blobs are stored with their signature next to them (`camera.jpg.sig`, `path.bin.sig`,
`lapse/NNNN.jpg.sig`: a small JSON with the signature and the session, seq, kind, index and job
it covers) and served with the `X-K2S2-*` headers above, so the widget can verify them.

Run: `k2share serve -feed :8787 -listen :8788 -data /var/lib/k2share -public-url https://status.example.com`
with the web port behind Caddy or nginx with TLS (or `-tls-cert`/`-tls-key`), and UDP + TCP 8787
open to the printer's network. `-trust-proxy` keys the rate limit by `X-Forwarded-For` behind
your own proxy. `k2share channel new|list|clear|revoke` (`clear` forgets the session and the
pictures but keeps the pairing; `revoke` deletes the channel). `k2share demo` runs the relay
with a fake printer in-process (cmd/k2share/README.md).

## Widget

`widget.js` finds every `<div data-k2share="https://status.example.com/c/c_3fX9...">` (plus
optional `data-view="model|camera|lapse|auto"`, `data-key` for a private channel, `data-theme`,
`data-key-from-hash` to take the view key from the page's `#k=`, which the relay's own
`/widget/{id}` page uses, and `data-debug` for the link state and lost count in the footer)
and renders, in the dashboard palette:

- a header: progress ring, "Layer 12 / 50", time left, state pill, the filament colours
- Model: three.js wireframe of `path.bin`, drawn to the current progress, slow orbit, the K2
  bed grid, the last layer glowing
- Camera: the still, refreshed when its ETag changes, with a "live" dot that fades when the
  picture is older than a minute
- Lapse: the frames so far looping at 6 fps with a hold on the newest
- `auto` cycles the three every 12 s; a tap or click switches

It keeps a `<canvas>` at the host element's size, uses `prefers-reduced-motion`, and never
loads anything from a third-party origin: three.js is inside `widget.js`.

Embed:

```html
<div data-k2share="https://status.example.com/c/c_3fX9..." data-pubkey="<printer key, base64url>"
     style="width:100%;aspect-ratio:16/9"></div>
<script src="https://status.example.com/widget.js" defer></script>
```

With `data-pubkey` the widget verifies the Ed25519 signature of every status and blob (WebCrypto
where the browser has Ed25519, a vendored verifier otherwise) and shows a small "verified" mark;
anything that fails is not shown. The header is driven by the status body inside `signed`, not
by the relay's copy; the relay-observed fields (`link`, `last_seen`, `job`, `inventory`) are
taken as they are. Without `data-pubkey` the widget trusts the relay. On a page without
`crypto.subtle` (plain `http://` other than localhost) nothing can be verified: the widget then
shows the status and marks it "unverified (no WebCrypto)" rather than claim otherwise.

## k2ctl side

- `GET /api/share` → `{enabled, relay_host, channel_id, has_key, pubkey, include_camera,
  include_lapse, include_model, status_interval_s, camera_interval_s, running, transport
  (udp|tcp|""), last_publish, last_ack, last_error, seq, lost, job, sent: {status, camera, lapse,
  path}}`. `pubkey` is the printer's Ed25519 key for the embed snippet's `data-pubkey`; the
  channel key is never returned.
- `POST /api/share` with `enabled`, `include_*` or the intervals to change them; `enabled` is
  refused (409) until a relay is paired
- `POST /api/share/link {"link": "k2share2://host:port/c_...#K_..."}` pairs (stores the relay
  host, channel id and channel key), `DELETE /api/share/link` forgets them and turns sharing off
  (the relay keeps the last picture until `k2share channel clear`)
- `POST /api/share/test` opens the session if needed, sends a status now and reports the result
- `GET /api/timelapse/frames`, `GET /api/timelapse/frame/{n}.jpg?w=`, `GET /api/camera/snapshot.jpg?w=`
  proxy k2cam (same allow-list as the rest of k2ctl: the LAN), for the desktop app and the dashboard

Settings live in `share.json` next to `profiles.json` (0600): the pairing, the switches and the
printer's signing key, made on first use and never sent anywhere. The publisher runs inside
k2ctl (`internal/share/publish`), one goroutine that wakes every second: a hello at session start
and every 60 s, a status every `status_interval_s` while printing (10x that idle) and on any
change, a camera still every `camera_interval_s` when `include_camera` is on, one new timelapse
frame per 2 s when `include_lapse` is on, the toolpath once per job when `include_model` is on.
Relay errors back off 30 s, then 2 min, then 10 min, and show in `last_error`.
