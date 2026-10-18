# feedwatch: Wi-Fi filament motion sensor

A small ESP32 board that measures how much filament actually moves into the printer and posts the
count to k2core's feed watchdog (detector D2) once a second. k2core compares it with what the print
commanded and catches "the printer is extruding but the filament isn't moving", the failure that
let a TPU print from the side spool run dry for 13 minutes with no error.

It does not pause anything itself. It reports; k2core decides.

> [!WARNING]
> **Not fitted or tested on hardware yet.** It builds for both boards, but the wiring, the runout
> polarity and the calibration below are untried on a real K2. Watch the status page the first few
> prints before you trust it, and leave k2core's D2 weight alone until you have.

> [!CAUTION]
> The status page, the settings page and OTA update are open to anyone on your LAN unless you set an
> admin password. Set one. Don't forward the device to the internet.

## Contents

- [What it needs](#what-it-needs)
- [Wiring: BTT SFS v2 (pulse)](#wiring-btt-sfs-v2-pulse)
- [Wiring: AS5600 encoder](#wiring-as5600-encoder)
- [Mounting on the K2's side spool tube](#mounting-on-the-k2s-side-spool-tube)
- [Build and flash](#build-and-flash)
- [First setup](#first-setup)
- [Calibration](#calibration)
- [What it sends](#what-it-sends)
- [Settings](#settings)
- [Status page and updates](#status-page-and-updates)
- [Troubleshooting](#troubleshooting)

## What it needs

- An ESP32 DevKit (ESP32-WROOM) or an ESP32-C3 board (DevKitM-1 or a "C3 SuperMini").
- One of:
  - a **BTT SFS v2** (Smart Filament Sensor) or anything with the same kind of motion pulse output, or
  - an **AS5600** magnetic encoder breakout plus a diametric magnet (6 x 2.5 mm usually ships with it)
    on a wheel the filament turns.
- A USB power supply. The sensor doesn't need the printer's power.
- k2core running on the printer with the feed watchdog (Moonraker on port 7125).

| | Pulse (SFS v2) | AS5600 |
|---|---|---|
| Resolution | One count per 2.88 mm | About 0.01 mm on an 11 mm wheel |
| Direction | No, retractions add | Yes, retractions subtract |
| Runout switch | Built in | Add your own (optional) |
| Fuss | Plug it in | Print a wheel holder, align a magnet |

## Wiring: BTT SFS v2 (pulse)

The SFS v2 has two outputs: a **motion** line that flips every 2.88 mm of filament, and a **switch**
line for filament present/absent. Check the labels on your board's connector; BTT has shipped more
than one cable colouring.

| SFS v2 | ESP32 DevKit | ESP32-C3 |
|---|---|---|
| VCC | 3V3 | 3V3 |
| GND | GND | GND |
| Motion | GPIO 27 | GPIO 3 |
| Switch | GPIO 26 | GPIO 4 |

Both inputs use the ESP32's internal pull-ups.

> [!WARNING]
> ESP32 pins are 3.3 V only. Power the sensor from 3V3. If your unit only works on 5 V, measure its
> outputs first: if they go above 3.3 V, put a divider (10 k to the sensor, 20 k to GND) on each
> signal line, or you'll damage the ESP32.

Any other GPIO works: set it on the settings page. On the C3 avoid GPIO 2, 8 and 9 (boot strapping)
and 18/19 (USB).

## Wiring: AS5600 encoder

| AS5600 | ESP32 DevKit | ESP32-C3 |
|---|---|---|
| VCC | 3V3 | 3V3 |
| GND | GND | GND |
| SDA | GPIO 21 | GPIO 5 |
| SCL | GPIO 22 | GPIO 6 |
| DIR | GND | GND |
| (optional runout switch) | GPIO 26 to GND | GPIO 4 to GND |

Tie DIR to GND so the direction doesn't float. Most breakouts already have I2C pull-ups; if the
status page shows `encoder_errors` climbing, add 4.7 k from SDA and SCL to 3V3.

The mechanics: the filament runs between the wheel and a spring-loaded idler (a 623 or MR85 bearing
works) so it turns the wheel without slipping. The magnet sits glued on the end of the wheel's axle,
centred, 0.5 to 3 mm above the AS5600 chip. The status page shows `magnet`: it must say `ok`, not
`none`, `too weak` or `too strong`. Move the magnet closer or further until it does.

The wheel diameter that matters is where the filament touches it. Measure it, set `wheel_mm`, then
calibrate (below). A knurled or toothed drive gear (MK8 style) grips TPU better than a smooth bearing.

## Mounting on the K2's side spool tube

When the CFS is off, the K2 feeds from the side spool through a PTFE tube into the toolhead. Put the
sensor **in that path, near the spool end**, cut into the tube with push-fit couplers (4 mm OD tube):

- Near the spool, not the toolhead: no weight on the moving toolhead, and the cable stays short and
  out of the way of the gantry.
- Before the tube's long curve, so the filament enters the sensor straight. Bends right before or
  after the sensor add drag, and with TPU drag is what caused the trouble in the first place.
- Fix the sensor to the frame or the spool holder bracket so it can't swing or twist the tube.
  Velcro or a printed clip on the holder is fine. No glue on the printer, no drilling.
- Keep the PTFE ends cut square and pushed fully home. A gap at a coupler is where TPU buckles.
- The ESP32 can sit next to it on a USB lead. Keep the board away from the heated chamber; the
  outside of the printer is fine.

With the CFS in use, k2core already has the CFS measuring wheel (D1). This sensor is for the side
spool, where nothing else measures the filament.

## Build and flash

Needs PlatformIO (`pipx install platformio`, or `pip install --user platformio`).

```bash
cd os/sensors/feedwatch
pio run                                   # builds both: esp32dev and esp32c3
pio run -e esp32dev -t upload             # first flash over USB (DevKit)
pio run -e esp32c3 -t upload              # first flash over USB (C3)
pio device monitor                        # serial log, 115200
```

The images land in `.pio/build/esp32dev/firmware.bin` and `.pio/build/esp32c3/firmware.bin`.

The default input is pulse. To build one that starts as AS5600, change `-DFW_DEFAULT_INPUT=0` to `1`
in `platformio.ini`. Either way the setup portal and the settings page can switch it later.

## First setup

1. Power the board. With no Wi-Fi saved it opens a setup hotspot: **`feedwatch-<id>`**, password
   **`feedwatch`**.
2. Join it from a phone or laptop. The setup page opens by itself (or go to `http://192.168.4.1`).
3. Pick your Wi-Fi, then fill in at least **Printer host or IP** (`192.168.13.215` here), the
   **sensor id** (anything short, like `side`), and the **input** (`pulse` or `as5600`). Set an admin
   password.
4. Save. It reboots, joins your Wi-Fi and starts posting.
5. Open `http://feedwatch-<id>.local/` to see it.

To get the setup hotspot back later: hold the **BOOT** button through power-up, or hold it for 3 s
while it's running. It closes again after 5 minutes. Counting carries on while the portal is open.

## Calibration

Do this once after mounting, and again if you change the wheel, the sensor or the filament type
(TPU can squash in a wheel sensor).

1. Disconnect the PTFE tube **after** the sensor (toolhead side) so you can push filament through by
   hand. Don't do this during a print.
2. Open the status page and press **Zero trip**.
3. Mark the filament where it enters the sensor, then push exactly **100 mm** through (a ruler and a
   marker; 200 mm is better for the pulse sensor, its steps are 2.88 mm).
4. Read the big number, `trip_mm`. Call it R.
5. Correct the setting on the settings page:
   - pulse: new `mm per edge` = old x 100 / R (or 200 / R)
   - AS5600: new `wheel_mm` = old x 100 / R. If R is negative, flip `Reverse AS5600 direction`.
   - or leave those and set `Calibration factor` = old x 100 / R. Same result.
6. Save, zero, push 100 mm again. Within 2 or 3 mm is good. Reconnect the tube.

k2core also learns the scale against the commanded length during each print, so small errors don't
matter much. The calibration is mostly so the status page tells the truth.

## What it sends

Every second (setting `interval`), and at once when the runout switch changes:

```http
POST http://<printer>:7125/server/extensions/request
Content-Type: application/json

{"agent": "k2core", "method": "k2core_feed_evidence",
 "arguments": {"source": "esp32:side", "kind": "counter", "mm": 1234.56,
               "runout": false, "ts": 1792300000}}
```

- `mm` is the cumulative measured length since the board booted. It starts at 0 on every boot;
  k2core works on changes between posts.
- `runout` is only sent when a runout pin is set (true = no filament).
- `ts` is only sent once the board has the time from NTP.

When the printer doesn't answer (off, rebooting, k2core not running) it keeps counting and retries,
backing off to every 10 s, with one log line when it goes away and one when it comes back. A runout
change keeps retrying every second until it gets through.

## Settings

Set in the setup portal or on `http://feedwatch-<id>.local/settings`. Stored on the board (NVS,
namespace `feedwatch`), kept across updates.

| Setting (NVS key) | Default | What it is |
|---|---|---|
| Printer host (`host`) | none | Printer IP or name |
| Moonraker port (`port`) | 7125 | |
| k2core method (`method`) | `k2core_feed_evidence` | Change only if k2core names it differently |
| Moonraker API key (`apikey`) | none | Sent as `X-Api-Key` when set |
| Sensor id (`id`) | `fw` + MAC tail | Posted as `esp32:<id>`, also the mDNS name `feedwatch-<id>` |
| Post every (`interval`) | 1000 ms | |
| Input (`input`) | pulse | `pulse` or `as5600` |
| Motion pin (`p_motion`) | 27 / C3: 3 | Pulse input |
| mm per edge (`mm_edge`) | 2.88 | Pulse input |
| SDA, SCL pins (`p_sda`, `p_scl`) | 21, 22 / C3: 5, 6 | AS5600 |
| Wheel diameter (`wheel_mm`) | 11.0 | AS5600 |
| Reverse direction (`enc_inv`) | 0 | AS5600 |
| Calibration factor (`scale`) | 1.0 | Multiplies the measured mm |
| Runout pin (`p_runout`) | 26 / C3: 4 (AS5600: -1) | -1 = no switch. Set -1 if nothing is wired there, or a floating pin reads as runout |
| Runout when HIGH (`run_high`) | 1 | 1: pin HIGH (switch open) = runout. Flip if it reads backwards |
| Admin password (`admin`) | none | Guards settings, firmware upload and OTA (user `admin`) |

The agent name (`agent`, default `k2core`) is in NVS too but not on the forms; it only changes if
k2core registers with Moonraker under another name.

## Status page and updates

- `http://feedwatch-<id>.local/`: live trip counter and every value below, refreshed each second.
- `/status.json`: `mm`, `trip_mm`, `edges`, `encoder_ok`, `magnet`, `encoder_errors`, `runout`,
  `posts_ok`, `posts_failed`, `last_http`, `last_ok_s_ago`, `rssi`, `ip`, `uptime_s`, `version`.
- `/update`: upload a new `firmware.bin` from the browser.
- Arduino OTA (espota) on the mDNS name:

```bash
pio run -e esp32dev -t upload --upload-port feedwatch-side.local \
  --project-option="upload_protocol=espota" --project-option="upload_flags=--auth=YOURPASS"
```

## Troubleshooting

**`posts_failed` climbing, `last_http` -1.** It can't reach the printer: wrong host, printer off, or
the board isn't on Wi-Fi (`rssi` 0).

**`last_http` 404 or 400.** Moonraker answered but k2core isn't connected, or the method name is
different. Check k2core is running and compare `method` with `os/core/API.md`.

**`last_http` 401.** Moonraker wants an API key: set it.

**Count doesn't move (pulse).** Check the motion wire and pin. Push filament by hand: `edges` should
go up about once every 3 mm.

**Count jumps or runs away (AS5600).** The magnet is off-centre or too far: `magnet` must read `ok`.
Climbing `encoder_errors` means I2C trouble (wiring, pull-ups, long cable).

**Runout reads backwards.** Flip `Runout when HIGH`.
