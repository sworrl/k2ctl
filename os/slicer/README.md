# Slicer profiles for the Creality K2 (F021) over Moonraker

Profiles that let free slicers print to the K2 and its CFS through Moonraker on port 7125, using the
stock `START_PRINT` / `END_PRINT` macros and plain `T0`..`T3` tool changes. Built from
`docs/cleanroom/klipper-extras.md` section 17 and public slicer sources. Nothing here changes the
printer; Klipper, its macros and Moonraker stay stock.

| Path | What it is |
|---|---|
| `orca/user/` | Two OrcaSlicer user presets (printer + process) that work today on a stock OrcaSlicer 2.4.x install. Start here. |
| `orca/upstream/` | The same printer as a system profile for mainline OrcaSlicer, laid out like their repo, plus `k2-moonraker.patch` and `PR.md`. Not submitted. |
| `prusaslicer/Creality_K2_Moonraker.ini` | PrusaSlicer config bundle: printer, one process, PLA/PETG/ABS. |
| `cura/` | Cura machine definition plus four extruder definitions (one per CFS slot). |
| `check_gcode.py` | Checks a sliced file has what the printer needs. Python 3, stdlib only. |

## What the G-code looks like

```
; multicolor_method = 0          (the firmware's default anyway; keeps bare Tn lines live)
; MINX = .. MINY = .. MAXX = .. MAXY = ..
START_PRINT EXTRUDER_TEMP=<first layer> BED_TEMP=<first layer>
T<first tool>                     (the CFS loads, flushes into the chute, wipes)
M109 S<temp>
<purge line along X=0 then Y=0>
...
T<n>                              (each colour change; the box cuts, unloads, loads and flushes)
...
END_PRINT
```

- No wipe tower and no ramming. The box flushes into the chute at the back by itself (17.1).
- One `Tn` per real change. On a multi-colour job the start G-code skips its own `T` and the
  slicer's first tool change does the load and the purge line, so the first slot is not loaded
  twice. Single-colour jobs load from the start G-code.
- No `M73`, `M117` or `RESPOND` (the K2 has no `display_status`; they only produce "Unknown command").
- Thumbnails are PNG (96x96 and 300x300 in Orca/Prusa), which Moonraker and Fluidd show.
- Footer keys the firmware reads (`filament_type`, `filament_settings_id`, `flush_volumes_matrix`,
  `flush_multiplier`, layer markers) come from Orca's own config block. Prusa and Cura do not write
  the flush keys, so the box falls back to its own colour-pair flush formula there.

## OrcaSlicer

### Install (works now)

1. In OrcaSlicer add the stock Creality K2 printer once (Printer > Add > Creality > K2, 0.4 nozzle).
   The user presets inherit from it, so it has to be installed.
2. File > Import > Import Configs, and pick both files in `orca/user/`:
   - `K2 Moonraker 0.4 (user).json` (printer)
   - `0.20mm Standard K2 Moonraker (user).json` (process, wipe tower off)
3. Select printer "K2 Moonraker 0.4 (user)". All the stock K2 filaments and processes show up for it.
   If you use another stock K2 process, turn the prime tower off in it (Others > Prime tower).

The printer preset starts with `MATERIAL_CHECK CANCEL=1`, the owner's material guard macro. Delete
that line on a printer that doesn't have the macro (Klipper only prints "Unknown command", but
there is no point sending it).

### Connect

Printer settings > the wifi/network icon next to the printer name:

- Host type: Octo/Klipper. Hostname: `192.168.13.215:7125`. API key: blank.
- Device UI: `http://192.168.13.215:4408` (Fluidd).
- Press Test. Octo/Klipper talks to Moonraker through Moonraker's OctoPrint emulation
  (`[octoprint_compat]` in `moonraker.conf`). If Test fails with a 404, that section is off on the
  printer. Switch Host type to "Moonraker (Klipper)" (it is in OrcaSlicer 2.4.2), which uses
  Moonraker's own upload API and needs nothing on the printer.
- "Upload and Print" uploads to `gcodes/` and starts it through Moonraker.

### Upstream system profile

`orca/upstream/` adds "Creality K2 Moonraker" 0.2/0.4/0.6/0.8 nozzle variants under the existing
Creality K2 model, 21 processes (one per stock K2 process, prime tower off) and adds the new variants
to the 50 stock K2 filament profiles. To try it before it is merged, apply the patch to an OrcaSlicer
checkout at commit `109d09e` and build, or copy `resources/profiles/` over a local install's
`system` folder (OrcaSlicer replaces that on the next profile update). Details and checks run are in
`orca/upstream/PR.md`.

## PrusaSlicer

1. File > Import > Import Config Bundle > `prusaslicer/Creality_K2_Moonraker.ini`.
2. Pick printer "Creality K2 (Moonraker)". The printer has 4 extruders with "Single Extruder Multi
   Material" on, one per CFS slot. Assign filaments in the plater.
3. Connect: Printer settings > Physical printer (the cog next to the printer list) > add one.
   - If your PrusaSlicer lists "Klipper (via Moonraker)", use that with `192.168.13.215:7125`.
   - Otherwise use OctoPrint with the same address. That needs `[octoprint_compat]` on Moonraker,
     same as above. PrusaLink does NOT work: Moonraker does not emulate the PrusaLink API.
4. Leave binary G-code off (Klipper reads only text). The bundle sets it off already.

The bundle has one process (0.20 mm) and three filaments. The speeds are copied from the stock
Orca K2 0.20 mm profile; anything not set uses PrusaSlicer defaults.

## Cura

1. Help > Show Configuration Folder. Copy `cura/definitions/creality_k2_moonraker.def.json` into
   its `definitions/` folder and the four `cura/extruders/*.def.json` into `extruders/` (create the
   folders if missing). Restart Cura.
2. Add printer > Non UltiMaker printer > Creality3D > "Creality K2 (Moonraker)".
3. Connect, either:
   - the "OctoPrint Connection" plugin from the Marketplace (fieldOfView), pointed at
     `192.168.13.215:7125`. Needs `[octoprint_compat]` on Moonraker; set `enable_ufp: False` there
     so Cura sends plain G-code; or
   - the Cura2MoonrakerPlugin (github.com/emtrax-ltd/Cura2MoonrakerPlugin), which uses Moonraker's
     own API. Install it by hand from its releases.
4. Thumbnails: Extensions > Post Processing > Modify G-Code > Add "Create Thumbnail", 300 x 300,
   "Thumbnail Begin/End" on.

The four extruders share one heater and one nozzle (`machine_extruders_share_heater` and
`_share_nozzle`), so Cura never sends `M104 T1` style commands, which this Klipper would reject. The
end G-code writes a `; filament_type = ` line for all four slots, used or not.

## Slot mapping for multi-colour

The slicer's filament number is the tool number. With one CFS:

| Slicer filament | Gcode | CFS slot |
|---|---|---|
| 1 | T0 | T1A |
| 2 | T1 | T1B |
| 3 | T2 | T1C |
| 4 | T3 | T1D |

That holds while `box.map` is identity, which it is after boot and after a screen-started job ends
(17.2). Moonraker jobs don't change it. So either set up the slicer's filament list in slot order,
or remap before starting, one pair per command, from Fluidd's console:

```
BOX_MODIFY_TN T1A=T1C
```

That makes T0 feed slot C. Set it back with `BOX_MODIFY_TN T1A=T1A`, or let the next screen job
reset it. A second CFS adds T4..T7 (T2A..T2D); with only one unit, `T4` and up fail.

The CFS has to be enabled for printing: `box.enable` must be 1. The touchscreen sends
`BOX_ENABLE_CFS_PRINT ENABLE=1` before its own jobs; it seems to persist, but if a Moonraker job
skips loading, send it once from the console.

## Check a file before sending it

```
python3 check_gcode.py job.gcode               # one CFS
python3 check_gcode.py --cfs-units 2 job.gcode # two units
python3 check_gcode.py --rack job.gcode        # external spool, expects no Tn
python3 check_gcode.py --json *.gcode
```

Errors (exit 1): no `START_PRINT`, missing or non-numeric `EXTRUDER_TEMP`/`BED_TEMP`, temps over
the master-server limits, extrusion or a `Tn` before `START_PRINT`, no `END_PRINT` or one before the
last extrusion, `multicolor_method` other than 0, `T` beyond the connected units, `M104/M109 T1+`,
binary G-code, broken thumbnails, Z over 270. Warnings: missing footer metadata, no thumbnails,
repeated `T` of the loaded tool, `M73`/`M117`/`RESPOND`, moves off the bed, M8200 mixed in, a
Creality Print header claim.

## Known limits

- External rack prints: the profiles always emit a `T` for the first filament, and in style 0 a
  `Tn` goes to the CFS even when the CFS is disabled (17.5). For a rack job delete the `T` line
  from the start G-code in a copy of the printer preset.
- No bed mesh per job. `START_PRINT` uses the saved `default` mesh. Add `BED_MESH_CALIBRATE` after
  `START_PRINT` in the start G-code for a fresh full mesh (slower).
- Moonraker jobs skip what the touchscreen does first: material/slot conflict check, slot remap,
  `PRINT_PREPARED` (so `START_PRINT` does its own homing and nozzle clean, about 12 min
  start-to-first-line on the screen path for comparison).
- The stock touchscreen validates files it starts itself, including the source slicer. Start these
  files from the slicer or Fluidd, not from the screen's file list, until that is tested.
- Wipe tower, ramming and Orca's own flush are off. Flush volume is whatever the box decides.
- By-object (sequential) printing with more than one colour: not tested. The tool change lifts above
  the tallest finished object first, but the box's moves to the chute are its own.
- Power-loss resume reads the last `Tn` in the file; untested with these files.
- Cura and PrusaSlicer don't write `flush_volumes_matrix`; Cura doesn't write `MINX`/`MAXX`, and
  which metadata parser the firmware uses for Cura files is not known.
- `M106 P2`/`P3` (aux and exhaust fans) are emitted the same way the stock Orca K2 profile does.
  Whether this Klipper's `M106` honours `P` has not been checked.

## Needs a real print before trusting it

1. Single colour, Orca, Moonraker upload and start: `START_PRINT` runs, `T0` loads T1A, purge
   line, print, `END_PRINT` parks and shuts down. Check the thumbnail in Fluidd.
2. Two colours: one load at the start (no second `T0` reload), each change flushes once, Z height
   correct on the layer after a change, no blob or scrape where the nozzle comes back.
3. Same with a slot remap (`BOX_MODIFY_TN`) to confirm `map` applies to Moonraker jobs and see when
   it resets (Q20).
4. With `MATERIAL_CHECK CANCEL=1` and a deliberate material mismatch: it cancels.
5. Which source the box uses for flush length when the file has `flush_volumes_matrix` (Q23); log
   the `flush_len` lines.
6. Upload with Octo/Klipper vs Moonraker (Klipper) host type.
7. One PrusaSlicer and one Cura job (Cura: watch for a duplicate first `T`, and whether the
   firmware reads `filament_type` from a Cura file).
8. Run `check_gcode.py` on every file from those tests.
