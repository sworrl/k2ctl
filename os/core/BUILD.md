# Building k2core

Go 1.23, no cgo, one dependency (`github.com/gorilla/websocket` v1.5.3, BSD-2-Clause).

```sh
cd os/core
make test     # go vet + go test -race ./...
make arm      # static ARMv7 binary: bin/k2core-armv7
make build    # host binary: bin/k2core
```

The Makefile uses `/Users/reaver/.local/opt/go/bin/go` with `GOTOOLCHAIN=local
GOPATH=$HOME/.cache/k2os-go`. Override `GO=` elsewhere. The ARM build is
`CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '-s -w'`.
Size on 2026-10-16 (after the light idle-off): 6,815,896 bytes, ELF 32-bit ARM EABI5, statically linked, stripped.

On the printer: `/mnt/UDISK/openk2/bin/k2core` started by `/etc/init.d/openk2` (system/) with no
arguments. Config `/mnt/UDISK/openk2/core.json` (see DESIGN.md, `core.example.json`). Flags:
`-config <path>`, `-stderr` (log to stderr), `-print-default-config`, `-version`.

Optional Klipper hook: copy `klipper/k2core_hook.cfg` next to `printer.cfg` and add
`[include k2core_hook.cfg]` (DESIGN.md "Moonraker-started prints"). Not on the stock K2 Moonraker: it lacks `register_remote_method`, so prints would fail to start.

## Tests

- Unit tests per package (`internal/*/..._test.go`).
- Integration: `internal/core/integration_test.go` runs the real service against a fake
  Moonraker websocket (identify, method registration, subscribe, gcode scripts, events, agent
  requests relayed like `server.extensions.request`, a dropped connection) and a fake Klipper
  API unix socket. Covers print start with a CFS slot map, a blocked start, a conflict and a gcode
  failure (heaters off, fault 9003), a Klipper `key839` fault, a Klipper shutdown, CFS set and
  refresh, a Moonraker-started job that fails the checks (paused, fault 9005), and the
  `SDCARD_PRINT_FILE` hook after a reconnect.

- Wi-Fi: `internal/wifi/wifi_test.go` runs the manager against a fake wpa_supplicant control
  socket (unix datagram, event lines mixed in): STATUS, SIGNAL_POLL, SCAN (FAIL-BUSY), SCAN_RESULTS,
  ADD/SET/ENABLE/SELECT/REMOVE_NETWORK, SAVE_CONFIG, and checks the passphrase never goes out in
  clear.

## Changes after the spec side's answers (2026-10-16)

From `docs/cleanroom/QUESTIONS.md` "Answers (spec side, 2026-10-16)" and network-cloud.md
appendix A:

- Wi-Fi uses wpa_supplicant's control socket directly (`wpa_cli` is not on the image). Config
  `wifi.ctrl_dir` defaults to `/etc/wifi/wpa_supplicant/sockets`, new `wifi.local_dir` (`/tmp`),
  `wifi.wpa_cli` removed.
- Device socket: fans by index (`fan` P0, `fanCase` P1, `fanAuxiliary` P2; on = `M106 P<n> S255`,
  off = `M107 P<n>`), fan state from `output_pin fan0..2`, `*FanPct` sets ignored as on stock,
  `state` 5 after complete or cancelled, `boxsInfo` answered in the appendix A shape (no serials).
- Stock mode no longer sends `ZDOWN` / `SET_POSITION` / `SAFE_MOVE_Z` (ZDOWN doesn't exist, D5) or
  `CXSAVE_CONFIG` (C4).
- SAFETY.md: Klipper's `idle_timeout` is effectively disabled (C14), so k2core's idle heater-off
  is the only one.

## Changes after the first live test (2026-10-16)

- The stock K2 Moonraker answers `connection.register_remote_method` with -32601. k2core looped
  reconnecting. Registration is now optional: identify is the only required step, calls arrive
  through `server.extensions.request`, events through `connection.send_event`. Test
  `TestNoRemoteMethodRegistration`. The hook docs say it does not work on the stock Moonraker.
- Safety runs while Moonraker is down: state from Klipper's `objects/query` and gcode through
  `gcode/script` on `/tmp/klippy_uds`, loud log once a minute. Test
  `TestSafetyWhileMoonrakerDown`.
- Chamber light fades (owner request): `internal/light`, `k2core_light`, device-socket `lightSw`
  with level and ramp, config `light.*`. Tests in `internal/light` and `TestLightMethod`.
- Light fade fix after the live test: the timing was right, but a cubic ease on the level, raised
  to the 2.2 power, put almost all of the duty change in the middle third, so a 1 s fade looked
  done in about 0.2 s. Now smoothstep, like k2ctl's verified fade. `TestFadeTiming` checks with a
  real clock that the steps span the whole ramp; `TestFadeCurve` checks on a virtual clock that
  the duty is about 0.39 at 0.4 s and 0.10 at 0.6 s (the cubic gave 0.05 at 0.6 s and fails it). Each fade logs its start duty, target and steps.
- Second live measurement still showed the LED reaching the target in about 0.3 s. Against a
  fake Moonraker that answers gcode after 30 ms (each request on its own goroutine), k2core
  never had two SET_PIN in flight and the steps spanned the ramp
  (`TestLightStepsWaitForReplies`), so the cause is not on the k2core side as far as can be
  tested off the printer. The fade is now driven by wall-clock time anyway: each step's duty
  comes from the time since the fade began, each SET_PIN waits for its own reply (2 s timeout),
  and ticks missed while waiting are skipped, not queued (`TestSlowRepliesSkipAhead`). Each
  fade logs the send time of every step and the total, and instant sets are logged too, so the
  printer log shows what was sent when.
- The reported jumps were a measurement artifact (samples 0.3 to 0.5 s apart, not 0.15 s);
  re-measured from one process the fade was smooth (1.0 at 0.30 s, 0.449 at 0.73 s, 0.007 at
  1.24 s for a 1200 ms ramp). The earlier master-server explanation is retracted. Related fix: the fade's start value now comes only from a value that was really
  reported (fresh `objects.query`, else a subscription value that exists). If none is known it
  uses the last duty k2core sent, else it sets the target directly instead of fading from a
  guessed 0 (`TestUnknownStart`, `TestLightStartValue`).

## Changes for the first test print (2026-10-16)

- Device-socket compat on by default, LAN only. New `set modifyMaterial` (appendix A shape) ->
  `BOX_MODIFY_TN_DATA` material and colour, `BOX_INFO_REFRESH`, fresh `boxsInfo` push. Tests
  `devsock.TestWebSocket` (parsing), `TestModifyMaterialPath`.
- CFS load and unload replace the 501, from the spec side's stock-config facts: load =
  `BOX_LOAD_MATERIAL_HEATING`, `_CUT_MATERIAL`, `_RETRUDE_MATERIAL`, `_EXTRUDE_MATERIAL TNN=`,
  `_MATERIAL_FLUSH TNN=`, `_END`; unload = `BOX_QUIT_MATERIAL`; rack = `LOAD_MATERIAL`. Idle only,
  one at a time, 300 s per step, heaters off and fault 9008 on error, `cfs_op` progress, config
  `cfs.*`. Test `TestCFSLoadUnload`.

## Changes after the first print (2026-10-16)

- `power_loss_clear` hung: the endpoint never answered over the Klipper socket. Endpoint calls
  now time out after `print.endpoint_timeout_s` (10 s), and the step is left out when
  `print_stats.power_loss` is 0. Evidence gap added to QUESTIONS.md. Test
  `TestPowerLossSkipAndEndpointTimeout`.
- Prep aborted at about 57 s with "context canceled". The prep context was already the
  service's root context, not the request's, so the cancel came from `k2core_print_cancel` or a
  k2core shutdown (SIGTERM from procd or a redeploy). The cause is now recorded
  (`context.WithCancelCause`) and shown in the fault and `prep.error`, and `main` logs the signal.
  Test `TestPrepCancelCause`.
- Light: fade steps now go over Moonraker HTTP `/printer/gcode/script` with 3 decimals, like
  k2ctl (`light.transport`, default `http`), and `light.readback` logs the pin after each step.
  Test `TestLightHTTPTransport`.

## Changes after the first completed print (2026-10-16)

- False runout 9002 during `END_PRINT` (the end sequence cuts and retracts, emptying the
  toolhead sensor while `print_stats` is still printing). Runout now needs the sensor to empty
  mid-file (progress < 0.995, not near the file end), no k2core load/unload running, and Klipper
  pausing within 60 s. Test `safety.TestNoFalseRunout`.
- `boxsInfo` lists box 0 and connected CFS units only. Test `devsock.TestBoxsInfo`.

## Light idle-off (change request "idle power-down", 2026-10-16)

- New `light.idle_off_min` (default 10, 0 disables, 0..1440). `internal/light.IdleOff` decides
  from the subscribed `output_pin LED` value and `print_stats.state`, once a second in the
  service tick; when it runs out k2core logs one line and fades the light off with the normal
  fade. Held while printing, paused, Klipper not ready, pin value unknown, or a k2core prep or
  CFS load/unload running. `k2core_status.light` = `{value, idle_off_min, idle_off_s}`.
- Tests: `light/idle_test.go` (starts when a print ends with the light on, starts when the light
  is turned on externally while idle, restarts on a level change, cancelled on print start, never
  fires while printing or paused, 0 disables, unknown value, turned on during the fade-off, retry
  after a failed fade), `config.TestLightIdleOff`, `core.TestLightIdleOff` (fake Moonraker reports
  the LED on, status shows the timer, fade to 0 after 10 min of virtual clock).
- Built, not yet tested on the printer.

## Clean-room log

| Date | Builder | Sources used |
|---|---|---|
| 2026-10-15/16 | Implementation agent for sworrl (os/core) | `docs/cleanroom/README.md`, `core-ui.md`, `klipper-extras.md`, `network-cloud.md`, `system-boot.md`, `camera-ai.md`, `QUESTIONS.md` (including the spec side's 2026-10-16 answers), `STATUS.md`, `LOG.md`; network-cloud.md appendix A; `os/README.md`; `os/system/openk2` and `openk2.init` (to avoid overlapping duties); k2ctl's own Go code for style (`internal/moonraker/client.go`); Moonraker docs (external API: extensions/agents, `server.connection.identify`, JSON-RPC notifications); upstream Klipper documentation as publicly known (API_Server.md, G-Codes.md for `TURN_OFF_HEATERS`, Command_Templates.md for `rename_existing` and `action_call_remote_method`; not re-fetched this session); hostap wpa_supplicant control interface protocol (unix datagram socket, text commands); IEEE 802.11i PBKDF2 test vector; RFC 8018 (PBKDF2); RFC 6455 via gorilla/websocket; OpenWrt UCI `system.ntp`; Go standard library docs |
| 2026-10-16 | Implementation agent for sworrl (os/core, light idle-off) | `docs/cleanroom/STATUS.md` (change request "idle power-down"), `QUESTIONS.md`; `os/core` itself; Go standard library docs |

I read only docs/cleanroom/, os/ and public sources. I did not read Creality binaries,
disassembly, re/, or the spec side's scratch material.

Not read: `docs/printer-api.md` (referenced as [api.md] in network-cloud.md for device-socket
set payloads and fan behavior). Those shapes are an open question instead (QUESTIONS.md).
