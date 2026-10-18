# k2share

The relay and widget for "share my print status" ([docs/share.md](../../docs/share.md)).
The printer pushes a sealed feed to a small server you host; your website embeds one
script that shows the model growing, the camera picture, the timelapse so far, progress
and time left. The relay never connects to anything: it listens, stores the latest, and
serves it read-only.

```
printer ──UDP + TCP 8787 (sealed)──▶ k2share ◀──HTTPS (Caddy) ── browsers / widget.js
```

## Build

```sh
go build -o k2share ./cmd/k2share
```

Pure Go, standard library plus `golang.org/x/crypto` (XChaCha20-Poly1305, HKDF). The
widget (`internal/share/relay/widget/widget.js`) is embedded in the binary; it is a
checked-in esbuild bundle of the widget source and three.js, regenerated with
`go generate ./internal/share/relay/widget` when the source changes (needs
`web/node_modules`). Nothing is built at run time and nothing is fetched from a CDN.

## Install on a Linux box behind Caddy

```sh
sudo useradd -r -s /usr/sbin/nologin k2share
sudo install -m 755 k2share /usr/local/bin/
sudo install -d -o k2share -g k2share -m 700 /var/lib/k2share
```

`/etc/systemd/system/k2share.service`:

```ini
[Unit]
Description=k2share print status relay
After=network-online.target

[Service]
User=k2share
ExecStart=/usr/local/bin/k2share serve -feed :8787 -listen 127.0.0.1:8788 -data /var/lib/k2share -public-url https://status.example.com -trust-proxy
Restart=on-failure
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/var/lib/k2share
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

Open UDP and TCP 8787 to the printer's network (that leg is encrypted and signed; it
needs no TLS). Keep 8788 local and put Caddy in front of it:

```caddyfile
status.example.com {
	encode zstd gzip
	reverse_proxy 127.0.0.1:8788
}
```

Caddy sets `X-Forwarded-For`, which `-trust-proxy` uses for the per-client rate limit
(10 requests/s, burst 30). Without a proxy drop `-trust-proxy`, or use `-tls-cert` and
`-tls-key` to serve HTTPS directly. `GET /healthz` answers 200 for a monitor.

## Channels

```sh
sudo -u k2share k2share channel new -name "The Means" -public-url https://status.example.com
```

prints, once, the pairing link for the printer, the widget page URL and the embed snippet:

```
pairing link, paste it into k2ctl's Share page (it is shown once):

  k2share2://status.example.com:8787/c_3fX9...#K_Qm7p...
```

`-feed-host host:port` overrides the feed address in the link (default: the public URL's
host and port 8787). `-private` also mints a view key `v_...`: the widget shows the channel
only with it (`data-key`, or `#k=v_...` on the widget page).

```sh
k2share channel list            # id, name, link state, last seen, job, private, pinned printer key
k2share channel clear  c_...    # forget the session, pictures and path; keep the pairing
k2share channel revoke c_...    # delete the channel and everything in it
```

On its first contact the printer sends its Ed25519 public key inside the encrypted feed
and the relay pins it; `channel list` shows it. From then on only that printer can write
to the channel. To move a channel to another printer, revoke and pair again.

## Embed

```html
<div data-k2share="https://status.example.com/c/c_3fX9..."
     data-pubkey="<printer key from 'k2share channel list'>"
     style="width:100%;aspect-ratio:16/9"></div>
<script src="https://status.example.com/widget.js" defer></script>
```

The div can be as narrow as 320 px. Optional attributes:

| attribute | effect |
|---|---|
| `data-view="model\|camera\|lapse"` | one view instead of cycling every 12 s (a click or tap switches either way) |
| `data-key="v_..."` | the view key of a private channel |
| `data-pubkey="..."` | verify every status and picture against the printer's key and show a "verified" mark; anything that fails is not shown |
| `data-theme="light"` | light palette |
| `data-debug` | show the link state and lost-packet count in the footer |

`https://status.example.com/widget/c_3fX9...` is a full page with just the widget, for a
link or an iframe (`#k=v_...` carries a view key; the fragment never reaches the server).

The widget loads everything from the origin in `data-k2share` and nothing else: three.js
and the Ed25519 verifier are inside `widget.js`, there are no web fonts, and no third-party
request is ever made. It honours `prefers-reduced-motion` (no orbit, no cycling, the newest
timelapse frame only). With `data-pubkey` it verifies with WebCrypto where the browser has
Ed25519 and with a small bundled verifier otherwise; on a plain `http://` page (no
`crypto.subtle`) it cannot verify and says so instead of claiming it did.

## Privacy: what is and is not stored

Stored per channel, under `<data>/channels/<id>/` (the data dir should be `0700`):

- `channel.json` (0600): name, the channel key `K` (the relay must decrypt with it), the
  SHA-256 of the view key if any, the pinned printer public key, the current session id,
  last seq, last-seen time, loss count, job seq.
- `status.json`: the last status after the allow-list (state, progress, layer counts,
  elapsed and time left, three temperatures, filament type and colour per tool, model
  layers and height) plus the printer's signature and the exact bytes it signed.
- `path.bin` (as sent, usually gzip), `camera.jpg`, `lapse/NNNN.jpg`, each with a `.sig`
  next to it (the signature and the session/seq/kind/index/job it covers). At most 600
  frames and 64 MB per channel; the oldest frames go first. A new job clears all three.

Never stored, because the relay drops any key that is not on the allow-list after
decrypting: file names, job titles, host names, IPs, serials, firmware, costs, slot names,
Klipper objects, free-text errors, start timestamps. The printer's address is used only to
send UDP acks back and is not written anywhere; the web side does not log client addresses
unless `-log-ips` is on. The view side has no write path of any kind: `/c/*` and `/widget*`
answer GET and OPTIONS only, and the feed port accepts only sealed, signed messages from a
paired printer (anything else is dropped and counted, never stored).

## Try it

```sh
go run ./cmd/k2share demo
```

starts the relay on `127.0.0.1:8787` (feed) and `127.0.0.1:8788` (web) with a sample
channel and a fake printer in the same process that uses the real wire format: it prints
a twisted cup over three minutes, publishes a gzip path, a synthetic camera picture every
5 s and a timelapse frame every 3 s, then finishes, idles and starts again. Open the
widget page it prints, e.g. `http://127.0.0.1:8788/widget/c_...`.

## Tests

```sh
go test ./internal/share/wire/ ./internal/share/relay/...
cd internal/share/relay/widget && node decode_test.mjs && node ed25519_test.mjs
```

The Go tests cover the wire format (round trip, tamper, replay, wrong key), the listener
(hello pins the key, forged signatures, replays, session changes, stale/lost/off with a
fake clock, TCP status blobs), the store (allow-list, caps and eviction, atomic writes),
the web side (view keys, ETag/304, SSE, rate limit, no POST) and the channel commands, and
a scan that the relay source has no outbound call. The node tests check the widget's
decoder against a fixture the Go encoder writes and the Ed25519 verifier against RFC 8032
vectors and node's own signatures; `go test ./internal/share/relay/widget` runs them too
when `node` is on `PATH`.
