<h1 align="center">
  <br>
  <img src="assets/k2ctl-icon-256.png" width="160" height="160" alt="k2ctl icon"/>
  <br>
  k2ctl
  <br>
  <sub><em>a dashboard, tray app and print cost tracker for the Creality K2 and its CFS,<br>and openk2, a free-software replacement for the rest of the printer's software</em></sub>
  <br>
</h1>

<p align="center">
  <a href="#install">Install</a> &bull;
  <a href="#releases-rust-or-go">Releases</a> &bull;
  <a href="#openk2-the-open-printer-stack">openk2</a> &bull;
  <a href="#the-touchscreen-k2screen">Touchscreen</a> &bull;
  <a href="#printing-from-free-slicers">Slicers</a> &bull;
  <a href="#ai-eyes-on-the-print-k2eye">k2eye</a> &bull;
  <a href="#the-clean-room">Clean room</a> &bull;
  <a href="#api">API</a> &bull;
  <a href="#troubleshooting">Troubleshooting</a> &bull;
  <a href="#faq">FAQ</a>
</p>

<p align="center">
  <a href="#install"><img src="https://img.shields.io/badge/INSTALL-one%20line-2ecc71?style=for-the-badge&labelColor=1a1a2e" alt="One line install"></a>
  <a href="#releases-rust-or-go"><img src="https://img.shields.io/badge/RELEASES-Rust%20%7C%20Go-dea584?style=for-the-badge&labelColor=1a1a2e" alt="Rust and Go releases"></a>
  <a href="#lan-only"><img src="https://img.shields.io/badge/NETWORK-LAN%20ONLY-d73a49?style=for-the-badge&labelColor=1a1a2e" alt="LAN only, do not expose to the internet"></a>
  <img src="https://img.shields.io/badge/PRINTER-Creality%20K2-22d3ee?style=for-the-badge&labelColor=1a1a2e" alt="Creality K2">
  <a href="#openk2-the-open-printer-stack"><img src="https://img.shields.io/badge/openk2-EXPERIMENTAL-f39c12?style=for-the-badge&labelColor=1a1a2e" alt="openk2 is experimental"></a>
</p>

<p align="center">
  <a href="https://www.rust-lang.org"><img src="https://img.shields.io/badge/Rust-1.80%2B-dea584?style=flat-square&logo=rust&logoColor=white" alt="Rust 1.80+"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.22+"></a>
  <a href="https://react.dev"><img src="https://img.shields.io/badge/React-18-61DAFB?style=flat-square&logo=react&logoColor=black" alt="React 18"></a>
  <a href="https://threejs.org"><img src="https://img.shields.io/badge/three.js-3D%20toolpath-000000?style=flat-square&logo=threedotjs&logoColor=white" alt="three.js"></a>
  <a href="https://lvgl.io"><img src="https://img.shields.io/badge/LVGL-9.2-343839?style=flat-square" alt="LVGL 9.2"></a>
  <a href="https://ziglang.org"><img src="https://img.shields.io/badge/zig%20cc-0.13-F7A41D?style=flat-square&logo=zig&logoColor=white" alt="zig cc 0.13"></a>
  <a href="https://qt.io"><img src="https://img.shields.io/badge/Qt-6-41CD52?style=flat-square&logo=qt&logoColor=white" alt="Qt 6"></a>
  <a href="https://moonraker.readthedocs.io"><img src="https://img.shields.io/badge/Klipper-Moonraker-B12F35?style=flat-square" alt="Klipper and Moonraker"></a>
  <a href="https://github.com/OrcaSlicer/OrcaSlicer"><img src="https://img.shields.io/badge/OrcaSlicer-2.4.2%20mainline-2b8a3e?style=flat-square" alt="Mainline OrcaSlicer 2.4.2"></a>
  <a href="https://modelcontextprotocol.io"><img src="https://img.shields.io/badge/MCP-Claude%20%7C%20agy%20%7C%20local-8e44ad?style=flat-square" alt="MCP for Claude, agy and local models"></a>
  <img src="https://img.shields.io/badge/Desktop-Linux%20%7C%20macOS-FCC624?style=flat-square&logo=linux&logoColor=black" alt="Linux and macOS">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPL--3.0-blue?style=flat-square" alt="GPL-3.0 license"></a>
  <img src="https://img.shields.io/badge/Creality-not%20affiliated-lightgrey?style=flat-square" alt="Not affiliated with Creality">
</p>

> k2ctl runs on the printer itself. It gives you a web dashboard for any browser on your home
> network, a desktop and menu bar app (`K2ctl`) for Linux and macOS, a record of what every print
> cost in filament and electricity, a cost estimate for files you have not printed yet, an
> encrypted outbound-only status relay (`k2share`) for your website, and a filament catalog that
> knows third-party spools and what does not belong in the CFS.
>
> As of October 2026 this repo ALSO holds **openk2**: our own free replacements for the closed
> Creality programs on the K2 (the touchscreen, the core daemon, the camera, the cloud link and
> the update path), written clean-room from specs, with a one-command switch back to stock. Plus
> **k2eye**, which lets Claude, Antigravity or a local vision model look at the printer's camera
> and judge the print.

> **Not a Creality product.** Written for our own K2, "The Means". It talks to the
> Klipper/Moonraker and Creality services already on the printer and does not use the
> Creality cloud. openk2 cuts the cloud off entirely while it runs.

<a id="lan-only"></a>

> [!CAUTION]
> ## Do NOT put this on the internet
>
> **k2ctl has no login and no password.** Anyone who can reach it can cancel your print,
> run any gcode, turn the heaters up, and watch your camera. That is fine on your home
> network and a bad day anywhere else.
>
> - **Do NOT forward ports to it.** Not 8085, not 443, and not the printer's own 7125, 9999,
>   80, 8000, 8554 or 4408 either.
> - **Do NOT put it behind a public reverse proxy or tunnel** (Cloudflare Tunnel, ngrok and
>   the like).
> - **Want it while you are out?** Use a VPN back to your house (WireGuard, Tailscale, your
>   router's built-in VPN), or just wait until you get home.
>
> The printer's own services have no real protection either, so the same goes for the K2 itself.
> openk2 is a bit better here (the camera only answers private addresses, the device socket
> refuses the dangerous commands, adb gets turned off), but it is still LAN-only software.

> [!WARNING]
> ## openk2 is EXPERIMENTAL
>
> The openk2 half of this repo replaces software on a machine that heats to 300 °C and moves
> fast. It has only been tested on our own K2 so far. It never touches Klipper, the
> board firmware or the bootloader, and `openk2 revert` puts every stock program back, but
> read [What is done and what is not](#what-is-done-and-what-is-not) before you switch your
> printer over. k2ctl on its own (the dashboard, desktop app and costs) does NOT need openk2 and
> is the stable part.

---

## Contents

<details>
<summary>Click to expand</summary>

- [What is new](#what-is-new)
- [What it does](#what-it-does)
- [Screenshots](#screenshots)
- [Requirements](#requirements)
- [Install](#install)
- [Releases (Rust or Go)](#releases-rust-or-go)
- [Using it](#using-it)
  - [The dashboard](#the-dashboard)
  - [The tray app](#the-tray-app)
  - [The chamber light](#the-chamber-light)
  - [Share my print status](#share-my-print-status)
- [openk2: the open printer stack](#openk2-the-open-printer-stack)
  - [Why](#why)
  - [What it replaces](#what-it-replaces)
  - [How the pieces fit](#how-the-pieces-fit)
  - [What is done and what is not](#what-is-done-and-what-is-not)
  - [Switching a printer over, and back](#switching-a-printer-over-and-back)
  - [What switch does to the printer](#what-switch-does-to-the-printer)
  - [Safety duties](#safety-duties)
  - [k2core: the core daemon](#k2core-the-core-daemon)
  - [k2cam: the camera](#k2cam-the-camera)
- [The touchscreen (k2screen)](#the-touchscreen-k2screen)
- [Printing from free slicers](#printing-from-free-slicers)
- [The first print on the open stack](#the-first-print-on-the-open-stack)
- [AI eyes on the print (k2eye)](#ai-eyes-on-the-print-k2eye)
- [The clean room](#the-clean-room)
- [Print costs](#print-costs)
- [Pricing a file before you print it](#pricing-a-file-before-you-print-it)
- [Configuration](#configuration)
- [How it works](#how-it-works)
- [API](#api)
- [What it touches on the printer](#what-it-touches-on-the-printer)
- [Building by hand](#building-by-hand)
- [Troubleshooting](#troubleshooting)
- [Known issues](#known-issues)
- [Roadmap](#roadmap)
- [FAQ](#faq)
- [Credits and dependencies](#credits-and-dependencies)
- [Contributing](#contributing)
- [License](#license)

</details>

---

## What is new

### December 2026

| Date | What |
|---|---|
| 2026-12-21 | **Dual releases: Rust and Go (`v0.2.0-rust`, `v0.2.0-go`).** `k2ctl`, `k2core`, `k2cam`, and `openk2` are now rewritten in Rust (static ARMv7 musl binaries, smaller footprint and no GC pauses) while the Go implementations (`cmd/k2ctl`, `os/core`, `os/media`) remain maintained and built side by side so users can choose either stack with the same web UI and API. See [Releases (Rust or Go)](#releases-rust-or-go). |
| 2026-12-21 | **30 fps chamber camera and full Rust `k2cam` parity.** Raised `/dev/video0` capture from `15 fps` to `1280x720@30fps` in both Rust and Go `k2cam`. Ported the Moonraker auto-timelapse agent (`virtual_sdcard.layer` + `print_stats`), shared `nice 10` fast-decode `ffmpeg` screen decoder (`5 s` linger, `85%` single-core CPU cap dropping `smooth` to `key`), `statvfs` disk-space guard (`200 MB`), and `/timelapse/frame/latest.jpg` with an 8-entry LRU JPEG cache to Rust `k2cam`. |
| 2026-12-21 | **`k2core` upload, chamber light, and fault fixes.** Fixed `POST /upload` and `POST /upload/*name` multipart handling so `DefaultBodyLimit::disable()` stays attached (removing Axum's `2 MiB` limit that caused `400` upload failures and `2061` boundary errors on ~10 MB Creality Print gcodes). Filtered internal `9000+` / warning faults out of Creality Print's device socket, and added automatic chamber light fade-on during preheating and printing (idle-off paused while heating). |
| 2026-12-21 | **Dashboard upgrades (`web/`).** Fixed TLS WebSocket upgrades (`wss://.../api/ws`) and `Device` source reporting (`sources.cxws`). Added clickable header status pills opening diagnostics, firmware guard, WebSocket reconnect, effects tier, and theme modals. Bundled self-hosted variable fonts (`Oxanium`, `Plus Jakarta Sans`, `JetBrains Mono`), 4 persistent themes (`cyan`, `amber`, `emerald`, `crimson`), live CFS `tool_map` color resolution in 3D/2D model views, and bespoke K2/Pro/Plus header icons. |
| 2026-12-21 | **Touchscreen upgrades (`k2screen`).** Added live CFS `tool_map` filament color resolution on Live Print and Model views, bespoke K2/K2 Pro/K2 Plus top-left status-bar icons, live 64-point FFT-wavefront screen wipe transitions showing old and new views simultaneously, and current-print timelapse tracking with automatic frame decimation for prints over 400 layers. |
| 2026-12-20 | **Update awareness, self-heal, and A/B OTA.** Added `openk2-heal` boot check (`os/system/openk2-heal.init`), Goodix touchscreen enable guard (`/sys/class/input/input0/enable`), and SWUpdate A/B OTA support (`rust/crates/k2-ota`, `rust/crates/openk2`). |

### October 2026

A lot landed in four days. The short list:

| Date | What |
|---|---|
| 2026-10-15 | **k2eye**: Claude Code, Antigravity (agy) or a local vision model can see the camera and check a print over MCP or a token-gated API. A watcher can pause a print that has clearly failed. See [k2eye](#ai-eyes-on-the-print-k2eye). |
| 2026-10-15 | **Dashboard effects levels.** The dashboard was broken on machines without a real GPU. It now picks full, lite or basic on its own, and basic draws the 3D model flat in 2D with no WebGL at all. A crash in one card no longer takes the whole page down. |
| 2026-10-15 | **The clean-room specs.** Every closed program on the K2 written up from the outside (what it does, its ports, files, messages and timings) so free replacements can be built without anybody copying Creality's code. Six specs, all done. See [The clean room](#the-clean-room). |
| 2026-10-15 | **Printer capture endpoint.** `GET /api/camera/capture.jpg` serves the frame the printer's own AI last took, as a JPEG. |
| 2026-10-16 | **openk2 built:** `k2core` (core daemon), `k2screen` (touchscreen), `k2cam` (camera), the `openk2` switch/revert command, and slicer profiles for OrcaSlicer, PrusaSlicer and Cura. All built only from the specs plus public sources. See [openk2](#openk2-the-open-printer-stack). |
| 2026-10-16 | **First live switch test.** Stock to openk2 and back, on the real printer. Every stock daemon stopped and stayed stopped, the cloud went dark, and revert put it all back. |
| 2026-10-16 | **Chamber light fades.** The light now ramps smoothly up and down instead of snapping on and off (`/api/light` takes a level and a fade time). |
| 2026-10-16 | **First print on the open stack.** A dual SSD 5.25" bay adapter in green PETG, sliced by mainline OrcaSlicer 2.4.2, started by k2core, 116 minutes, finished clean, $1.16. See [The first print](#the-first-print-on-the-open-stack). |
| 2026-10-16 | **Touchscreen fixes & 50–58 FPS on the printer** with every effect on, 16 to 44 % of one core, no stalls. Plus chamber light and touchscreen idle power-down. See [k2screen](#the-touchscreen-k2screen). |
| 2026-10-17 | **Spool holder guides, finish screen, hardware PWM tunes, and timelapse-so-far.** Guided load/unload for the side spool holder, a confetti finish screen on the panel, 86 tunes played on the buzzer's hardware PWM (`pwm6`), and mid-print layer-by-layer timelapse playback (`GET /timelapse/frames`) across `k2cam`, `k2screen`, the dashboard and the desktop app. |
| 2026-10-17 | **Share my print status (`k2share`) and macOS + Linux `K2ctl` desktop app.** Encrypted outbound-only live print status relay (`cmd/k2share`) with an embeddable `widget.js` ([docs/share.md](docs/share.md)), and a full 9-page Qt 6 desktop and menu bar app (`tray/`) for macOS and Linux. |
| 2026-10-17 | **Heat & unclog mode + multi-detector feed watchdog.** Guided pull-out (with extruder slip detection), purge, cold pull, cut, cool-down, `M84` head unlock, and an 11-step animated hand-clearing guide on the touchscreen; plus `k2core`'s fused 6-detector feed watchdog (`k2core_feed_*`) and optional ESP32 filament motion sensor firmware (`os/sensors/feedwatch/`). |
| 2026-10-18 | **Verified CFS print-start (`load_slot`), empty-toolhead guard, and full Creality Print 7.3 LAN compatibility.** `k2core` automatically loads/swaps and verifies the first extrusion's CFS slot before starting a file, pauses external prints started with an empty toolhead (`k2core_print_load_resume`), refuses `refresh`/`set` on unconnected CFS units, reports live `prep` state and `selfTestStep` over the device socket so Creality Print 7.3 follows the start sequence cleanly, and normalizes Creality Print 7.3's stripped WebRTC SDP offers in `k2cam`. |

---

## What it does

| Part | Runs on | What you get |
|---|---|---|
| **Dashboard** | printer | Live camera, the current job with a progress ring and finish time, temperature histograms, pause/resume/cancel, fans, chamber climate, a 3D view of the sliced toolpath that follows the nozzle, mid-print timelapse, the CFS bays, and the raw sensors. Works on a phone, and on old or GPU-less machines in its basic level. |
| **Print library** | printer | Every job the printer has run, with its thumbnail, grams per material, kWh, and what it cost. Filled in from the printer's history the first time k2ctl starts, then kept up as you print. |
| **Desktop & menu bar app (`K2ctl`)** | Linux & macOS | 9-page Qt 6 window and system tray / menu bar icon: Overview, live 3D Model, Timelapse so far, Camera (stills + WebRTC), CFS bays, Costs & estimator for `.gcode` and `.3mf` files, Sensors, Share, and Settings. |
| **Filament catalog** | printer | 140 profiles, Creality's and third-party, with the right temperatures and pressure advance, rainbow spools, and a warning before you load TPU or wet PVA into the CFS. |
| **Chamber light fades** | printer | Smooth on/off ramps with an even-looking brightness curve, from the dashboard, tray, touchscreen or API, plus automatic idle-off. |
| **Share my print status (`k2share`)** | your server | Outbound-only encrypted live status relay (`cmd/k2share`) and embeddable `widget.js` for your website. See [Share my print status](#share-my-print-status). |
| **AI eyes (k2eye)** | your computer | Lets Claude, Antigravity (agy), or a local vision model see the camera and judge the print, over MCP or a token-gated API. Can watch a print, post feed verdicts to `k2core`, and pause a failed print. See [docs/vision.md](docs/vision.md). |
| **openk2** (experimental) | printer | Free replacements for Creality's closed touchscreen, core daemon, camera streamer and cloud link, with a one-command switch to it and back. Works with both free slicers and Creality Print 7.3 on the LAN. See [openk2](#openk2-the-open-printer-stack). |
| **Slicer profiles** | your computer | Print from mainline OrcaSlicer, PrusaSlicer or Cura straight to the K2 over Moonraker, CFS colors included. See [Printing from free slicers](#printing-from-free-slicers). |
| **Clean-room specs** | docs | What every closed program on the K2 does, written down from the outside. See [docs/cleanroom/](docs/cleanroom/). |
| **JSON API** | printer | Everything the dashboard and tray do, for your own scripts. See [API](#api). |

---

## Screenshots

<div align="center">

**openk2's touchscreen, grabbed straight off the printer's framebuffer after the first open-stack print finished.**
The model area shows the finished part, with Live / Model / Cam to swap between the live toolpath, the turning model and the camera:

<img src="docs/screenshots/openk2/k2screen-home-on-printer.png" width="640" alt="k2screen home on the real printer: finished dual SSD adapter toolpath, job card, temperatures, controls">

**The same print on the plate, through the camera via k2cam:**

<img src="docs/screenshots/openk2/first-print-green-petg.jpg" width="640" alt="Green PETG dual SSD 5.25 inch adapter on the K2 bed">

**The touchscreen's Files tab, with thumbnails and the cost estimate from k2ctl's print library** (desktop build, fake printer data):

<img src="os/screen/shots/files.png" width="640" alt="k2screen files tab with cost estimate">

**Faults show in the status bar** (amber for warnings, red for errors). Tap one to see it in full and clear it. A fault from an earlier print stops showing once a new print starts, and stays in k2core's history:

<table>
  <tr>
    <td><img src="docs/screenshots/openk2/k2screen-fault-banner-on-printer.png" alt="Fault banner on the printer"></td>
    <td><img src="os/screen/shots/fault-dialog.png" alt="Fault dialog with Close and Clear"></td>
  </tr>
</table>

**The dashboard on a phone, and the 3D toolpath view and CFS bays on a desktop:**

<table>
  <tr>
    <td width="36%" valign="top"><img src="docs/screenshots/phone.jpg" alt="Dashboard on a phone: live camera, job progress and temperatures"></td>
    <td valign="top">
      <img src="docs/screenshots/model-viewer.jpg" alt="3D view of the sliced toolpath">
      <br><br>
      <img src="docs/screenshots/filament-bays.png" alt="CFS bays and the external spool">
    </td>
  </tr>
</table>

**The dashboard's basic level on a machine with no WebGL.** The model is drawn flat in 2D (iso or top) and still follows the print:

<img src="docs/screenshots/dashboard-basic-tier.png" width="640" alt="Dashboard basic level: flat iso view of the toolpath mid-print">

**The print library, with what each job cost:**

![Print library](docs/screenshots/print-library.jpg)

**One job opened from the library, and the prices behind the numbers:**

| Job detail | Prices and power |
|---|---|
| ![One job: filament, electricity, how the power was worked out](docs/screenshots/job-detail.png) | ![Prices and power settings](docs/screenshots/prices.png) |

**The tray app pricing a sliced gcode and an unsliced Creality Print project:**

<img src="docs/screenshots/tray-cost.png" width="520" alt="Tray print cost estimator">

**A camera frame pulled by k2eye, the way Claude or a local model sees the printer:**

<img src="docs/screenshots/openk2/k2eye-camera.jpg" width="640" alt="K2 chamber camera frame pulled by k2eye">

</div>

Every touchscreen screen (rendered by the desktop build with fake printer data) is in
[`os/screen/shots/`](os/screen/shots/): home with the live, model, camera and timelapse views,
files, temps, move, heat & unclog and its 11-step hand-clearing guide, CFS with its profile
picker and spool holder load/unload guides, the confetti finish screen, fans, costs and a job's
detail, the k2ctl screen with its QR code, and settings.

---

## Requirements

**For k2ctl (dashboard, library, desktop/menu bar app):**

- **A Creality K2** (model code F021) with the root account turned on. Built and tested on the
  K2 only. The K2 Pro and K2 Plus run the same software stack but are untested.
- **A Linux desktop or macOS machine.** The one-line installer sets up apt-based Linux desktops
  (Ubuntu, KDE neon, Debian, Mint and the like) automatically; on macOS, `tools/package-macos.sh`
  builds the native `K2ctl.app` menu bar app, and [Building by hand](#building-by-hand) covers
  everything else.
- **Both on the same home network.**
- For `.3mf` files in the cost estimator: **Creality Print** installed on the desktop
  (`/usr/bin/CrealityPrint` on Linux, `/Applications/Creality Print.app` on macOS).

The dashboard itself works in any modern browser, on any device on your network.

**For k2eye:** a Mac or Linux box, Go to build it, and ffmpeg for live frames. An API key for
Claude or Gemini, or a local model server (Ollama and friends), for the judging.

**For openk2:** everything above, plus SSH as root with a key on the printer, and the toolchains
in [Building by hand](#building-by-hand) (Go, and zig for the touchscreen). And the patience to
read the warnings.

---

## Install

1. On the printer's touchscreen go to **Settings > Root account** and turn it on. Write down
   the password it shows you.
2. Find the printer's IP address under **Settings > Network** on the touchscreen.
3. Open a terminal on the desktop and paste this line:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/sworrl/k2ctl/master/get.sh | bash
   ```

4. It asks for the printer's IP and the root password, installs the build tools it needs
   (sudo asks for YOUR password once for that), builds everything, copies the printer part
   over, and puts a K2 icon in your system tray. The first run takes a few minutes.

When it is done:

- **Dashboard:** `http://<printer-ip>:8085` in any browser on your home network.
- **Tray icon:** left-click opens the dashboard, right-click opens the menu. It starts with
  your desktop from now on.
- **On the printer,** k2ctl starts on its own at every boot. It does not change Klipper's
  config and it never restarts Klipper.

Rather read the script before you run it? Clone first, then run the installer yourself:

```bash
git clone https://github.com/sworrl/k2ctl.git ~/k2ctl
less ~/k2ctl/install.sh
~/k2ctl/install.sh
```

**Installer options** (`./install.sh --help` lists them):

| Option | What it does |
|---|---|
| `--printer IP --password PW` | Skip the questions |
| `--desktop-only` | Just the tray app on this machine |
| `--printer-only` | Just the backend on the printer |
| `--no-autostart` | Do not start the tray with the desktop |
| `--no-apt` | Do not install packages (install them yourself first) |
| `--uninstall [--printer IP]` | Remove it from this desktop, and from the printer too with `--printer` |

**Update:** run the same install line again. It pulls, rebuilds and redeploys.

**k2eye** installs separately, on the computer you run Claude or agy on: `make eye-install`.
See [k2eye](#ai-eyes-on-the-print-k2eye).

**openk2** is NOT installed by the installer, on purpose. See
[Switching a printer over](#switching-a-printer-over-and-back).

> [!WARNING]
> Keep it on your LAN. No port forwards, no public tunnels. VPN home if you want it while
> you are out. See [the warning at the top](#lan-only).

---

## Releases (Rust or Go)

Every release ships both stacks as prebuilt static ARMv7 binaries so you can pick whichever you prefer on your K2. Both bundles include the exact same React web dashboard, the C `k2screen` touchscreen binary (`1.4 MB`), the K2/K2 Pro/K2 Plus model icons, `profiles.json`, `k2cam.json` (`{"fps": 30}`), and init scripts.

| Release tag | Stack | Recommended for | Typical `k2cam` / `k2ctl` size |
|---|---|---|---|
| [`v0.2.0-rust`](https://github.com/sworrl/k2ctl/releases/tag/v0.2.0-rust) (latest) | Rust (`axum`, `tokio`, `webrtc-rs`, musl) + C `k2screen` | Lowest RAM (`~10 MB` RSS for `k2cam` at 30 fps), smallest binaries, zero GC pauses on the dual-core Cortex-A7 | `6.1 MB` `k2cam`, `5.3 MB` `k2core`, `6.7 MB` `k2ctl`, `2.7 MB` `openk2` |
| [`v0.2.0-go`](https://github.com/sworrl/k2ctl/releases/tag/v0.2.0-go) | Go (`pion/webrtc`, `gortsplib`) + POSIX sh `openk2` + C `k2screen` | Proven `pion/webrtc` stack, or side-by-side A/B comparison against Rust on the same printer | `11.8 MB` `k2cam`, `7.6 MB` `k2core`, `7.8 MB` `k2ctl` |

Both tags expose the same HTTP/WebSocket API, the same dashboard (`web/dist`), and the same Creality Print LAN + Moonraker endpoints.

**Quick install or switch from a release tarball (on the printer, while idle):**

```bash
# Pick either "v0.2.0-rust" or "v0.2.0-go"
TAG=v0.2.0-rust
ARCHIVE="k2ctl-openk2-${TAG}-armv7.tar.gz"
curl -fsSLO "https://github.com/sworrl/k2ctl/releases/download/${TAG}/${ARCHIVE}"
scp "${ARCHIVE}" root@<printer-ip>:/tmp/
ssh root@<printer-ip> "
  mkdir -p /tmp/k2rel && tar -xzf /tmp/${ARCHIVE} -C /tmp/k2rel &&
  /etc/init.d/openk2 stop; /etc/init.d/k2ctl stop; sleep 1;
  cp -p /tmp/k2rel/bin/k2ctl /mnt/UDISK/k2ctl/k2ctl &&
  cp -p /tmp/k2rel/bin/k2core /tmp/k2rel/bin/k2cam /tmp/k2rel/bin/k2screen /tmp/k2rel/bin/openk2 /mnt/UDISK/openk2/bin/ &&
  cp -p /tmp/k2rel/share/brand/*.png /mnt/UDISK/openk2/share/brand/ &&
  [ -f /mnt/UDISK/openk2/etc/k2cam.json ] || cp /tmp/k2rel/etc/k2cam.json /mnt/UDISK/openk2/etc/k2cam.json;
  /etc/init.d/openk2 start; /etc/init.d/k2ctl start;
  rm -rf /tmp/k2rel /tmp/${ARCHIVE}
"
```

You can also mix and match individual binaries (for example, keeping Rust `k2ctl`/`k2core` while swapping `k2cam-go-armv7` in for `k2cam` to compare WebRTC behavior).

---

## Using it

### The dashboard

Open `http://<printer-ip>:8085`. Top to bottom:

| Section | What it shows |
|---|---|
| Header | Printer name, state, progress, and whether Moonraker, the device socket and the live feed are connected |
| Camera | The K2's camera over WebRTC, with a fullscreen button. Works the same with the stock camera or k2cam |
| Job | Progress ring, time left, finish time, elapsed, layer, speed and flow |
| Temperatures | Nozzle, bed and chamber with the last 10 minutes as a histogram, fans, CFS temperature and humidity |
| Controls | Pause, resume, cancel (asks first), chamber light (fades) |
| Model | The sliced toolpath in 3D, colored by filament or by feature, with the nozzle following the print live. If the printer reports layer 0 mid-print (it does for Moonraker-started jobs), the layer is worked out from the progress instead |
| Chamber and fans | Exhaust fan threshold, part/aux/case fans, the recommended fan settings for the loaded filament |
| Filament | The CFS bays and the external spool. Click a bay to set what is in it |
| Print library | Every job with its cost. See [Print costs](#print-costs) |
| Sensors | Every raw sensor Klipper and the device socket report |

**Effects level.** The dashboard checks what your browser can handle and picks one of three levels.
The footer has a picker to override it, remembered per browser (or add `?fx=full`, `?fx=lite`,
`?fx=basic` to the URL; `?fx=auto` goes back to the guess).

| Level | Picked when | You get |
|---|---|---|
| full | A real GPU | Everything: bloom and glow on the model, particles, card tilt, spotlight |
| lite | A small device (2 cores or 2 GB), or reduced motion is on | Plain 3D model, a thin particle field, no blur or tilt |
| basic | No WebGL, or only a software renderer (SwiftShader, llvmpipe and the like) | The model drawn flat (iso or top view) in 2D, no particles or animation |

Each card has its own error boundary now, so if one card hits a bug it shows a small "this card
failed" box with a retry, and the rest of the page keeps working. Before this, one WebGL failure
blanked the whole dashboard.

### The tray app

**K2ctl** ([`tray/`](tray/README.md)) is the desktop and menu bar app: a Qt 6 window with a
sidebar of pages and a menu bar item (macOS) or tray icon (Linux, Windows) in the dashboard's
palette. It polls `/api/status` every two seconds and uses the same JSON API as the dashboard.

| Page | |
|---|---|
| **Overview** | Progress ring, layer and time left, state pill, Pause/Resume, Cancel, light, recommended fans; nozzle, bed and chamber tiles with sparklines; the CFS box; a camera still every 10 s |
| **Model** | The live toolpath drawn by openk2's rasteriser to the file position, iso or top, drag to turn |
| **Timelapse** | The frames k2cam has kept so far, looping at 6 fps, scrubber, save a frame |
| **Camera** | A still every second, save still, the WebRTC live view (embedded with Qt WebEngine, else in the browser) |
| **CFS** | Every bay with its colour; click to pick a profile, change the colour or set a rainbow; 409 refusals explained |
| **Costs** | The ledger with thumbnails and totals, and the estimator: see [Pricing a file before you print it](#pricing-a-file-before-you-print-it) |
| **Sensors** | Every reading with a live graphic; filter; copy JSON |
| **Share** | Pair with a k2share relay, choose what goes out, watch the feed, send a test, copy the embed snippet |
| **Settings** | Backend URL with a check, poll rate, notifications, start at login, appearance |

The menu bar item shows the state as a nozzle glyph with a progress ring, status lines, the
**Filament Slots** submenu, **Pause / Resume**, **Cancel…** (asks first), **Chamber Light**,
the **Fans** submenu (presets, apply recommended), the pages, **Settings…** and **Quit**.
Notifications arrive when a print starts, finishes, pauses or faults. `K2ctl --check URL`
prints what it sees; `K2ctl --screenshot DIR` saves every page as a PNG. On macOS,
`tools/package-macos.sh` builds the signed `.app` zip.

### The chamber light

The K2's chamber light is a PWM pin in Klipper (`output_pin LED`). Stock firmware only ever
snaps it fully on or off. k2ctl now fades it:

- `POST /api/light` with `{"on": true}` fades up over 800 ms. `{"on": false}` fades down.
- `"level"` (0 to 1) sets the brightness when on. `"ramp_ms"` sets the fade time; 0 switches at once.
- The brightness follows a 2.2 gamma curve with smoothstep easing, so the fade looks even to
  the eye instead of jumping at the dark end.
- A new request cancels a fade that is still running and starts from wherever the light is.
- The steps go to Klipper as `SET_PIN` over Moonraker's HTTP API. We measured the step timing
  on the printer and it is smooth.

```bash
curl -s -X POST http://<printer-ip>:8085/api/light -d '{"on":true,"level":0.6,"ramp_ms":1500}'
```

The dashboard, the tray and the openk2 touchscreen all use the same endpoint, so they all fade.

### Share my print status

The one thing in k2ctl that talks to the outside, and it only talks out. Pair the printer with
a small relay you host (`cmd/k2share`, one binary, behind Caddy or nginx) and it pushes a
sanitised live view there: the model growing as a wireframe, the camera still, the timelapse so
far, progress, layer and time left. A widget (`widget.js`, served by the relay) shows that on
your own website. No file names, costs, addresses, serials or start times leave the LAN, nothing
can come back (the relay has no path to the printer and no write endpoints on the web side), and
every message is encrypted and signed by a key that never leaves the printer, so even a hacked
relay cannot fake a frame. Heartbeats go as UDP datagrams, pictures and the toolpath as sealed
TCP blobs; the widget shows live, stale, lost, ended or off from the heartbeat. The camera is
off until you turn it on: it shows the room behind the printer too. Pairing is pasting one link
into the dashboard's Share card or the desktop app. The full contract is `docs/share.md`.

---

## openk2: the open printer stack

openk2 lives in [`rust/`](rust/) (Rust, default release) and [`os/`](os/) (Go reference implementation, C touchscreen, slicer profiles, and shell tools). It replaces everything Creality runs on the K2 outside of Klipper:

| Binary | Replaces | Rust source / size | Go / C / sh source / size |
|---|---|---|---|
| `k2ctl` | (new) dashboard, API, print library | [`rust/crates/k2ctl/`](rust/crates/k2ctl/), ~6.7 MB musl | [`cmd/k2ctl/`](cmd/k2ctl/), ~7.8 MB static Go |
| `k2core` | master-server, web-server, app-server, upgrade-server, wifi-server, device_manager, log_main, audio-server, Monitor | [`rust/crates/k2core/`](rust/crates/k2core/), ~5.3 MB musl | [`os/core/`](os/core/), ~7.6 MB static Go |
| `k2cam` | cam_app, webrtc_local, cloud webrtc streamer, stock timelapse | [`rust/crates/k2cam/`](rust/crates/k2cam/), ~6.1 MB musl | [`os/media/`](os/media/) (pion WebRTC, gortsplib), ~11.8 MB static Go |
| `k2screen` | display-server (the touchscreen) | shared C binary | [`os/screen/`](os/screen/) (C, LVGL 9.2, static ARMv7), ~1.4 MB |
| `openk2` | init scripts, Monitor, cloud block, adb, NTP, A/B OTA | [`rust/crates/openk2/`](rust/crates/openk2/), ~2.7 MB musl | [`os/system/`](os/system/) (POSIX sh), 48 KB |
| `slicer` | (new) printing from free slicers | shared | [`os/slicer/`](os/slicer/) (OrcaSlicer/PrusaSlicer/Cura configs, Python) |
| `feedwatch` | (new) optional external ESP32 filament motion sensor | shared | [`os/sensors/`](os/sensors/) (Arduino / C++) |

### Why

The K2 runs Klipper, which is open source. Almost everything around Klipper is not:

- The touchscreen, the core daemon that starts prints and handles faults, the camera streamer,
  the cloud link, the update tool and the watchdog are all closed Creality binaries.
- Creality's own GPL repo for the K2 ships some Klipper modules (CFS, motors, probing, RS-485)
  only as compiled `.so` files inside a GPL-3.0 project. Their answer to GPL source requests was
  that they can only provide compiled files. Links in [the clean room](#the-clean-room).
- The stock software phones home (cloud MQTT, AI photo uploads), leaves adb open to the whole
  network, and leaks camera sessions.

The goal is a K2 that runs on free software we control, with as little risk as possible, and
that prints from ANY free slicer, mainline OrcaSlicer first.

### What it replaces

| Stock program | What it does on stock | openk2 replacement |
|---|---|---|
| master-server | Print start sequence, CFS setup, fault handling, safety timers | k2core |
| display-server | The touchscreen UI | k2screen |
| web-server | Device socket on 9999, HTTP on 80 for Creality Print, HTTPS 8443 | k2core device-socket compat (9999 and 80), LAN only, dangerous commands refused |
| app-server, upgrade-server, device_manager, log_main | Cloud link, OTA, device registration, log upload | gone (no cloud). Local updates only, off by default |
| wifi-server | Wi-Fi setup | k2core `k2core_wifi_*` methods; the existing `wpa_supplicant` and `udhcpc` keep running |
| audio-server | Beeps | k2core `k2core_beep`: beeps, and tunes over the buzzer pin's hardware PWM (a song when a print completes, short jingles for start and faults) |
| Monitor | Watchdog that restarts the above | procd respawn |
| cam_app, webrtc_local, webrtc (cloud) | Camera capture and streaming | k2cam |
| ai_capture, ai_engine, detection | First-layer and spaghetti checks, photo upload to the cloud | k2eye on your own computer, with your own choice of model |

**What openk2 does NOT touch:** Klipper and its closed modules, Moonraker, nginx/Fluidd, the
bootloader, the kernel, and the board firmware in the MCUs, motor drivers and CFS. Those stay
exactly as Creality shipped them. Klipper is never restarted by anything here.

### How the pieces fit

```
 OrcaSlicer / PrusaSlicer / Cura / Fluidd / k2ctl / Creality Print (optional)
        |  HTTP + WS                          | device socket compat (9999, 80)
        v                                     v
   Moonraker :7125  <---- agent client ----  k2core  ----> /tmp/klippy_uds (only if Moonraker is down)
        |                                     ^
        v                                     |  Moonraker JSON-RPC as a normal client
   Klipper (stock, closed modules kept)     k2screen (/dev/fb0 + touch)  ---> k2ctl :8085 (CFS, fans, light, costs)
                                              |
                                              v
   k2cam: /dev/video0 (H.264 from the camera itself) -> WebRTC :8000, WHEP, RTSP :8554,
          snapshot JPEG, per-layer timelapse, the touchscreen's camera feed
```

- **k2core** connects to Moonraker as an agent. Moonraker's methods work through it, and k2core
  serves its own `k2core_*` methods to the screen and anybody else. The stock K2 Moonraker does
  not have `register_remote_method`, so k2core treats that as optional and serves its methods
  through `server.extensions.request` instead.
- **k2screen** talks only to Moonraker (state, files, gcode, k2core's methods) and to k2ctl on
  localhost (CFS bays, fans, light, costs, k2ctl's settings). No private IPC, no shared memory,
  no cloud.
- **k2cam** reads H.264 straight from the camera (the camera encodes it; the printer never
  re-encodes video) and fans it out to everything that wants it.
- **openk2** stops the stock programs, keeps them stopped, blocks the cloud, and starts ours
  under procd. `openk2 revert` does the exact opposite.
- **k2ctl** keeps running in both modes. Its device-socket features (CFS, device state) work
  under openk2 through k2core's compat socket.

Everything installs under `/mnt/UDISK/openk2/`, which survives firmware updates.

### What is done and what is not

Status as of 2026-12-21:

| Thing | State |
|---|---|
| Specs for every closed program | Done, all six |
| Rust rewrite (`k2ctl`, `k2core`, `k2cam`, `openk2`) | Built, unit tested, deployed and running on the printer with Go parity |
| Dual GitHub Releases (`v0.2.0-rust` and `v0.2.0-go`) | Both published with prebuilt ARMv7 binaries, tarballs, and SHA256 checksums |
| `openk2 switch` and `revert` on the real printer | Tested both ways. All 14 stock daemons stopped and stayed stopped, Klipper and Moonraker never restarted, revert restored every daemon, port and file |
| Full prints on openk2 | Done: single-color PETG (116 min, mainline OrcaSlicer 2.4.2), TPU side-spool test, and multi-color PETG Creality Print 7.3 CFS jobs |
| Touchscreen on the printer | Running, upright, touch working, live FFT wipe transitions, live CFS `tool_map` colors, bespoke K2/Pro/Plus icons, current-print timelapse with decimation, idle power-down |
| Camera on the printer | Running at `1280x720@30fps` (measured `~27 fps` dark chamber, `0` stalls): WebRTC (browsers, k2eye, Creality Print 7.3), RTSP, snapshot, Moonraker auto-timelapse, shared `nice 10` CPU-capped screen feed |
| CFS & spool-holder load and unload | Verified against `filament_switch_sensor` and Klipper gcode responses; auto-loads the first extrusion's CFS slot during `prep` (`load_slot`), pauses external jobs started with an empty toolhead (`k2core_print_load_resume`), and refuses operations on unconnected CFS units |
| Heat & unclog + hand-clearing guide | Built and tested: guided pull-out (with extruder slip detection), purge, cold pull, cut, cool-down, `M84` head unlock, and 11-step animated hand-clearing guide |
| Feed watchdog | Built and active on the printer: fuses 6 detectors (CFS wheel, external sensor, heater duty, strain gauge, camera verdict, toolhead switch) to warn or pause when commanded extrusion stops moving |
| Creality Print 7.3 LAN compatibility | Working: LAN discovery, unlimited-size multipart upload (fixed `2 MiB` Axum limit), Send and Print (`colorMatch` + `opGcodeFile`), filtered fault codes (`< 9000` only), live `prep` / `selfTestStep` status, file list, device controls, and live WebRTC camera |
| Cloud blocked | Yes: hosts, nsswitch and unreachable routes, checked on the printer |
| adb turned off | Yes, while switched |
| Power-loss resume | Deliberately OFF. k2core tells you a print has to be restarted until we verify it |
| Klipper's closed modules (CFS, motors, probing) | Not replaced. Later, in shadow mode beside the stock ones, switched only after real comparisons |
| Board firmware | Out of scope |

### Switching a printer over, and back

Read the warnings first. Then, from this repo on a Mac or Linux box with an SSH key on the
printer:

```bash
# 1. build the three binaries for the printer (see Building by hand)
make -C os/core arm && make -C os/screen arm && make -C os/media arm

# 2. make a bundle. deploy.sh picks up the ARM builds in os/core/bin, os/screen/build
#    and os/media/build (or os/build), plus the openk2 scripts and Klipper includes
bash os/system/deploy.sh --bundle-only os/build/bundle

# 3. copy it over and install (changes nothing stock, does not switch)
bash os/system/deploy.sh --bundle os/build/bundle <printer-ip>

# 4. look before you leap
ssh root@<printer-ip> 'openk2 status'

# 5. switch (refused while a print is running or paused)
ssh root@<printer-ip> 'openk2 switch'

# back to stock, any time the printer is not printing
ssh root@<printer-ip> 'openk2 revert'
```

| Command | Does |
|---|---|
| `openk2 install [BUNDLE]` | Copies the binaries and configs to `/mnt/UDISK/openk2/`, adds `/etc/init.d/openk2` (not enabled) and `/usr/sbin/openk2`. Changes nothing stock. If already switched, restarts our daemons on the new files |
| `openk2 switch` | Stops the stock userland and its autostart, blocks the cloud, sets NTP, starts ours |
| `openk2 revert` | The exact opposite of `switch`. Back to stock |
| `openk2 status` | Mode, print state, our daemons, stock autostart and processes, Monitor, hosts block, routes, adb, NTP, Klipper/Moonraker/k2ctl pids |
| `openk2 uninstall` | Reverts if switched, then removes openk2 (the log stays) |
| `openk2 klipper-check` | Read only. Says which optional Klipper includes are free to enable |
| `openk2 klipper-enable NAME` / `klipper-disable NAME` | Optional Klipper includes. Take effect at the next power cycle, never a Klipper restart |

Every step checks before it acts, so running a command twice is safe. `switch` and `revert`
ignore SIGHUP, so a dropped SSH session doesn't leave them halfway, and a lock stops two runs at
once. Logs: `/mnt/UDISK/openk2/log/openk2.log` and `logread -e openk2`. The full write-up is
[os/system/README.md](os/system/README.md).

**Swapping one binary while switched** (what we do while developing): copy it to
`/mnt/UDISK/openk2/bin/<name>.new`, `mv` it over the old one, and kill the running one. procd
starts the new one in about 5 seconds. k2core's log is `/mnt/UDISK/openk2/logs/k2core.log`.

### What switch does to the printer

1. **Checks:** root, installed, k2core present, Moonraker says the printer is idle (standby,
   complete, cancelled or error). Writes down which stock init scripts were enabled, so revert
   turns exactly those back on.
2. **Autostart off** for `app`, `webrtc`, `device_manager`, `refresh_device_status`, `adbd`.
3. **Stock userland stopped, watchdog first.** Monitor restarts anything it can't find within
   about 12.5 s, and the daemons it restarts run outside procd, so it has to go first. Then every
   stock daemon is stopped by its exact binary path (never a substring match, so your editor
   with one of those paths open is never hit).
4. **Proving it sticks.** It waits 15 s and looks again. Anything that came back is stopped once
   more. If it comes back a second time, switch stops and tells you to revert.
5. **No cloud.** A marked block in `/etc/hosts` sends every cloud host to `0.0.0.0`,
   `/etc/nsswitch.conf` gets `hosts: files dns` (without it the hosts file is never read on this
   image), and `unreachable` routes go in for the AI upload host and the cloud MQTT broker. The
   K2 image has no firewall at all (no iptables, no nft), so those are the layers that count.
   Routes are put back at every boot.
6. **adbd off.** It listens on `0.0.0.0:5037` on stock, i.e. your whole network.
7. **NTP** set to the servers in `openk2.conf`.
8. **Camera** handed to k2cam, with a hotplug guard so the stock `auto_uvc.sh` can't grab the
   camera back on a USB event.
9. **Wi-Fi** stays up: `wpa_supplicant` and `udhcpc` keep running.

### Safety duties

The stock master-server does a few safety jobs that Klipper doesn't. k2core takes over every one
of them before `switch` is allowed. The full table with tests is
[os/core/SAFETY.md](os/core/SAFETY.md). The ones that matter most:

| Duty | Who covers it under openk2 |
|---|---|
| Heater runaway, hotend fan, chamber fan | Klipper, unchanged |
| Heaters off after a cancel or error | k2core, 60 s after, if nothing restarted |
| Idle heater timeout | k2core, 30 min (plus 15 min unclog heater watchdog). This is the ONLY idle heater-off on the printer: Klipper's `idle_timeout` is set to 99999999 s on stock |
| Heaters while paused (new) | k2core turns them off after 60 min paused |
| Filament runout & stalled feed | Klipper pauses on switch runout; k2core's 6-detector feed watchdog warns and pauses when commanded extrusion stops moving |
| Empty toolhead at print start (new) | `k2core` loads the first tool's CFS slot during `prep` (`load_slot`), and pauses Moonraker-started CFS jobs if the toolhead is empty when extrusion begins (`k2core_print_load_resume`) |
| CFS jams, empty slot, RFID errors | Klipper's box module pauses. k2core reads the error codes, shows a readable message, beeps, and pauses itself if Klipper didn't within 10 s |
| Homing and Z reference before a print | `START_PRINT` does it. k2core refuses any file that moves before `START_PRINT` or `G28`, and pauses a Moonraker job that would |
| Gcode compatibility | k2core checks model, nozzle, max Z 270 mm, temperature limits, tools versus CFS slots, material types (and refuses TPU in CFS bays) |
| Power-loss resume | Prompt yes, resume no, until verified |
| Reboot or update during a print | Refused |
| If Moonraker dies | k2core keeps the safety duties going over Klipper's own socket |
| If k2core dies | Klipper keeps printing with its own protection; procd restarts k2core in seconds |

### k2core: the core daemon

[os/core/](os/core/) has the [API](os/core/API.md), [design notes](os/core/DESIGN.md),
[safety table](os/core/SAFETY.md) and [build notes](os/core/BUILD.md).

| Method | What it does |
|---|---|
| `k2core_status` | Everything the screen needs that Moonraker doesn't have: CFS bays, toolhead, chamber, Wi-Fi, system, current faults, print prep stage, unclog, feed watchdog |
| `k2core_print_start {filename, slot_map?, skip?}` | The stock-equivalent print start: checks, CFS enable, tool-to-slot mapping, verified `load_slot`, light, then the print |
| `k2core_print_check`, `k2core_print_cancel`, `k2core_print_load_resume` | Dry-run the checks; cancel a prep or running/paused print; load the first slot into an empty toolhead and resume |
| `k2core_cfs_map`, `k2core_cfs_set`, `k2core_cfs_action` | Stored slot map; set a bay's material and color; verified load, unload, re-read a tag, clear an error (refuses unconnected CFS units) |
| `k2core_unclog_*` | Heat & unclog: nozzle target, segmented extruder jogs, purge/access positions, `M84` head unlock, and guided routines (`pull_out` with slip detection, `purge`, `cold_pull`, `cut`, `cool_down`) |
| `k2core_feed_*` | Multi-detector feed watchdog: post external sensor or camera evidence, mark alarms as real or false alarm, inspect detector weights and history |
| `k2core_fault_list`, `k2core_fault_clear` | Fault history (200 records, kept across restarts) |
| `k2core_power_loss` | See or discard a pending power-loss record |
| `k2core_light`, `k2core_beep`, `k2core_tunes`, `k2core_sound` | Light fade and idle-off; beeps and 86 hardware-PWM tunes on the buzzer (`pwm6`) |
| `k2core_wifi_*`, `k2core_system_*` | Wi-Fi, reboot, logs, update from a local file (off by default) |

Events go out as `k2core:fault` and `k2core:state`.

**Slot maps.** `"slot_map": {"T0": "T1B"}` means "the file's first tool prints from box 1, slot
B". Tools not listed map to themselves. Without a map, the one stored with `k2core_cfs_map` is
used, then identity. Under the hood that is `BOX_MODIFY_TN`. Loads are the `BOX_LOAD_MATERIAL_*`
steps with `TNN=` (verified against Klipper responses and `filament_switch_sensor`), unload is
`BOX_QUIT_MATERIAL`, and setting a bay's material maps to `BOX_MODIFY_TN_DATA`.

**Device-socket compat** is ON by default, LAN only, on 9999 and 80. It answers the stock JSON
WebSocket and HTTP upload/info endpoints so both k2ctl and **Creality Print 7.3** work on the LAN
(Send and Print with `colorMatch`, live `prep` and `selfTestStep` status while the CFS loads,
file list, CFS bays, temperatures, fans, speed, and load/unload). It never serves key or cert
files, never mints tokens, and refuses raw gcode, config writes, restarts, resets and upgrades.
Pause and cancel need a confirm on the screen (`stop` during `prep` aborts the prep immediately).
`boxsInfo` lists only the CFS units actually connected.

### k2cam: the camera

[os/media/README.md](os/media/README.md) has all of it. Port 8000 unless noted:

| Endpoint | What |
|---|---|
| `POST /call/webrtc_local` | The stock WebRTC signaling, same format, so k2ctl's camera and Creality Print 7.3 just work |
| `POST /whep` | WebRTC with plain SDP (WHEP) for OBS, go2rtc, Home Assistant |
| `rtsp://<printer>:8554/live` | RTSP, TCP or UDP |
| `GET /snapshot.jpg` | JPEG of the newest keyframe, via the printer's own ffmpeg, about 0.7 s |
| `GET /snapshot.h264`, `/stream.h264` | One keyframe, or the live stream, as raw H.264 |
| `GET /timelapse`, `/timelapse/files/<name>.mp4` | Per-layer timelapse (one keyframe a layer, MP4 at the end, no re-encode) |
| `GET /timelapse/frames`, `/timelapse/frame/<n>.jpg` | Mid-print timelapse frames so far as JPEGs for the touchscreen, dashboard and desktop app |
| `GET /screen/stream` | The touchscreen's camera feed: scaled BGRA frames, localhost only. 1 fps keyframes by default (about 11 % of a core); `smooth` mode is opt-in and capped at 40 % |
| `GET /status` | Camera state, fps, sessions, readers, timelapse, open files |

Fixes over stock: every WebRTC session is freed (stock leaks about 80 UDP sockets), offers with
only `.local` candidates or stripped `a=rtpmap:` payload types (Creality Print 7.3) still
connect, the H.264 profile is reported honestly, and only private addresses can connect by
default (stock took anyone). No STUN, no TURN, no outbound connections except Moonraker on
localhost.

> [!IMPORTANT]
> Never install `k2cam-m5001.cfg`. M5001 already exists in a stock Klipper module on the K2 and
> the include would clash. `openk2 klipper-check` tells you this too.

---

## The touchscreen (k2screen)

k2screen replaces Creality's touchscreen app. It is C on LVGL 9.2, drawn straight to the 480x800
panel's framebuffer with evdev touch, one static ARMv7 binary of about 1.1 MB. The stock layout
was the starting point, then it went its own way. Full docs: [os/screen/README.md](os/screen/README.md).

<p align="center">
  <img src="docs/screenshots/openk2/k2screen-home-on-printer.png" width="560" alt="k2screen home on the printer">
</p>

| Screen | What it does |
|---|---|
| Home | Status bar, job card with a glowing progress ring (and live cost so far), time left, layer and speed, nozzle/bed/chamber temps (numbers roll to new values), quick buttons, and the model area |
| Model area: **Live** | The job's gcode as a toolpath, iso or top view. Finished moves in the filament colors, the rest as a faint ghost, new moves go on bright and fade into their color, and the printhead is a pulsing marker at its real position |
| Model area: **Model** | The whole finished toolpath, turning slowly, or dragged by hand |
| Model area: **Cam** | The chamber camera from k2cam |
| Model area: **Lapse** | The layer-by-layer timelapse frames recorded so far by k2cam, looping at 6 fps |
| Files | Gcode files newest first, thumbnails, time and weight, a cost estimate from k2ctl, Preview and Print (the confirm shows the estimate and sends the start through `k2core`). Reads Creality Print's gcode headers too. Long names wrap to two lines and end in "..." |
| Temps | Nozzle and bed targets, presets, cool down |
| Move | Home, jog 0.1/1/10/50 mm, Heat & unclog, Unlock head (`M84` with hot-nozzle warning), emergency stop |
| Heat & unclog | Live nozzle temp/target and heating bar, material chips, Extrude/Retract jogs, Purge chute / Access / Unlock head, guided routines (`Pull out` with slip detection, `Purge`, `Cold pull`, `Cut`, `Cool down`), and an 11-step animated **Hand-clearing guide** |
| CFS | Toolhead card, step-by-step animated **Spool holder load/unload guides**, and every CFS bay with color, type, percent left and which one feeds. Tap a bay to load/unload, set its profile, re-read its tag or clear its error |
| Finish screen | Confetti celebration when a print completes, with duration, cost, and a one-tap spool-holder unload button when appropriate |
| Fans | Part, aux and chamber exhaust sliders, light, the recommended fans for the loaded filament |
| Costs | Every past print with filament and electricity cost, totals, failed prints, per-job detail |
| k2ctl | k2ctl's address with a QR code for your phone, its HTTPS name, whether it's up, its version, and k2ctl's own settings |
| Fault banner | The newest active k2core fault in the status bar, amber or red. Tap it for the full message, its time, whether it happened during a print, `Load <slot> and resume` (for fault 9010), and Clear / Close. Faults from before the current print stop showing when a new print starts |
| Settings | Rotation, brightness, screen-off time, touch fixes, effects level, camera mode, finish tune, FPS overlay, and "Back to the stock screen" (runs `openk2 revert` after a confirm, refused while printing) |

Tap the model area (or the Info / Live / Model / Cam / Lapse tabs) to switch views, or swipe. Settings can cycle
the views on a timer.

**The panel is mounted sideways.** The framebuffer is 480x800 portrait; k2screen draws an 800x480
landscape UI and rotates it 90° on the way out. 90 is correct on our printer (checked by eye on
the real panel); 270 is upside down. [`panel-raw-rot90.png`](os/screen/shots/panel-raw-rot90.png)
shows what actually lands in `/dev/fb0`.

### Flashy without lagging the printer

The K2 has two Cortex-A7 cores, and Klipper's host process shares them and is timing-critical. The
goal was "as graphically forward as it can be without lagging the system, 45+ FPS". How it gets there:

- **Only changed areas are drawn and copied.** LVGL renders into one buffer, the changed areas are
  rotated with hand-written NEON into the hidden page of a double-buffered framebuffer, which is
  then flipped in on vsync.
- **Nothing redraws when nothing changes.** An untouched screen costs about 0.5 % of one core.
- **Heavy work runs at a lower priority.** k2screen runs at nice 5; gcode parsing, full toolpath
  redraws, orbit frames, thumbnails and the camera run in threads at nice 10.
- **The live toolpath is drawn incrementally.** Only the newest moves are painted each frame. The
  full redraw (about 0.6 s of CPU for 163k moves) happens only on load or a view change.
- **The orbit view throttles itself** to stay under about 30 % of a core whatever the file size.
- **A load governor** watches the frame rate 4 times a second while anything animates. Two slow
  windows in a row shed the most expensive extras, two more shed the rest, and calm brings them
  back one at a time. It never rebuilds the screen, it only shows or hides effect objects.
- **Effects levels** full, lite and basic, like the dashboard. Ambient effects (particles, stripe
  sweep, ring orbit, marker pulse) run for 60 s after a touch or print state change, then the
  screen goes still.

**Bench on the real printer, round 3, full effects (2026-10-16):**

| Phase | Average FPS | CPU (one core) |
|---|---|---|
| Every phase (ambient, live toolpath, numbers, transitions, ripples, orbit, camera key and smooth, everything at once) | 50 to 58 | 16 to 44 % |
| Worst single second | 37.5, in "everything at once", where the governor shed the first set of extras as designed | |
| Stalls over 100 ms | 0 | |
| Klipper during the bench | about 14 %, unchanged | |

Round 1 had transitions at 30 FPS and "everything" at 34. Round 2 found a 1-second freeze when the
governor rebuilt the screen. Both are fixed: screen changes are now an instant swap with a 200 ms
cyan sweep, and the governor never rebuilds anything. To run the bench yourself, see
"Measuring on the printer" in [os/screen/README.md](os/screen/README.md).

---

## Printing from free slicers

[os/slicer/](os/slicer/) has profiles that print to the K2 and its CFS over Moonraker (port 7125),
using the stock `START_PRINT` / `END_PRINT` macros and plain `T0`..`T3` tool changes. They work on
stock firmware AND on openk2. Nothing on the printer changes.

| Path | What it is |
|---|---|
| `orca/user/` | Two OrcaSlicer user presets (printer + process) that work today on a stock OrcaSlicer 2.4.x. Start here |
| `orca/upstream/` | The same as a system profile for mainline OrcaSlicer (0.2/0.4/0.6/0.8 nozzles, 21 processes, the 50 stock K2 filaments), with a patch and PR notes. Not submitted yet |
| `prusaslicer/Creality_K2_Moonraker.ini` | PrusaSlicer bundle: printer, a process, PLA/PETG/ABS |
| `cura/` | Cura machine definition plus one extruder per CFS slot |
| `check_gcode.py` | Checks a sliced file has what the printer needs. Python 3, stdlib only |

**OrcaSlicer, quick version:**

1. Add the stock Creality K2 printer once (Printer > Add > Creality > K2, 0.4 nozzle). The user
   presets inherit from it.
2. File > Import > Import Configs, and pick both files in `os/slicer/orca/user/`.
3. Pick "K2 Moonraker 0.4 (user)". Under its network settings: host type Octo/Klipper (or
   "Moonraker (Klipper)" in 2.4.2), hostname `<printer-ip>:7125`, no API key.
4. Slice, then "Upload and Print".

What the gcode looks like: `START_PRINT` with the first-layer temps, one `Tn` per real color change
(the CFS cuts, unloads, loads and flushes into the chute by itself, so NO wipe tower and no
ramming), `END_PRINT`, PNG thumbnails Moonraker and Fluidd show, and the footer keys the firmware
reads for flush volumes. No `M73`/`M117`/`RESPOND`, since the K2 has no display_status and they only
make "Unknown command" noise.

The printer preset starts with `MATERIAL_CHECK CANCEL=1`, our material guard macro. Delete that
line if your printer doesn't have it.

**Slicing from the command line** (what we did for the first print) has two gotchas we hit on
mainline OrcaSlicer 2.4.2:

- The CLI fails SILENTLY on inherited presets. Flatten the printer, process and filament presets
  into full JSON first, and keep the stock printer name in the flattened printer preset.
- The stock K2 profile in mainline Orca has `retraction_distances_when_cut` at 30, which is outside
  Orca's own allowed range of 10 to 18. Set it inside the range in your flattened preset. This is
  an upstream bug and the fix is going into our Orca contribution.

**Which slot prints what:** a job started from Orca or Fluidd runs as a plain Moonraker job, and k2core
watches it (it pauses one that would move before homing). To pick physical CFS slots, start it from
the touchscreen, set a stored map with `k2core_cfs_map`, or call `k2core_print_start` with a
`slot_map`.

---

## The first print on the open stack

<p align="center">
  <img src="docs/screenshots/openk2/first-print-green-petg.jpg" width="560" alt="The first open-stack print on the bed">
</p>

| | |
|---|---|
| Date | 2026-10-16 |
| Part | Dual 2.5" SSD to 5.25" bay adapter, v2 with real screw holes (from our drive bay adapter set) |
| Material | Green PETG, CFS box 1 slot B |
| Slicer | Mainline OrcaSlicer 2.4.2, command line, flattened presets |
| Started by | `k2core_print_start` with `slot_map {"T0": "T1B"}` |
| Software on the printer | openk2: k2core, k2screen, k2cam, no stock userland, no cloud. Klipper and Moonraker stock |
| Time | 116 min |
| Result | Completed. No Klipper errors |
| Cost | $1.16 in k2ctl's print library |

What it turned up, all fixed and deployed since:

- k2core's first prep attempt timed out waiting on the stock power-loss endpoint, which doesn't
  answer when nothing is pending. Every endpoint call now has a 10 s timeout, and the power-loss
  step is skipped when `power_loss` is 0.
- The `END_PRINT` filament cut empties the toolhead sensor, and k2core reported that as a runout.
  It now only reports a runout mid-file and not during `END_PRINT`. The stale fault it left
  in the status bar is what got the screen its tap-to-clear fault dialog.

---

## AI eyes on the print (k2eye)

`k2eye` runs on your computer (not the printer) and gives AI agents a secure way to look through the
K2's camera. Full docs, security model and the clean-room notes on the stock AI are in
[docs/vision.md](docs/vision.md).

```bash
make eye-install    # build, run at login, register with claude and agy
```

Then ask Claude "how's the print looking?".

What you get:

| Piece | What |
|---|---|
| MCP tools | `camera_snapshot`, `printer_status`, `analyze_print`, `watch_events`, `watch_configure`, `pause_print`, for Claude Code, agy, Claude Desktop or anything that speaks MCP. The installer registers it with claude and agy |
| Providers | The `claude` CLI (your Claude login), the `agy` CLI (Gemini through your Antigravity login), the Anthropic or Gemini APIs, or a local vision model on any OpenAI-compatible server (Ollama, llama.cpp, LM Studio, vLLM; default `qwen2.5vl:7b`). Ask two at once and a policy merges them: `all` (default, fail only if every one says fail) or `any` |
| Checks | `print` (spaghetti, part knocked loose, nozzle blob, layer shift, lifting corners), `first_layer`, `bed_clear` (before a print), `nozzle`. Every one answers `ok`, `warn`, `fail` or `unknown` with issues and a confidence |
| Watcher | Off by default. When on: a first-layer check around layer 2 to 4, then a print check every 3 minutes, desktop notifications on warn and fail, and, only if you turn `pause_on_fail` on, a pause after 2 confident fails in a row. Never spends a model call while the printer is idle |
| HTTP API | `127.0.0.1:8090`, token-gated. Each agent gets its own token with only the scopes it needs: `view`, `analyze` (rate limited), `control` (pause, watcher). Tokens only in headers, stored as SHA-256, every request audit-logged |
| Camera | Live frames over WebRTC (works with the stock camera AND k2cam), decoded with ffmpeg on your computer, so the printer does no extra work. Falls back to the printer AI's own capture |

**Installer steps** (`deploy/k2eye/install.sh`): builds k2eye into `~/.local/bin`, checks for
ffmpeg, writes `~/.config/k2eye/config.json` (watcher off, nothing paid), makes one 0600 token
file per agent, runs the daemon at login (launchd on macOS, systemd --user on Linux), and
registers the MCP server with `claude` and `agy` if they're installed. Re-running it is safe.

> [!NOTE]
> **macOS:** the Local Network privacy check identifies a program by its Mach-O LC_UUID, and Go's
> own linker writes none. Without one the daemon gets "no route to host" to the printer even after
> you allow it. The installer builds with `CGO_ENABLED=1 -ldflags -linkmode=external` and an ad-hoc
> `codesign` so the permission sticks across rebuilds. Allow k2eye under System Settings > Privacy
> & Security > Local Network the first time.

**What the stock AI does,** for comparison: it takes a BMP of the plate at set points during a
print, runs Creality's models on the printer, and queues plate photos for Creality's cloud in
`/mnt/UDISK/ai_upload`. openk2 stops all of that. k2eye does the checking on your own machine with
a model you picked.

---

## The clean room

[docs/cleanroom/](docs/cleanroom/) is the spec half of a clean-room rewrite. A clean room is how
you replace closed software without copying it: one side watches what the original does and writes
it down as a spec. A second side, which never sees the original, builds new code from the spec plus
public sources. The spec is the only thing that crosses over.

**Permission.** The owner of this printer authorized a clean-room rewrite of its software on
2026-10-15, for interoperability and a free-software replacement. Creality's own answer to GPL
source requests for these parts was that they can only provide compiled files.

| Spec | Covers |
|---|---|
| [README.md](docs/cleanroom/README.md) | The rules, source tags, the stack, the full process and port list, findings |
| [system-boot.md](docs/cleanroom/system-boot.md) | OpenWrt, procd, init order, partitions, swupdate, what survives an update, board firmware inventory |
| [core-ui.md](docs/cleanroom/core-ui.md) | master-server, display-server, audio-server, Monitor, the IPC between them, the print start sequence, safety duties |
| [network-cloud.md](docs/cleanroom/network-cloud.md) | web-server's ports and the device socket protocol, app/upgrade/wifi servers, the cloud hosts, the security problems |
| [klipper-extras.md](docs/cleanroom/klipper-extras.md) | The closed Klipper modules (CFS box, motors, probing, RS-485) from their public interface: gcode commands, status fields, error codes |
| [camera-ai.md](docs/cleanroom/camera-ai.md) | cam_app, the WebRTC streamers, timelapse, the AI checks and uploads |
| [STATUS.md](docs/cleanroom/STATUS.md) | Which specs and replacements are done, test results |
| [LOG.md](docs/cleanroom/LOG.md) | Who saw what and when, and each builder's statement that they only had the specs and public sources |
| [QUESTIONS.md](docs/cleanroom/QUESTIONS.md) | Questions the builders asked, and the answers checked on the printer |

**The rules,** short version:

- **Spec side** may watch anything the printer does: processes, files, ports, logs, IPC, timings,
  symbol and string names, and what happens through the public interfaces. Specs only write down
  behavior and interfaces. Every fact is tagged with how it was seen: **[O]** observed on the
  printer, **[I]** inferred from a closed binary's names, **[F]** read from a firmware file,
  **[D]** a standard or datasheet, **[M]** mainline open source.
- **Never in a spec:** copied code, pseudo-code from disassembly, decompiled listings, copied
  assets or AI models, secrets, or the printer's serial number.
- **Verify gate:** anything a replacement depends on (a handshake, a message a daemon must answer,
  a gcode sequence) is confirmed on the printer before it goes in as fact. What couldn't be
  confirmed is an open question, not a guess.
- **Build side** reads only `docs/cleanroom/`, `os/` and public sources (upstream Klipper,
  Moonraker docs, LVGL, OpenWrt, RFCs, OrcaSlicer). Never Creality binaries, never the spec side's
  scratch notes. Every openk2 component was written by builders working under those rules.
- **The Creality binaries we looked at are NOT in this repo and never will be.**

There is one retraction on record: an early note said master-server overrides the LED. That turned out to
be our own sampling artifact (one curl and one Python start per sample is too slow and too jittery
to time anything on a Mac). It was pulled, and the method is written down so it doesn't happen
again.

**Findings worth knowing if you own a K2,** with the details in the specs:

- **ADB is open to your whole network** on stock (`adbd` on `0.0.0.0:5037`).
- **The stock camera streamer leaks UDP sockets,** about 80 from finished sessions.
- **The stock AI queues plate photos for Creality's cloud.**
- **Klipper's idle timeout is effectively off on stock** (99999999 s). On stock, master-server's
  timer is the only thing that turns idle heaters off.
- **Creality's "open source" K2 repo is not complete:** the CFS, motor, probing and RS-485 modules
  ship only compiled inside a GPL-3.0 project. Public threads:
  [Creality forum](https://forum.creality.com/t/where-are-the-required-to-be-released-sources-for-crealitys-modifications-to-klipper-the-k2/30019),
  [CrealityOfficial discussion #126](https://github.com/orgs/CrealityOfficial/discussions/126),
  [Klipper discourse](https://klipper.discourse.group/t/creality-k2-plus-and-gpl-violations/22402/2).

**Method.** The process follows our own clean-room spec method plus
[Open Source Everything](https://github.com/zz2007327-code/Open-Source-Everything) (MIT), which we
pull from upstream at the start of each job: the verify gate, the division-of-labor log, spec
stripping with an interop exception, and a similarity self-check after each build. We plan to
contribute the device and firmware side of the method back upstream.

---

## Print costs

Every job gets a filament cost and an electricity cost, stored on the printer in
`/mnt/UDISK/k2ctl/jobs.json`. Jobs from before k2ctl was installed are filled in from
Moonraker's history the first time it starts. The touchscreen's Costs and Files screens use the
same numbers.

**Filament** is the most accurate part:

- The length is what Klipper actually pushed through the extruder for that job, so purges,
  color-change flushes and cancelled prints count as they happened.
- The grams use each filament's density from the gcode's slicer footer. A multicolor job is
  split between spools by the slicer's per-spool lengths.
- The price per kg comes from the table under **Prices** in the library. Put in what you
  actually pay; the defaults are rough US prices and only a starting point. When a type is
  missing from the table, the price the slicer wrote into the gcode is used.

**Electricity** is a closer estimate than a flat wattage, but still an estimate:

- While k2ctl runs, it reads how hard the bed and hotend heaters are working from Klipper
  every 4 seconds and multiplies by each heater's wattage, plus a base load for the board,
  motors, fans and CFS.
- Jobs, or parts of jobs, k2ctl did not watch are estimated from the bed and nozzle
  temperatures, using holding rates learned from the jobs it did watch. The job detail says
  how much of each job was metered.
- The hotend is 70 W (Creality's spec). Creality does not publish the K2's bed wattage, so
  the 700 W default is a guess. With a plug-in power meter you can run a print, compare,
  and fix the bed and base numbers under **Prices**.

Saving **Prices** reprices every job, since k2ctl keeps the raw grams and heater readings
and works the money out from them.

---

## Pricing a file before you print it

Tray menu > **Estimate print cost…**, then pick one or more files or drop them on the
window. You can also right-click a file in your file manager and open it with
**K2 print cost**, or run `K2ctl --cost FILE...` (installed as `k2ctl-tray` on Linux) from a terminal. On openk2, the
touchscreen's Files screen shows the same estimate for every file on the printer.

| File | What happens |
|---|---|
| `.gcode` from Creality Print or Orca | Priced as is |
| `.3mf` saved after slicing | The gcode inside it is used, one result per plate |
| `.3mf` not sliced | Sliced headless with the Creality Print command line first (about 20 seconds), one result per plate |
| `.3mf` with more than one color | The Creality Print command line cannot slice these. Slice in Creality Print, export the plate gcode, and pick that |
| `.stl` | Not supported. It needs slicer settings to mean anything, so slice it first |

The estimate uses the same prices as the library. It takes the slicer's time and scales it by
how long this printer really takes against the slicer's number (the median over your completed
jobs, usually a few percent over; ours is x1.05 over 72 prints).

On the duct from our wind tunnel project, the estimate said 257 g, 9h 50m and $5.11. The
real print used 258 g over 9h 31m and cost $5.10.

---

## Configuration

| Where | What |
|---|---|
| **Prices** in the dashboard's print library | Spool price per kg by type, electricity per kWh, heater and base wattages, room temperature, currency symbol |
| Tray menu > **Settings…** | Backend URL (`http://<printer-ip>:8085`), camera fallback URL, poll interval |
| `~/.config/k2ctl/tray.conf` | The same, plus `slicer=` (path to Creality Print for the estimator) |
| `deploy/local.env` | The printer's IP (and, for LAN HTTPS, its hostname) so the deploy scripts don't need it every time. The installer writes it; `deploy/local.env.example` shows the keys. Git ignores it |
| `deploy/profiles.json` | The filament catalog. Generated by `tools/filaments/gen_filaments.py`, which also writes matching Creality Print presets. `docs/filaments.md` has the dos and don'ts and where every number came from |
| `~/.config/k2eye/config.json` | k2eye: printer, providers and models, watcher on/off and its thresholds, tokens. See [docs/vision.md](docs/vision.md) |
| `/mnt/UDISK/openk2/etc/openk2.conf` | openk2: adb keep/off, mDNS, NTP servers, blocked IPs, settle time. Example: `os/system/openk2.conf.example` |
| `/mnt/UDISK/openk2/core.json` | k2core: safety timeouts, print steps to skip, device-socket compat on/off, power-loss resume (off). Example: `os/core/core.example.json` |
| `k2cam` config | Camera size and rate, allowed networks, optional token, timelapse, screen feed mode and CPU cap. Example: `os/media/k2cam.example.json` |
| k2screen Settings screen | Rotation, brightness, screen-off, touch fixes, effects level, ambient time, camera mode, overlay |

---

## How it works

```
k2ctl/
├── cmd/
│   ├── k2ctl/            # printer daemon entry point: flags, wiring
│   ├── k2eye/            # the camera + vision model + MCP daemon for your computer
│   └── k2share/          # outbound-only encrypted print status relay + widget.js
├── internal/
│   ├── api/              # HTTP + WebSocket API, light fades, printer capture, serves the dashboard
│   ├── moonraker/        # polls Klipper through Moonraker (:7125)
│   ├── cxws/             # Creality's device socket (:9999): CFS, camera, device state
│   ├── jobs/             # print library: costs, backfill, thumbnails, estimator
│   ├── profiles/         # filament catalog and per-bay overrides
│   ├── share/            # encrypted k2share publisher (UDP heartbeats + sealed TCP frames)
│   ├── state/            # the merged, thread-safe printer state
│   └── vision/           # k2eye: camera client, LLM providers, checks, MCP + HTTP + watcher
├── web/                  # React + Vite dashboard (three.js 3D view, 2D flat view, themes, status modals)
├── tray/                 # Qt 6 desktop & menu bar app (K2ctl) for Linux and macOS
├── rust/                 # Rust workspace (default v0.2.0-rust release, static ARMv7 musl)
│   └── crates/
│       ├── k2-proto/     #   shared Moonraker, CFS, and device-socket types
│       ├── k2-ota/       #   SWUpdate A/B OTA builder and boot verifier
│       ├── k2ctl/        #   dashboard backend, TLS/WS server, costs, library
│       ├── k2core/       #   core daemon, safety duties, device-socket compat, light fader
│       ├── k2cam/        #   V4L2 H.264, WebRTC, RTSP, Moonraker timelapse, screen feed
│       └── openk2/       #   openk2 CLI (switch, revert, heal, OTA)
├── deploy/               # printer install, init script, optional LAN HTTPS, screen icon, k2eye installer
├── tools/                # filament catalog generator, macOS .app packager, screenshot helpers
├── os/                   # Go/C/sh openk2 stack (v0.2.0-go release + shared C k2screen)
│   ├── core/             #   k2core (Go)
│   ├── screen/           #   k2screen (C, LVGL 9, zig cc or arm-linux-gnueabihf-gcc)
│   ├── media/            #   k2cam (Go, pion, gortsplib)
│   ├── slicer/           #   OrcaSlicer, PrusaSlicer, Cura profiles, check_gcode.py
│   ├── sensors/          #   optional ESP32 filament motion sensor firmware (feedwatch)
│   └── system/           #   openk2 install/switch/revert (busybox sh), openk2-heal.init + tests
├── docs/
│   ├── cleanroom/        # the clean-room specs
│   ├── vision.md         # k2eye
│   ├── share.md          # k2share protocol and setup
│   └── ...               # printer API map, touchscreen notes, filament guide, screenshots
└── re/                   # older reverse engineering notes for the stock touchscreen (NOT read by openk2 builders)
```

**k2ctl on its own:**

```
Klipper ─ Moonraker :7125 ─┐
                           ├─ k2ctl on the printer :8085 ─┬─ dashboard (any browser on the LAN)
Creality device socket ────┘   state, print library,      ├─ K2ctl desktop/menu bar app (Linux & macOS)
  :9999 (CFS, camera)          catalog, API               ├─ k2screen (openk2 touchscreen)
                                                          ├─ k2share relay (optional, outbound only)
                                                          └─ your scripts (JSON API)
```

k2ctl is one static Go binary with the dashboard built into it. It polls Moonraker every 2
seconds, keeps a live connection to the device socket (Creality's on stock, k2core's compat one
on openk2), merges both into one state, and pushes changes to browsers over a WebSocket. The
print library reads Moonraker's job history and the gcode files already on the printer.

---

## API

No auth, which is why it stays on the LAN.

| Method | Path | What it does |
|---|---|---|
| GET | `/api/status` | Merged printer state (Moonraker plus the device socket) |
| GET | `/api/ws` | The same, pushed live over a WebSocket |
| GET | `/api/sensors` | Raw Klipper sensor objects and device socket fields |
| GET | `/api/temps/history` | The last hour of temperatures, 2 s steps |
| GET | `/api/motion` | Live toolhead position and speed |
| GET | `/api/profiles` | Filament catalog |
| POST | `/api/profiles/reload` | Re-read the catalog from disk |
| POST | `/api/cfs/{box}/{slot}/material` | Set a CFS bay's filament |
| POST | `/api/print/{pause\|resume\|cancel}` | Job control (cancel needs `{"confirm":true}`) |
| POST | `/api/light` | Chamber light: `{"on": bool, "level": 0..1, "ramp_ms": n}`, fades by default. See [The chamber light](#the-chamber-light) |
| GET, POST | `/api/fans` | Read or set fans |
| POST | `/api/fans/recommended` | Apply the loaded filament's recommended fan settings |
| POST | `/api/chamber` | Exhaust fan threshold |
| POST | `/api/gcode` | Run gcode |
| GET | `/api/files`, `/api/files/gcode?path=` | Gcode files on the printer, and one file's contents |
| GET | `/api/jobs` | Print library: every job with grams, kWh and cost, plus totals |
| GET | `/api/jobs/{id}/thumb` | A job's slicer thumbnail |
| GET, POST | `/api/costs/settings` | Prices and wattages. POST reprices every job |
| POST | `/api/costs/estimate` | Price a sliced gcode: `{"name", "head", "tail"}` (first ~600 kB and last ~80 kB of the file) |
| POST | `/api/camera/offer` | WebRTC offer for the camera, passed through to the printer's streamer |
| GET | `/api/camera/capture.jpg?w=` | The frame the printer's own AI last captured, as JPEG (`X-Capture-Age` in seconds; only fresh during a print on stock) |
| GET | `/api/camera/snapshot.jpg?w=` | A still from k2cam (openk2), scaled to `w` |
| GET | `/api/timelapse/frames`, `/api/timelapse/frame/{n}.jpg?w=` | The timelapse so far: frame count, and frame `n` (or `latest`) as JPEG, from k2cam |
| GET, POST | `/api/share` | Share my print status (docs/share.md): settings and the publisher's state; POST changes `enabled`, `include_camera`, `include_lapse`, `include_model`, the intervals |
| POST, DELETE | `/api/share/link` | Pair with a relay from a `k2share2://` link, or forget it |
| POST | `/api/share/test` | Send a status to the relay now |
| GET | `/api/history`, `/api/version` | Moonraker's raw history, k2ctl version |

**Examples:**

```bash
# what is it doing
curl -s http://<printer-ip>:8085/api/status | jq '.job'

# what have all the prints cost
curl -s http://<printer-ip>:8085/api/jobs | jq '.totals'

# set your spool prices and electricity rate (every job reprices)
curl -s -X POST http://<printer-ip>:8085/api/costs/settings \
  -d '{"kwh_price":0.14,"price_per_kg":{"PLA":16.99,"PETG":17.99}}'

# fade the light to 40 % over 2 seconds
curl -s -X POST http://<printer-ip>:8085/api/light -d '{"on":true,"level":0.4,"ramp_ms":2000}'

# pause
curl -s -X POST http://<printer-ip>:8085/api/print/pause
```

**Other APIs in this repo:** k2core's Moonraker methods are in [os/core/API.md](os/core/API.md),
k2cam's endpoints in [os/media/README.md](os/media/README.md), and k2eye's HTTP API and MCP tools in
[docs/vision.md](docs/vision.md).

---

## What it touches on the printer

**k2ctl:**

- `/mnt/UDISK/k2ctl/`: the binary, `profiles.json`, `bays.json` (rainbow bay colors),
  `jobs.json` (the print library), `thumbs/` (job thumbnails, about 20 kB each), and
  backups of anything else we change.
- `/etc/init.d/k2ctl`: the service, enabled, listening on 8085. `deploy/deploy.sh` puts it
  there and `install.sh --uninstall --printer IP` removes both.
- Optional, not done by the installer, all for HTTPS on your LAN:
  `deploy/install-443.sh` moves Creality's own HTTPS from 443 to 8443 so k2ctl can serve a
  real certificate on 443 (`deploy/PORT-443-NOTES.md` says how and why),
  `deploy/push-cert.sh` copies a Let's Encrypt certificate over, and
  `deploy/printer-ui-logo.sh` puts the k2ctl icon in the stock touchscreen's top bar. Each has
  `--revert`, and a firmware update undoes all three anyway. A certificate makes the
  browser happy on your LAN. It does NOT make k2ctl safe to expose.

**openk2 (only if you install it):**

- `/mnt/UDISK/openk2/`: `bin/` (k2core, k2screen, k2cam, openk2), `etc/` (configs), `state/`
  (what was enabled before, fault history), `log/` and `logs/`, `klipper/` (optional includes).
- `/etc/init.d/openk2` and the `/usr/sbin/openk2` link.
- While switched: the stock init scripts listed above disabled, a marked block in `/etc/hosts`,
  `/etc/nsswitch.conf` (backed up first), unreachable routes, NTP settings (old values saved),
  and `/etc/hotplug.d/usb/61-openk2-camera`. `openk2 revert` undoes every one of them.

**k2eye** touches nothing on the printer. It only reads the camera and Moonraker, and pauses
through Moonraker when the watcher is on and a fail is confirmed.

---

## Building by hand

**Rust stack (`v0.2.0-rust`).** Needs Rust with the `armv7-unknown-linux-musleabihf` target and Node 18+ for the web dashboard:

```bash
cd web && npm install --no-audit --no-fund && npm run build && cd ..
cd rust
cargo test -p k2core -p k2cam -p k2ctl -p openk2
cargo build --release --target armv7-unknown-linux-musleabihf -p k2core -p k2cam -p k2ctl -p openk2
```

**Go stack (`v0.2.0-go`).** Needs Go 1.22+, Node 18+, cmake, a C++ compiler, Qt 6 (Widgets, Network, and WebEngine for the webcam window), `unzip`, and sshpass if you don't have an SSH key on the printer.

```bash
make web backend      # dashboard + a binary you can run on the desktop
make arm              # static ARMv7 binary for the printer
deploy/deploy.sh IP   # copy it over, install the init script, start it
make tray             # Qt tray app; cmake --install tray/build --prefix ~/.local
make run PRINTER=IP   # run the backend on the desktop against the printer instead
make eye              # k2eye for this computer; make eye-install to set it up
```

`install.sh` does all of that in order (except k2eye).

**openk2.** Each part has its own BUILD.md with exact versions and what was built from what:
[core](os/core/BUILD.md), [screen](os/screen/BUILD.md), [media](os/media/BUILD.md),
[slicer](os/slicer/BUILD.md), [system](os/system/BUILD.md).

| Part | Needs | Build |
|---|---|---|
| k2core (Rust) | Rust + `armv7-unknown-linux-musleabihf` | `cargo build --release --target armv7-unknown-linux-musleabihf -p k2core` in `rust/` |
| k2core (Go) | Go | `make -C os/core arm` (static ARMv7), `go test -race ./...` in `os/core` |
| k2screen | `zig` 0.13.0 or `arm-linux-gnueabihf-gcc`, git, make, python3 | `make -C os/screen deps` once (LVGL v9.2.2 and cJSON v1.7.18, pinned), then `make -C os/screen arm` (or static `arm-linux-gnueabihf-gcc`). A desktop simulator build renders every screen to PNG |
| k2cam (Rust) | Rust + `armv7-unknown-linux-musleabihf` | `cargo build --release --target armv7-unknown-linux-musleabihf -p k2cam` in `rust/` |
| k2cam (Go) | Go | `make -C os/media arm`, `go test -race ./...` in `os/media` |
| openk2 (Rust) | Rust + `armv7-unknown-linux-musleabihf` | `cargo build --release --target armv7-unknown-linux-musleabihf -p openk2` in `rust/` |
| openk2 (sh) | sh, shellcheck (optional) | `os/system/tests/run.sh` runs 200+ checks against a fake printer tree |
| slicer | Python 3 | `python3 os/slicer/check_gcode.py file.gcode` |

**On a Mac** (how all of openk2 and k2eye were built): Go and Node from their official tarballs
in `~/.local/opt` work fine, and zig cross-compiles the screen without any ARM toolchain. If your
repo sits in a folder that syncs to a cloud drive, keep `web/node_modules` out of it (we symlink
it to `node_modules.nosync`), or the sync chews on 30,000 files.

---

## Troubleshooting

**The dashboard does not load:**
- Check the IP on the touchscreen under Settings > Network.
- Look at the log: `ssh root@<printer-ip> 'logread | grep k2ctl | tail -30'`
- After a printer reboot give it a minute. `/mnt/UDISK` mounts late and the service waits for it.

**The dashboard is blank or the model card says it failed:**
- Your browser probably has no working WebGL. Add `?fx=basic` to the URL, or pick basic in the
  footer. The model then draws flat in 2D.

**Progress or the layer count looks wrong:**
- The device socket sometimes reports numbers for a job it did not start (prints started
  from Moonraker or Fluidd). k2ctl checks them against Moonraker's position in the file and
  uses that when they disagree. If the layer reads 0 mid-print, the view works the layer out
  from progress.

**The library's prices look off:**
- Set your spool prices and electricity rate under **Prices**. The defaults are placeholders.
- A material marked "type from filename" had no slicer footer. Its grams are still Klipper's
  real length at the density for that type.

**A `.3mf` will not price in the tray:**
- It is probably multicolor. Slice it in Creality Print, export the plate gcode, and pick that.
- Check Creality Print is at `/usr/bin/CrealityPrint`, or set `slicer=` in `~/.config/k2ctl/tray.conf`.

**Scrolling is slow on an older machine:**
- The 3D view pauses while you scroll and stops drawing when it is off screen. If it is
  still slow, pick lite or basic in the footer, or turn on "reduce motion" in your OS.

**The tray icon does not show up:**
- Your desktop needs a system tray (KDE, Cinnamon and XFCE have one; stock GNOME needs the
  AppIndicator extension).
- Run `k2ctl-tray` (Linux) or `K2ctl.app/Contents/MacOS/K2ctl` from a terminal to see its errors.

**k2eye on a Mac says "no route to host":**
- Allow k2eye under System Settings > Privacy & Security > Local Network. If it is allowed and
  still fails, it was built without an LC_UUID; rebuild with `deploy/k2eye/install.sh`, which
  links it with the system linker and signs it.

**OrcaSlicer's command line exits and writes nothing:**
- Flatten the presets (no `inherits`), keep the stock printer name, and check
  `retraction_distances_when_cut` is between 10 and 18. See [Printing from free slicers](#printing-from-free-slicers).

**After `openk2 revert` the camera is dead:**
- The stock `auto_uvc.sh` fails if something still holds the camera, writes a bad
  `/tmp/.cam_version`, and cam_app dies silently. revert now guards against this, but if it
  happens: make sure nothing holds `/dev/video0`, delete `/tmp/.cam_version` and the cam pid
  files, and run `auto_uvc.sh add` again. A power cycle also fixes it.

**`openk2 switch` says something came back:**
- Something restarted a stock daemon twice. Run `openk2 revert`, then `openk2 status`, and look
  at `/mnt/UDISK/openk2/log/openk2.log`.

**adb isn't back after revert:**
- Its init script sets the USB gadget up differently on a running system. A reboot brings it
  back.

**Never fix anything by restarting Klipper.** On the K2 a Klipper restart can trip the MCU into a
shutdown that needs a power cycle anyway. Power-cycle the printer instead.

---

## Known issues

| Issue | Where | Notes |
|---|---|---|
| Power-loss resume is off | k2core | On purpose until it's verified |
| `k2cam` runs ~27 fps with chamber light off | k2cam | UVC auto-exposure stretches frame time in a dark chamber; with the light on it approaches 30 fps |
| k2ctl's LAN HTTPS certificate needs renewal when expired | deploy | Plain HTTP on 8085 keeps working if the cert lapses |

---

## Roadmap

1. Multi-color test print on openk2 (CFS mid-print color changes from mainline Orca and Creality Print).
2. Upstream contributions, each only with the owner's OK:
   - the "Creality K2 Moonraker" system profile for mainline OrcaSlicer, with the fix for the
     out-of-range `retraction_distances_when_cut` in the stock K2 profile;
   - our device and firmware method to Open Source Everything.
3. Power-loss resume, once we've verified what Creality's resume really does.
4. Klipper's closed modules (CFS, motors, probing), clean-room, run in shadow mode beside the stock
   ones and compared on real prints before anything switches.
5. Board firmware stays out of scope.

---

## FAQ

**Can I get to it from outside my house?**
Only through a VPN back to your home network. Never with a port forward or a public tunnel.
See [the warning](#lan-only).

**Does it use the Creality cloud?**
k2ctl doesn't. openk2 blocks it outright while switched.

**Does it restart Klipper or change the printer's config?**
No. Deploying or updating k2ctl restarts only k2ctl, which is safe in the middle of a print.
openk2 never restarts Klipper either. Its optional Klipper includes take effect at the next power
cycle, and only if you enable them.

**Can openk2 brick my printer?**
It doesn't touch the bootloader, the kernel, Klipper or any board firmware, only userland programs
on the data partition plus a few config files it backs up. `openk2 revert` puts it all back, and we
tested that on the real printer. That said, it is experimental software running a hot, fast
machine, so watch the first prints.

**Does Creality Print still work under openk2?**
Yes, on the LAN. Creality Print 7.3 connects over `k2core`'s device-socket compat (ports 9999 and
80) and `k2cam`'s WebRTC endpoint (port 8000): LAN discovery, Send and Print (with CFS slot mapping
and live `prep` / `selfTestStep` status while the CFS loads), the file list, CFS bays, temperatures,
fans, speed, load/unload, and the live camera all work. Cloud features don't, on purpose.

**Do I need openk2 to use k2ctl?**
No. k2ctl works on the stock printer and that is the stable setup. openk2 is optional.

**Does it work on a K2 Pro or K2 Plus?**
Untested. They run the same software, so k2ctl may well work. openk2 will need its checks
(model, max Z, bed size) adjusted. If you try it, please tell us how it went.

**What happens after a firmware update?**
k2ctl: open the dashboard. If it is gone, run the install line again. openk2: everything lives on
`/mnt/UDISK` and the overlay, so the switch survives an update, but a new firmware with new
daemons won't be known to openk2 until we add them. Revert, update, check, then switch again.

**How accurate are the costs?**
Filament grams are what the printer really extruded. The money is only as good as the prices
you enter. Electricity is an estimate built from the heaters' real duty and wattages we
could not all confirm. See [Print costs](#print-costs).

**Is the AI going to cancel my print because of a shadow?**
The k2eye watcher is off by default, and so is its pausing. With both on, it needs 2 confident
fails in a row before it pauses (it never cancels), and with two models the default policy only
fails when both say fail.

---

## Credits and dependencies

| Project | What we use it for | License |
|---|---|---|
| [Klipper](https://www.klipper3d.org) and [Moonraker](https://github.com/Arksine/moonraker) | The printer firmware and API everything here talks to (Creality's builds ship on the K2) | GPL-3.0 |
| [React](https://react.dev) and [Vite](https://vitejs.dev) | The dashboard | MIT |
| [three.js](https://threejs.org) | The 3D toolpath view | MIT |
| [Tokio](https://tokio.rs), [Axum](https://github.com/tokio-rs/axum), and [tokio-tungstenite](https://github.com/snapview/tokio-tungstenite) | Async runtime, HTTP, and WebSockets in the Rust stack | MIT |
| [webrtc-rs](https://github.com/webrtc-rs/webrtc) | Rust `k2cam` WebRTC server | MIT / Apache-2.0 |
| [gorilla/websocket](https://github.com/gorilla/websocket) | WebSockets in the Go stack (`k2ctl`, `k2core`, `k2cam`) | BSD-2-Clause |
| [Pion WebRTC](https://github.com/pion/webrtc) | k2eye's camera client and Go `k2cam`'s WebRTC server | MIT |
| [gortsplib](https://github.com/bluenviron/gortsplib) and [mediacommon](https://github.com/bluenviron/mediacommon) | Go `k2cam`'s RTSP server and MP4 timelapse | MIT |
| [LVGL](https://lvgl.io) v9.2.2 (with its bundled lodepng and TJpgDec) | k2screen | MIT (TJpgDec: ChaN's permissive license) |
| [cJSON](https://github.com/DaveGamble/cJSON) v1.7.18 | k2screen | MIT |
| [zig](https://ziglang.org) 0.13.0 | Cross-compiling k2screen to static ARMv7 | MIT |
| [FFmpeg](https://ffmpeg.org) | k2eye decodes camera frames with it; k2cam uses the copy already on the printer for stills and the screen feed (not bundled) | LGPL/GPL |
| [Qt 6](https://www.qt.io) | The tray app | LGPL-3.0 |
| [Oxanium](https://fonts.google.com/specimen/Oxanium), [Plus Jakarta Sans](https://fonts.google.com/specimen/Plus+Jakarta+Sans), and [JetBrains Mono](https://www.jetbrains.com/lp/mono/) (via `@fontsource-variable/*`) | Self-hosted dashboard variable fonts | OFL-1.1 |
| [Montserrat](https://github.com/JulietaUla/Montserrat) (as bundled in LVGL) | k2screen font | OFL-1.1 |
| [OrcaSlicer](https://github.com/OrcaSlicer/OrcaSlicer), [PrusaSlicer](https://github.com/prusa3d/PrusaSlicer), [Cura](https://github.com/Ultimaker/Cura) | The slicers our profiles are for (not bundled) | AGPL-3.0 / AGPL-3.0 / LGPL-3.0 |
| [Open Source Everything](https://github.com/zz2007327-code/Open-Source-Everything) | Clean-room method (verify gate, labor log, similarity check) | MIT |
| [Creality Print](https://www.creality.com/pages/download-software) | Headless slicing for `.3mf` estimates (not bundled) | Creality's terms |

k2ctl and openk2 are independent projects. They are not affiliated with or endorsed by Creality.
Creality and K2 are Creality's trademarks.

---

## Contributing

Issues and pull requests are welcome, especially from K2 Pro and K2 Plus owners.

- Read `docs/` before touching the printer side; the watchdog and port notes are there because we
  hit them.
- **openk2 code is clean-room.** If you work on anything under `os/`, read only `docs/cleanroom/`,
  `os/`, and public sources. Do NOT read Creality binaries, decompile anything, or use the older
  `re/` notes or `docs/touchscreen-ui.md`. Add your row to `docs/cleanroom/LOG.md` saying what you
  read. If a spec is unclear, add a question to `docs/cleanroom/QUESTIONS.md` and pick the safest
  behavior, never a guess that moves a motor or heats something.
- Spec-side work (watching the printer) follows the rules in
  [docs/cleanroom/README.md](docs/cleanroom/README.md): no copied code, no secrets, no serial
  numbers, every fact tagged.

Questions, bugs, or a variant it does not handle: **github@falcontechnix.com**

---

## License

k2ctl and openk2 are licensed under the [GNU General Public License v3.0](LICENSE). You can use,
change and share them. If you share a changed version, it has to stay GPL-3.0 with its source
available too.

- **k2ctl, openk2, k2eye, the specs**: [GPL-3.0](LICENSE), © sworrl / Falcon Technix
- **Klipper, Moonraker**: GPL-3.0, their authors
- **React, Vite, three.js, Pion, gortsplib, LVGL, cJSON, zig**: MIT; **gorilla/websocket**:
  BSD-2-Clause; **Qt 6**: LGPL-3.0; **Space Grotesk, IBM Plex Mono, Montserrat**: OFL-1.1.
  All compatible with GPL-3.0.

---

<div align="center">

<a href="https://falcontechnix.com"><img src="assets/ft-logo-full.png" width="200" alt="Falcon Technix"></a>

a Falcon Technix tool

[Install](#install) · [openk2](#openk2-the-open-printer-stack) · [Issues](https://github.com/sworrl/k2ctl/issues) · github@falcontechnix.com

</div>
