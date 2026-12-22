# Stock functionality baseline

What the K2 does out of the box, what k2ctl adds, and how to prove the former is
still intact. Use this after a firmware update, after an openk2 change, or when
something on the printer "feels broken" and you need to know whether we caused it.

Snapshot below taken **2026-11-05 15:20 EST**, mid-print
(`z625_v10_shelf_wall.stl_PLA_3h26m3s.gcode`, 15%, bed 50.1/50 °C,
extruder 221.5/220 °C, `print_stats.state = printing`, Moonraker
`state_message = Printer is ready`).

## The one place we actually contend for something

Creality's `web-server` has ports 80, 443 and 9999 compiled in. k2ctl wants 443 so
it can serve a real certificate. [`deploy/install-443.sh`](../deploy/install-443.sh)
loads a `bind()` shim via `/etc/ld.so.preload` so `web-server` lands on **8443**
instead. See [`deploy/PORT-443-NOTES.md`](../deploy/PORT-443-NOTES.md) for why the
wrapper-script approach was abandoned.

Everything else k2ctl does is additive: new ports, new files under
`/mnt/UDISK/k2ctl/`, one init script. It does not replace, patch or stop any stock
service.

## Verification matrix

| Function | Stock behaviour | Observed 2026-11-05 | Method |
|---|---|---|---|
| Touchscreen UI | Stock UI, all pages | not checked remotely | manual |
| `web-server` HTTP `:80` | `/` is 404 by design | `404` | HTTP GET |
| `web-server` HTTPS `:8443` | `/` is 404 by design | `404` | HTTPS GET |
| `web-server` `:9999` | serves, 404 at `/` | `404` | HTTP GET |
| `web-server` `:9998` | listens, resets | `ECONNRESET` | TCP |
| Fluidd `:4408` (nginx) | SPA | `200` `<title>fluidd</title>` | HTTP GET |
| Moonraker `:7125` | JSON API | `200` `/server/info` | HTTP GET |
| Camera `:8000` | webrtc endpoint | `200` | HTTP GET |
| mDNS `:5353` | `_Creality-<id>._udp` | not checked | manual, `dns-sd -B` |
| Creality Print on LAN | connects to 80/7125 | not checked | manual |
| Phone app on LAN | connects over LAN | not checked | manual |
| Cloud / Monitor daemons | stock cloud path | untouched | — |
| ADB `:5037` | stock | untouched | — |
| OTA firmware update | works | not triggered | manual |

k2ctl's own listeners in the same snapshot: `:8085` (HTTP) and `:443` (HTTPS,
Let's Encrypt `YE2`, valid to 2026-12-09), both answering `200`.

## What k2ctl touches

- `/mnt/UDISK/k2ctl/` — binary, `profiles.json`, `bays.json`, `jobs.json`,
  `thumbs/`, `tls/`, plus `orig/` and binary backups. `jobs.json` and `thumbs/`
  grow as prints are recorded; that is the only writing we do during a print.
- `/etc/init.d/k2ctl` plus `S99k2ctl`/`K10k2ctl` — start and stop the daemon.
- `/etc/ld.so.preload` + `/lib/k2ctl-bindshim.so` — **only if** `install-443.sh`
  was applied. This is the only change to a stock binary's behaviour.
- Moonraker read traffic: status poll on a 15 s ticker, job meter on 4 s, a 5 s
  server tick and a 1 min sync. Camera frames are read from `:8000` on demand.

## What k2ctl never touches

Klipper and its closed modules, Moonraker, nginx/Fluidd, the mDNS responder, the
cloud daemons, `Monitor`, `device_manager`, and the MCU. It issues no job, heater,
motion or firmware command. Restarting k2ctl during a print is safe — the print
lives in Klipper, not in the dashboard.

## Re-verify

```powershell
pwsh -File tools/verify-stock.ps1 -Printer 192.168.13.215
```

Read-only; safe to run mid-print. It prints PASS/FAIL per service and exits 1 if a
stock service that should answer does not.

## Known failure modes

1. **Firmware update** wipes `/etc/ld.so.preload` and `/etc/init.d/k2ctl`. Result:
   `web-server` takes 443 back, k2ctl's TLS listener fails to bind, HTTP on 8085
   keeps working. Re-run `deploy/install-443.sh` and `deploy/deploy.sh`.
2. **Don't** re-attempt the `/usr/bin/web-server` wrapper — `Monitor` respawns it
   on a path check, the copies pile up, and the printer OOMs (see PORT-443-NOTES).
3. `k2ctl.bad` / `k2ctl.prev` in `/mnt/UDISK/k2ctl/` are rollback artefacts, not
   running code. Only the binary in `ps` matters.
