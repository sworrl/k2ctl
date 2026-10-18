// Package prep builds and runs the print start sequence. The sequence follows the stock flow
// observed in core-ui.md section 9 and klipper-extras.md section 17. It only uses commands and
// endpoints those specs document as existing in the stock Klipper config, plus upstream
// Klipper's TURN_OFF_HEATERS for the error path.
package prep

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/materials"
)

// Step names, in run order. API.md lists them with their commands.
const (
	StepValidate       = "validate"
	StepMaterialCheck  = "material_check"
	StepPowerLossClear = "power_loss_clear"
	StepCFSEnable      = "cfs_enable"
	StepCFSMap         = "cfs_map"
	StepLoadSlot       = "load_slot"
	StepConflictCheck  = "conflict_check"
	StepLight          = "light"
	StepReset          = "reset"
	StepHomeXY         = "home_xy"
	StepZReference     = "z_reference" // kept so old skip lists stay valid; never built
	StepPlatformCheck  = "platform_check"
	StepHeat           = "heat"
	StepHomeZ          = "home_z"
	StepNozzleClean    = "nozzle_clean"
	StepWaitTemp       = "wait_temp"
	StepHomeZAccurate  = "home_z_accurate"
	StepBedMesh        = "bed_mesh"
	StepPressureAdv    = "pressure_advance"
	StepPrepared       = "prepared"
	StepStart          = "start"
)

// AllSteps is every step name, for config validation.
var AllSteps = []string{StepValidate, StepMaterialCheck, StepPowerLossClear, StepCFSEnable, StepCFSMap,
	StepLoadSlot, StepConflictCheck, StepLight, StepReset, StepHomeXY, StepZReference, StepPlatformCheck, StepHeat,
	StepHomeZ, StepNozzleClean, StepWaitTemp, StepHomeZAccurate, StepBedMesh, StepPressureAdv,
	StepPrepared, StepStart}

// HeatersOff is sent on any failure or abort. Upstream Klipper command (heaters.py).
const HeatersOff = "TURN_OFF_HEATERS"

// Problem is one check result.
type Problem struct {
	Step     string `json:"step"`
	Severity string `json:"severity"` // "error" blocks the start, "warning" does not
	Message  string `json:"message"`
}

// Cmd is one Klipper call: gcode or an API endpoint.
type Cmd struct {
	Gcode    string         `json:"gcode,omitempty"`
	Endpoint string         `json:"endpoint,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
	// Check inspects an endpoint result. An error stops the prep.
	Check func(map[string]any) error `json:"-"`
	// WarnOnly makes an endpoint error a warning (logged) instead of a stop.
	WarnOnly bool `json:"warn_only,omitempty"`
	// Op is a k2core operation that decides at run time what to send (OpExec): OpLoadSlot
	// with Args {"slot": "T1D"}.
	Op   string         `json:"op,omitempty"`
	Args map[string]any `json:"args,omitempty"`
}

// OpLoadSlot makes sure the toolhead holds Args["slot"] (see Service.loadSlotOp).
const OpLoadSlot = "load_slot"

type Step struct {
	Name  string `json:"name"`
	Cmds  []Cmd  `json:"cmds"`
	Moves bool   `json:"moves"` // moves a motor or heats something
}

type Plan struct {
	Filename string    `json:"filename"`
	Mode     string    `json:"mode"`
	UseCFS   bool      `json:"use_cfs"`
	Steps    []Step    `json:"steps"`
	Problems []Problem `json:"problems"`
	// LoadSlot is the physical slot the first extrusion uses (CFS jobs), "" otherwise.
	LoadSlot string `json:"load_slot,omitempty"`
	// Notes says why steps were left out or what a step will do, for the log and the caller.
	Notes []string `json:"notes"`
}

// Blocked reports an error-severity problem.
func (p *Plan) Blocked() bool {
	for _, pr := range p.Problems {
		if pr.Severity == "error" {
			return true
		}
	}
	return false
}

// StepNames lists the steps that will run.
func (p *Plan) StepNames() []string {
	out := make([]string, 0, len(p.Steps))
	for _, s := range p.Steps {
		out = append(out, s.Name)
	}
	return out
}

// Input is what the plan is built from.
type Input struct {
	Filename string
	File     *gcodefile.Info
	CFS      cfs.View
	// SlotMap is logical to physical, already normalized. Tools not in it map to themselves.
	SlotMap map[string]string
	Cfg     config.PrintConfig
	Skip    []string
	// StartCmd is SDCARD_PRINT_FILE, or the renamed command when the hook is installed.
	StartCmd string
	// Observe builds checks only (job already started by another client).
	Observe bool
	// PowerLoss is print_stats.power_loss; PowerLossKnown is false when Klipper doesn't
	// report it. 0 means nothing pending: power_loss_clear is then left out.
	PowerLoss      float64
	PowerLossKnown bool
}

func (in *Input) skipped(step string) bool {
	return slices.Contains(in.Cfg.Skip, step) || slices.Contains(in.Skip, step)
}

// Build checks the job and builds the step list. It never talks to Klipper.
func Build(in Input) (*Plan, error) {
	if !in.Observe && strings.ContainsAny(in.Filename, "'\"\n\r") {
		return nil, fmt.Errorf("file name %q has quotes or line breaks, rename it", in.Filename)
	}
	if in.File == nil {
		return nil, errors.New("no file info")
	}
	p := &Plan{Filename: in.Filename, Mode: in.Cfg.Mode, Problems: []Problem{}, Notes: []string{}}
	note := func(format string, a ...any) { p.Notes = append(p.Notes, fmt.Sprintf(format, a...)) }
	add := func(step, sev, format string, a ...any) {
		if in.skipped(step) {
			return
		}
		p.Problems = append(p.Problems, Problem{Step: step, Severity: sev, Message: fmt.Sprintf(format, a...)})
	}
	validate(in, add)
	p.UseCFS = useCFS(in, add)
	mapping, mapNotes := materialCheck(in, p.UseCFS, add)
	p.Notes = append(p.Notes, mapNotes...)
	cfsContents(in, add)
	if p.UseCFS {
		p.LoadSlot = firstSlot(in)
	}

	if in.Observe {
		return p, nil
	}
	f := in.File
	stock := in.Cfg.Mode == "stock"
	var steps []Step
	switch {
	case in.PowerLossKnown && in.PowerLoss == 0:
		// Nothing pending. The endpoint was seen not to answer at all (QUESTIONS.md), so
		// don't call it when there is nothing to clear.
		note("%s left out: print_stats.power_loss is 0, nothing to clear", StepPowerLossClear)
	case in.PowerLossKnown:
		steps = append(steps, Step{Name: StepPowerLossClear, Cmds: []Cmd{{Endpoint: "pause_resume/cancel_continue_print"}}})
	default:
		// Unknown state: try, but a failure or timeout doesn't stop the start.
		steps = append(steps, Step{Name: StepPowerLossClear, Cmds: []Cmd{{Endpoint: "pause_resume/cancel_continue_print", WarnOnly: true}}})
	}
	if p.UseCFS {
		steps = append(steps, Step{Name: StepCFSEnable, Cmds: []Cmd{{Gcode: "BOX_ENABLE_CFS_PRINT ENABLE=1"}}})
		var mapCmds []Cmd
		for _, pair := range mapping {
			mapCmds = append(mapCmds, Cmd{Gcode: fmt.Sprintf("BOX_MODIFY_TN %s=%s", pair[0], pair[1])})
		}
		if len(mapCmds) > 0 {
			steps = append(steps, Step{Name: StepCFSMap, Cmds: mapCmds})
		} else {
			note("%s left out: every tool the job uses already maps where it should in the box map (or no slot map was given)", StepCFSMap)
		}
		// load_slot: the file may never select a tool (no T<n>, blank tool-change G-code), so
		// nothing else loads the CFS slot; make sure the toolhead holds the slot the first
		// extrusion uses. It decides at run time (toolhead sensor, the slot k2core loaded).
		loading := p.LoadSlot != "" && !in.skipped(StepLoadSlot)
		if p.LoadSlot != "" {
			steps = append(steps, Step{Name: StepLoadSlot, Moves: true, Cmds: []Cmd{{Op: OpLoadSlot, Args: map[string]any{"slot": p.LoadSlot}}}})
			note("%s: the first extrusion uses %s (%s); it is loaded unless the toolhead already holds it", StepLoadSlot, p.LoadSlot, firstToolText(in.File))
		}
		if loading {
			// With filament in the toolhead filament_conflict_check reports "filament conflict
			// (extruder, five_way)" every time [O 2026-10-18], and after load_slot it always is.
			note("%s left out: load_slot leaves filament in the toolhead, and filament_conflict_check always reports a conflict then", StepConflictCheck)
		} else {
			steps = append(steps, Step{Name: StepConflictCheck, Cmds: []Cmd{{
				Endpoint: "filament_conflict_check",
				Params:   map[string]any{"printing_method": "cfs"},
				Check:    conflictCheck,
			}}})
		}
	} else if in.CFS.Present {
		steps = append(steps, Step{Name: StepCFSEnable, Cmds: []Cmd{{Gcode: "BOX_ENABLE_CFS_PRINT ENABLE=0"}}})
		note("CFS steps left out: this job prints from the external spool holder")
	}
	steps = append(steps,
		Step{Name: StepLight, Cmds: []Cmd{{Gcode: "SET_PIN PIN=LED VALUE=1"}}},
		Step{Name: StepReset, Cmds: []Cmd{{Gcode: "WAIT_TEMP_END"}, {Gcode: "M220 S100 SAVE1"}, {Gcode: "M221 S100 SAVE1"}, {Gcode: "M106 S0"}}},
	)
	if stock {
		et, bt := f.ExtruderTemp, f.BedTemp
		temps := fmt.Sprintf("EXTRUDER_TEMP=%s BED_TEMP=%s", num(et), num(bt))
		steps = append(steps,
			Step{Name: StepHomeXY, Moves: true, Cmds: []Cmd{{Gcode: "G28 X Y"}}},
			// No z_reference step: master-server's logged ZDOWN / SET_POSITION Z=270 /
			// SAFE_MOVE_Z sequence can't be replayed, because ZDOWN is not a Klipper command
			// on this printer (QUESTIONS.md answer D5) and SET_POSITION without it would lie
			// about Z. The Z reference comes from G28 Z in home_z and home_z_accurate, which
			// go through Creality's homing_override like the stock START_PRINT.
			Step{Name: StepPlatformCheck, Cmds: []Cmd{{Endpoint: "platform_board_state_get", WarnOnly: true, Check: platformCheck}}},
			Step{Name: StepHeat, Moves: true, Cmds: []Cmd{
				{Gcode: "SET_CHAMBER_FAN"},
				{Gcode: "M104 S140"},
				{Gcode: "M140 S" + num(bt)},
				{Gcode: "PRINT_TEMP_SET " + temps},
			}},
			Step{Name: StepHomeZ, Moves: true, Cmds: []Cmd{{Gcode: "G28 Z"}}},
			Step{Name: StepNozzleClean, Moves: true, Cmds: []Cmd{{Gcode: "NOZZLE_CLEAR"}}},
			Step{Name: StepWaitTemp, Moves: true, Cmds: []Cmd{{Gcode: "PRINT_TEMP_SET " + temps + " WAIT_TEMP=1"}}},
			Step{Name: StepHomeZAccurate, Moves: true, Cmds: []Cmd{{Gcode: "NEXT_HOMEZ_NACCU"}, {Gcode: "G28 Z"}}},
		)
		if in.Cfg.BedMesh {
			// The mesh is used for this job only. master-server also sent CXSAVE_CONFIG, which
			// k2core never sends (QUESTIONS.md answer C4: may restart Klipper).
			steps = append(steps, Step{Name: StepBedMesh, Moves: true, Cmds: []Cmd{
				{Gcode: fmt.Sprintf("BED_MESH_CALIBRATE GCODE_FILE='%s'", in.Filename)},
			}})
		}
		if pa, ok := paFor(in); ok {
			steps = append(steps, Step{Name: StepPressureAdv, Cmds: []Cmd{
				{Gcode: "M221 S100"},
				{Gcode: "SET_PRESSURE_ADVANCE ADVANCE=" + num3(pa.Advance)},
				{Gcode: "SET_PRESSURE_ADVANCE SMOOTH_TIME=" + num3(pa.SmoothTime)},
			}})
		}
		steps = append(steps, Step{Name: StepPrepared, Cmds: []Cmd{{Gcode: "PRINT_PREPARED"}}})
	}
	startCmd := in.StartCmd
	if startCmd == "" {
		startCmd = "SDCARD_PRINT_FILE"
	}
	steps = append(steps, Step{Name: StepStart, Moves: true, Cmds: []Cmd{{Gcode: fmt.Sprintf("%s FILENAME='%s'", startCmd, in.Filename)}}})

	for _, s := range steps {
		if s.Name != StepStart && in.skipped(s.Name) {
			note("%s left out: in the skip list", s.Name)
			continue
		}
		p.Steps = append(p.Steps, s)
	}
	return p, nil
}

func validate(in Input, add func(step, sev, format string, a ...any)) {
	f, c := in.File, in.Cfg
	const st = StepValidate
	if len(c.ModelMatch) > 0 {
		if f.PrinterModel == "" {
			add(st, "warning", "The file does not say which printer it was sliced for.")
		} else if !containsAny(f.PrinterModel, c.ModelMatch) {
			add(st, "error", "The file was sliced for %q, not this printer.", f.PrinterModel)
		}
	}
	if c.NozzleDiameter > 0 && f.NozzleDiameter > 0 && math.Abs(c.NozzleDiameter-f.NozzleDiameter) > 0.01 {
		add(st, "error", "The file is for a %.2f mm nozzle, the printer has %.2f mm.", f.NozzleDiameter, c.NozzleDiameter)
	}
	if c.MaxHeightMM > 0 && f.MaxZ > c.MaxHeightMM {
		add(st, "error", "File max Z %.1f mm is above the %.1f mm limit.", f.MaxZ, c.MaxHeightMM)
	}
	if c.MaxExtruderC > 0 && f.MaxExtruderSeen > c.MaxExtruderC {
		add(st, "error", "The file sets the nozzle to %.0f C, above the %.0f C limit.", f.MaxExtruderSeen, c.MaxExtruderC)
	}
	if c.MaxBedC > 0 && f.MaxBedSeen > c.MaxBedC {
		add(st, "error", "The file sets the bed to %.0f C, above the %.0f C limit.", f.MaxBedSeen, c.MaxBedC)
	}
	if c.MaxChamberC > 0 && f.MaxChamberSeen > c.MaxChamberC {
		add(st, "error", "The file sets the chamber to %.0f C, above the %.0f C limit.", f.MaxChamberSeen, c.MaxChamberC)
	}
	if f.HasStartPrint && !f.StartPrintTemps {
		add(st, "error", "START_PRINT in the file has no EXTRUDER_TEMP and BED_TEMP. The stock macro fails without them.")
	}
	if !f.HomeBeforeMove {
		sev := "error"
		if c.Mode == "stock" || !c.RequireStartPrint {
			sev = "warning"
		}
		add(st, sev, "The file moves before any START_PRINT or G28, so homing and the Z reference are not guaranteed.")
	}
	if len(f.ToolsUsed) == 0 && len(f.FilamentTypes) > 1 {
		add(st, "warning", "The file lists several filaments but has no tool changes.")
	}
	// the usual temperature range of each filament family (materials.go)
	for _, t := range toolsOrFirst(f) {
		if t < len(f.FilamentTypes) {
			if note := materials.TempNote(f.FilamentTypes[t], f.ExtruderTemp); note != "" {
				add(st, "warning", "T%d: %s.", t, note)
			}
		}
	}
}

// toolsOrFirst is the tools the file uses, or T0 for a file with no tool lines.
func toolsOrFirst(f *gcodefile.Info) []int {
	if len(f.ToolsUsed) > 0 {
		return f.ToolsUsed
	}
	if len(f.FilamentTypes) > 0 {
		return []int{0}
	}
	return nil
}

// flexibleTools lists the tools whose filament the CFS cannot feed (TPU and friends).
func flexibleTools(f *gcodefile.Info) []int {
	var out []int
	for _, t := range toolsOrFirst(f) {
		if t < len(f.FilamentTypes) && materials.Flexible(f.FilamentTypes[t]) {
			out = append(out, t)
		}
	}
	return out
}

// useCFS decides between the CFS and the external rack. Flexible filament never goes
// through the CFS (materials.go): such a job prints from the external spool holder and the
// CFS is switched off for it (BOX_ENABLE_CFS_PRINT ENABLE=0 in the cfs_enable step).
func useCFS(in Input, add func(step, sev, format string, a ...any)) bool {
	multi := len(in.File.ToolsUsed) > 1
	flex := flexibleTools(in.File)
	flexName := ""
	if len(flex) > 0 {
		flexName = in.File.FilamentTypes[flex[0]]
	}
	switch in.Cfg.CFS {
	case "off":
		if multi {
			add(StepMaterialCheck, "error", "The file uses %d tools but the CFS is turned off in core.json.", len(in.File.ToolsUsed))
		}
		if len(in.File.ToolsUsed) > 0 && !multi {
			add(StepMaterialCheck, "warning", "Rack job with a tool command: the tool line may still go to the CFS.")
		}
		return false
	case "on":
		if !in.CFS.Present {
			add(StepCFSEnable, "error", "The CFS is required by core.json but is not connected.")
		}
		if len(flex) > 0 {
			add(StepMaterialCheck, "error", "T%d is %s: the K2 CFS cannot feed flexible filament, and core.json forces the CFS (print.cfs \"on\"). Set it to auto or off and print from the external spool holder.", flex[0], flexName)
		}
		return true
	}
	if len(flex) > 0 {
		if multi {
			add(StepMaterialCheck, "error", "The file uses %d tools and T%d is %s: the K2 CFS cannot feed flexible filament, and a job from the external spool holder has one spool.", len(in.File.ToolsUsed), flex[0], flexName)
			return false
		}
		if in.CFS.Present {
			add(StepMaterialCheck, "warning", "T%d is %s: flexible filament is not supported by the K2 CFS, so this job prints from the external spool holder and the CFS is switched off for it. Make sure the %s spool is on the holder and fed to the extruder.", flex[0], flexName, flexName)
		} else {
			add(StepMaterialCheck, "warning", "T%d is %s: make sure the %s spool is on the external spool holder and fed to the extruder; the printer cannot check it.", flex[0], flexName, flexName)
		}
		return false
	}
	if in.CFS.Present {
		return true
	}
	if multi {
		add(StepMaterialCheck, "error", "The file uses %d tools but no CFS is connected.", len(in.File.ToolsUsed))
	}
	return false
}

// cfsContents warns about what is sitting in the CFS whatever the file wants: flexible
// filament in a bay (it binds in the hub the first time it is fed), and a damp unit holding
// filament that absorbs water. Both are warnings; the standing fault 9009 covers the first
// between jobs.
func cfsContents(in Input, add func(step, sev, format string, a ...any)) {
	if !in.CFS.Present {
		return
	}
	for _, u := range in.CFS.Units {
		if !u.Connected {
			continue
		}
		for _, sl := range u.Slots {
			if !sl.Loaded {
				continue
			}
			if materials.Flexible(sl.MaterialType) {
				add(StepMaterialCheck, "warning", "CFS bay %s holds %s: flexible filament is not supported by the K2 CFS and will bind in the hub if it is fed. Move it to the external spool holder.", sl.Name, sl.MaterialType)
			}
		}
	}
}

// cfsTools is the tools a CFS job feeds: the T<n> the file uses, or T0 for a file with no
// tool lines (Creality Print files from our presets have none: the first extrusion then
// uses T0 through the box map). Before 2026-10-18 such a file got no cfs_map step at all.
func cfsTools(f *gcodefile.Info) []int {
	if len(f.ToolsUsed) > 0 {
		return f.ToolsUsed
	}
	return []int{0}
}

// firstTool is the tool the first extrusion uses: the file's first T<n>, T0 without one.
func firstTool(f *gcodefile.Info) int {
	if len(f.ToolsUsed) == 0 {
		return 0
	}
	if slices.Contains(f.ToolsUsed, f.FirstTool) {
		return f.FirstTool
	}
	return f.ToolsUsed[0]
}

func firstToolText(f *gcodefile.Info) string {
	if len(f.ToolsUsed) == 0 {
		return "the file has no T<n>, so T0"
	}
	return fmt.Sprintf("the file's first tool T%d", firstTool(f))
}

// firstSlot maps the first tool through the slot map, then the box map: the physical slot.
func firstSlot(in Input) string {
	logical, err := cfs.ToolSlot(firstTool(in.File))
	if err != nil {
		return ""
	}
	if p, ok := in.SlotMap[logical]; ok {
		return p
	}
	return in.CFS.Mapped(logical)
}

// materialCheck checks every used tool's slot and returns the BOX_MODIFY_TN pairs to send,
// and notes on pairs left out.
func materialCheck(in Input, useCFS bool, add func(step, sev, format string, a ...any)) ([][2]string, []string) {
	if !useCFS {
		return nil, nil
	}
	var notes []string
	sev := "error"
	if in.Cfg.AllowMaterialMismatch {
		sev = "warning"
	}
	var pairs [][2]string
	seenPhys := map[string]string{}
	for _, t := range cfsTools(in.File) {
		logical, err := cfs.ToolSlot(t)
		if err != nil {
			add(StepMaterialCheck, "error", "%v.", err)
			continue
		}
		phys := logical
		if p, ok := in.SlotMap[logical]; ok {
			phys = p
		}
		if other, dup := seenPhys[phys]; dup {
			add(StepCFSMap, "warning", "T%d and %s both use slot %s.", t, other, phys)
		}
		seenPhys[phys] = fmt.Sprintf("T%d", t)
		if in.CFS.Mapped(logical) != phys {
			pairs = append(pairs, [2]string{logical, phys})
		} else if _, given := in.SlotMap[logical]; given {
			notes = append(notes, fmt.Sprintf("cfs_map: T%d (%s) already maps to %s in the box map, no BOX_MODIFY_TN needed", t, logical, phys))
		}
		unit, slot, ok := in.CFS.Slot(phys)
		switch {
		case !ok || !unit.Connected:
			add(StepMaterialCheck, "error", "T%d is mapped to %s, but that CFS unit is not connected.", t, phys)
			continue
		case !slot.Loaded:
			add(StepMaterialCheck, "error", "T%d is mapped to %s, which has no filament.", t, phys)
			continue
		}
		want := ""
		if t < len(in.File.FilamentTypes) {
			want = in.File.FilamentTypes[t]
		}
		have := slot.MaterialType
		switch {
		case materials.Flexible(have):
			// never fed through the CFS, whatever the file says (materials.go)
			add(StepMaterialCheck, "error", "T%d is mapped to %s, which holds %s: the K2 CFS cannot feed flexible filament. Move that spool to the external spool holder.", t, phys, have)
		case want == "":
			add(StepMaterialCheck, "warning", "The file has no filament type for T%d.", t)
		case have == "":
			add(StepMaterialCheck, "warning", "Slot %s material type is unknown (code %s), file wants %s.", phys, slot.MaterialCode, want)
		case !sameMaterial(want, have):
			add(StepMaterialCheck, sev, "T%d wants %s but slot %s holds %s.", t, want, phys, have)
		}
		if fam, ok := materials.Classify(want); ok && fam.Hygroscopic && unit.Humidity > materials.CFSHumidityWarn {
			add(StepMaterialCheck, "warning", "T%d wants %s, which absorbs water, and CFS %d reads %.0f %% humidity. Dry the spool first or expect stringing and weak layers.", t, want, unit.ID, unit.Humidity)
		}
	}
	return pairs, notes
}

// sameMaterial compares type names loosely: "PLA" matches "Hyper PLA" and "PLA-CF" does not
// match "PLA".
func sameMaterial(want, have string) bool {
	w := strings.ToUpper(strings.TrimSpace(want))
	h := strings.ToUpper(strings.TrimSpace(have))
	if w == h {
		return true
	}
	for _, tok := range strings.FieldsFunc(h, func(r rune) bool { return r == ' ' || r == '_' }) {
		if tok == w {
			return true
		}
	}
	for _, tok := range strings.FieldsFunc(w, func(r rune) bool { return r == ' ' || r == '_' }) {
		if tok == h {
			return true
		}
	}
	return false
}

func conflictCheck(res map[string]any) error {
	var bad []string
	for _, k := range []string{"conflict", "extruder", "five_way"} {
		if b, ok := res[k].(bool); ok && b {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("Klipper reports a filament conflict (%s). Check the CFS and the toolhead filament", strings.Join(bad, ", "))
	}
	return nil
}

func platformCheck(res map[string]any) error {
	for _, k := range []string{"platform_det_status", "platform_board_status"} {
		if _, ok := res[k]; !ok {
			return fmt.Errorf("platform_board_state_get has no %s", k)
		}
	}
	return nil
}

func paFor(in Input) (config.PA, bool) {
	if len(in.Cfg.PressureAdvance) == 0 {
		return config.PA{}, false
	}
	t := 0
	if len(in.File.ToolsUsed) > 0 {
		t = in.File.ToolsUsed[0]
	}
	if t < len(in.File.FilamentTypes) {
		pa, ok := in.Cfg.PressureAdvance[strings.ToUpper(in.File.FilamentTypes[t])]
		return pa, ok
	}
	return config.PA{}, false
}

func containsAny(s string, subs []string) bool {
	s = strings.ToUpper(s)
	for _, x := range subs {
		if x != "" && strings.Contains(s, strings.ToUpper(x)) {
			return true
		}
	}
	return false
}

func num(f float64) string  { return fmt.Sprintf("%.0f", f) }
func num3(f float64) string { return fmt.Sprintf("%.3f", f) }

// Exec is how the runner talks to Klipper.
type Exec interface {
	Script(ctx context.Context, gcode string) error
	Endpoint(ctx context.Context, method string, params map[string]any) (map[string]any, error)
}

// OpExec runs k2core operations (Cmd.Op). The service's executor implements it.
type OpExec interface {
	Op(ctx context.Context, op string, args map[string]any) error
}

// StepError says which step and command failed.
type StepError struct {
	Step string
	Cmd  string
	Err  error
}

func (e *StepError) Error() string { return fmt.Sprintf("step %s (%s): %v", e.Step, e.Cmd, e.Err) }
func (e *StepError) Unwrap() error { return e.Err }

// Runner runs a plan step by step. OnStep gets (step, state) with state running, done,
// failed or aborted. OnWarn gets non-fatal messages.
type Runner struct {
	Exec        Exec
	StepTimeout time.Duration
	OnStep      func(step, state string)
	OnWarn      func(msg string)
}

// Run executes the steps. It stops at the first error or when ctx is cancelled, and returns
// the error. It does not turn the heaters off; the caller does.
func (r *Runner) Run(ctx context.Context, p *Plan) error {
	for _, s := range p.Steps {
		if err := ctx.Err(); err != nil {
			r.step(s.Name, "aborted")
			return err
		}
		r.step(s.Name, "running")
		if err := r.runStep(ctx, s); err != nil {
			if ctx.Err() != nil {
				r.step(s.Name, "aborted")
				return ctx.Err()
			}
			r.step(s.Name, "failed")
			return err
		}
		r.step(s.Name, "done")
	}
	return nil
}

func (r *Runner) runStep(ctx context.Context, s Step) error {
	timeout := r.StepTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, c := range s.Cmds {
		if err := sctx.Err(); err != nil {
			return &StepError{Step: s.Name, Cmd: c.label(), Err: err}
		}
		if c.Gcode != "" {
			if err := r.Exec.Script(sctx, c.Gcode); err != nil {
				return &StepError{Step: s.Name, Cmd: c.Gcode, Err: err}
			}
			continue
		}
		if c.Op != "" {
			ox, ok := r.Exec.(OpExec)
			if !ok {
				return &StepError{Step: s.Name, Cmd: c.Op, Err: errors.New("this executor cannot run k2core operations")}
			}
			if err := ox.Op(sctx, c.Op, c.Args); err != nil {
				return &StepError{Step: s.Name, Cmd: c.Op, Err: err}
			}
			continue
		}
		res, err := r.Exec.Endpoint(sctx, c.Endpoint, c.Params)
		if err == nil && c.Check != nil {
			err = c.Check(res)
		}
		if err != nil {
			if c.WarnOnly && sctx.Err() == nil {
				r.warn(fmt.Sprintf("%s: %v", c.Endpoint, err))
				continue
			}
			return &StepError{Step: s.Name, Cmd: c.Endpoint, Err: err}
		}
	}
	return nil
}

func (c Cmd) label() string {
	if c.Gcode != "" {
		return c.Gcode
	}
	if c.Op != "" {
		return c.Op
	}
	return c.Endpoint
}

func (r *Runner) step(name, state string) {
	if r.OnStep != nil {
		r.OnStep(name, state)
	}
}

func (r *Runner) warn(msg string) {
	if r.OnWarn != nil {
		r.OnWarn(msg)
	}
}
