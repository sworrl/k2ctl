# K2ctl

The desktop and menu bar app for the Creality K2 through k2ctl. One window with a sidebar of
pages, a menu bar item (macOS) or tray icon (Linux, Windows) that shows the print's state and
holds the printer's controls, notifications when a print starts, finishes, pauses or faults, and
a cost estimator you can drop sliced files on.

It talks to the k2ctl on the printer over its plain-http LAN API (`http://<printer-ip>:8085`),
the same JSON the dashboard uses, polling `/api/status` every two seconds. Qt 6 Widgets and
Network only, C++17, CMake. macOS first; Linux and Windows build from the same sources.

<img src="shots/overview.png" width="720" alt="K2ctl overview page">

## The pages

| Page | What it shows |
|---|---|
| **Overview** | The job card: a progress ring, the file, a state pill, layer, time left and when it is done, with Pause/Resume, Cancel, the chamber light and "recommended fans" one click away. Nozzle, bed and chamber tiles with sparklines of the last half hour (`/api/temps/history`), the CFS box, the printer, and a camera still every ten seconds. |
| **Model** | The live toolpath. The gcode is read from the printer once (`/api/files/gcode`) and drawn by openk2's own rasteriser (`os/screen/src/toolpath.c`, compiled in as C): iso or top view, drag to turn, orbit, the printed part in the filament colours to the file position k2ctl reports (`job.file_progress`), the newest extrusion hot, the rest a ghost. Any file on the printer can be previewed while nothing prints. |
| **Timelapse** | The frames k2cam has kept so far (one per layer, `/api/timelapse/*`), looping at 6 fps with a hold on the newest, a scrubber, and "save frame as image" (full size). |
| **Camera** | A still every second by default (`/api/camera/snapshot.jpg`; on an older k2ctl the printer's own capture), pause, save still, and the dashboard's WebRTC live view (embedded when the build has Qt WebEngine, else in the browser). |
| **CFS** | Every box and bay with its colour (gradient for a rainbow spool), what is loaded, temperatures, the feeding bay. Click a bay to pick a profile from the catalog (searchable, grouped by vendor, CFS compatibility shown with the reason), change its colour, or set a rainbow list. A soft refusal (409 `cfs_incompatible`) offers "Load anyway"; a hard one (flexible filament) is explained and has no override. |
| **Costs** | The ledger (`/api/jobs`): totals, every print with its thumbnail, duration, filament, energy and cost; and the estimator (drop `.gcode` or `.3mf` files, the first 600 KB and last 80 KB go to `POST /api/costs/estimate`; an unsliced `.3mf` is sliced with the Creality Print command line first). |
| **Sensors** | Every reading the printer reports: temperatures, fans, speed and flow factors, position, the CFS, all Klipper objects and the raw device-socket fields, each with a live graphic (bars, sparklines, fan arcs, LEDs, swatches). Filter box, Copy JSON. |
| **Share** | Share my print status (`docs/share.md`): paste the pairing link, choose what goes out, watch the feed (transport, last ack, loss, seq, what was sent), send a test, copy the embed snippet with `data-pubkey`, unpair. |
| **Settings** | The k2ctl URL with a connection check, poll intervals, notifications, start at login, appearance (dark, or a lighter reading of the same palette), the MJPEG fallback and the slicer path. |
| **About** | Versions, the printer, diagnostics to copy. |

The menu bar item is the print at a glance, in the manner of HioneBuild's but with k2ctl's
marks: the nozzle glyph in the bar's ink inside a ring that fills clockwise with the dashboard's
five-colour spectrum as the print goes, a light running along the filled part (a few frames a
second, only while printing), a spectrum comet while it heats and homes, and the state as the
ring's colour with a small badge: amber with the two bars when paused, red with a "!" on an
error, green with a check when complete, grey and struck through when offline; printer errors
add a red dot top right. It has an outline so it reads on any wallpaper behind a translucent bar,
and follows the system's light or dark bar. Settings can switch it to a one-colour template item
the system tints (`K2ctl --tray-shots DIR` renders every state to PNGs). Below it: status lines
(job, time left, temperatures, fans, printer errors), the Filament Slots submenu (profile picker,
colour, rainbow), Pause/Resume, Cancel (asks first), the chamber light, the Fans submenu
(presets, custom, apply recommended), and the pages. Guarded actions (pause, cancel, unpair) ask in a dialog with the safe choice as
the default; results and failures come as toasts on the window, or notifications when it is
closed. Clock times are 24-hour everywhere.

The app icon (window, Dock, About, the `.icns`) is the repo's one icon,
`assets/k2ctl-icon-1024.png`, compiled in as a Qt resource. Everything else is drawn in code
(symbols, the menu bar template image, the tray glyph and its state badges); no other image
files ship with the app.

## Build

```sh
# macOS (Qt in ~/.local/Qt/6.8.3/macos, cmake and ninja in ~/.local/Qt/venv/bin)
export PATH="$HOME/.local/Qt/venv/bin:$PATH"
SDK=/Library/Developer/CommandLineTools/SDKs/MacOSX15.5.sdk   # one with a complete libc++ (see tools/package-macos.sh)
cmake -S tray -B tray/build -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_PREFIX_PATH="$HOME/.local/Qt/6.8.3/macos" -DCMAKE_OSX_DEPLOYMENT_TARGET=12.0 \
  -DCMAKE_OSX_SYSROOT="$SDK" -DCMAKE_CXX_FLAGS="-nostdinc++ -isystem $SDK/usr/include/c++/v1"
cmake --build tray/build -j 4
./tray/build/K2ctl.app/Contents/MacOS/K2ctl --check http://192.168.13.215:8085

# Linux (qt6-base-dev) and Windows (Qt 6 with MSVC or MinGW): plain CMake
cmake -S tray -B tray/build -DCMAKE_BUILD_TYPE=Release && cmake --build tray/build -j
```

`K2CTL_WEBENGINE=OFF` skips the optional Qt WebEngine lookup. The CMake target is `K2ctl`; the
bundle id is `com.falcontechnix.K2ctl`. `k2ctl-tray.desktop` and `k2ctl-cost.desktop` are the
Linux desktop entries (`install.sh` puts them in place as before).

### Command line

| | |
|---|---|
| `K2ctl` | the menu bar app |
| `K2ctl --check [URL]` | connect to URL (or the saved backend), print printer, state, temps, CFS, ledger, exit 0 when it answers |
| `K2ctl --open [SECTION]` | open the window on a page at start (`overview`, `model`, `timelapse`, `camera`, `cfs`, `costs`, `sensors`, `share`, `settings`, `about`) |
| `K2ctl --cost [FILE...]` | only the estimator window ("Open with" in a file manager) |
| `K2ctl --screenshot DIR` | open every page, save `DIR/<page>.png`, exit; reads the printer, never sends a control command |
| `K2ctl --write-icon FILE SIZE` | the app icon as a PNG at SIZE px (the embedded artwork, scaled) |

Environment: `K2CTL_SERVER=http://...` uses another backend for one run without saving it;
`K2CTL_THEME=light|dark` forces the appearance for one run.

## Package (macOS)

```sh
tools/package-macos.sh             # dist/K2ctl-<ver>-macos.zip, universal, ad-hoc signed
tools/package-macos.sh --install   # also replace /Applications/K2ctl.app and start it
```

The script makes the `.icns` from `assets/k2ctl-icon-1024.png` (`sips` + `iconutil`), builds
both architectures, runs `macdeployqt`,
signs ad hoc (set `K2CTL_SIGN_ID` to a keychain identity for a stable signature) and zips the
bundle. Start at login is on by default on the first run (a LaunchAgent that restarts the app
after a crash); Settings turns it off.

## Screenshots

`tray/shots/` holds one PNG per page from `K2ctl --screenshot tray/shots` against the printer.

## Settings

QSettings `FalconTechnix/K2ctl` (`~/Library/Preferences/com.falcontechnix.K2ctl.plist` on macOS,
`~/.config/FalconTechnix/K2ctl.conf` on Linux). The first run takes the backend from the old
tray's `~/.config/k2ctl/tray.conf` when there is one, so the Linux installer's `backend=` line
still works.
