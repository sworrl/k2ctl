# Build record: os/slicer

Date: 2026-10-16. Author: sworrl.

## Statement

Only these repo documents were read: `os/README.md`, `docs/cleanroom/klipper-extras.md` (sections 1,
6 and 17 to 19: legend, the box module's G-code and status, the third-party slicer contract, bugs,
test plan), `docs/cleanroom/core-ui.md` (the lines on gcode validation and thumbnails), and the
tails of `docs/cleanroom/LOG.md` and `QUESTIONS.md` to add this builder's row and questions.
Everything else came from public sources listed below. No Creality binary, disassembly, `re/`, the
session scratch material under `/private/tmp`, or the printer itself was read or contacted.

## Public sources

| Source | Version | Used for |
|---|---|---|
| OrcaSlicer, github.com/OrcaSlicer/OrcaSlicer (SoftFever/OrcaSlicer redirects there) | main at 109d09e, 2026-10-15; tag v2.4.2 | existing `resources/profiles/Creality*` K2 profiles (base for the new variants), `GCode.cpp` (start G-code, `set_extruder`, `custom_gcode_changes_tool`, placeholders), `GCodeWriter.cpp` (no `T` on temps for SEMM), `PrintConfig.cpp` (option names and host types), `Print.cpp` (prime tower validation), `Preset.cpp` and `PresetBundle.cpp` (user preset compatibility and JSON import), `src/slic3r/Utils/OctoPrint.cpp` and `Moonraker.cpp` (host APIs), `scripts/orca_profile_tool.py`, `.github/workflows/check_profiles.yml`, `.github/pull_request_template.md`, `.claude/skills/orca-profiles/` (profile conventions) |
| OrcaSlicer profile validator | nightly macOS build, 2026-10-16 | `validate_system` on the full tree, `validate_slice` for Creality with G-code output, loading the user presets |
| PrusaSlicer, github.com/prusa3d/PrusaSlicer | main at 30ef591, 2026-09-21 | option names (`Legacy/PrintConfig.cpp`), host types, `GCode.cpp` toolchange and `is_extruder_used`, `GCodeWriter.cpp` |
| Cura, github.com/Ultimaker/Cura | main at 5bea2f8, 2026-10-09 | `fdmprinter`/`fdmextruder` definitions, `creality_k1max` as a shape reference, `StartSliceJob.py` (start G-code tokens), `CreateThumbnail.py` |
| Moonraker, github.com/Arksine/moonraker | master | `docs/configuration.md` `[octoprint_compat]`, `file_manager/metadata.py` thumbnail formats |
| github.com/emtrax-ltd/Cura2MoonrakerPlugin, github.com/fieldOfView/Cura-OctoPrintPlugin | repo pages | existence and purpose only |

## How the Orca upstream tree was made

In a scratch checkout of OrcaSlicer at 109d09e: a generator script wrote the 4 machine and 21
process files and inserted the new variant names into the 50 K2 filament files, then
`orca_profile_tool.py normalize`, `update-index`, `generate-id` (all ids minted by the tool) and
`check` were run. `orca/upstream/` holds every changed or new file at its repo path and
`k2-moonraker.patch` (plain `git diff` against 109d09e, applies with `git apply`).

## Checks run

- `orca_profile_tool.py check` (full tree) and `check --strict --vendor Creality`: 0 errors, 0 warnings.
- `orca_profile_tool.py legacy-compat --check` against v2.4.2: up to date. Tool unit tests: 335 OK.
- Validator `-l 2` on the full tree: passes. `-v Creality -s -o`: 145 slices succeed.
- `check_gcode.py` on the validator's G-code for all four new variants: no errors; only warning is
  "no thumbnails" (the headless validator does not render them). On the stock K2 profile's output
  it reports the doubled first `T0`, `M73` and the Creality Print header claim.
- The Orca user presets were loaded by the validator from a `user/` folder: both load and resolve
  their parents.
- Every key in the PrusaSlicer bundle and the Cura definitions was checked against the option
  definitions of those sources.

## Not done

- No test print. No upload test against the printer. PrusaSlicer and Cura were not run, so their
  output is untested (see README, "Needs a real print").
- No pull request opened.
