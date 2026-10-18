package core

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/materials"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
)

// A material type name, used as BOX_MODIFY_TN_DATA data when there is no 6-digit code.
var reTypeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_-]{0,15}$`)

// materialTypeName is the type name behind what a client sent: the name itself, or for a
// 6-digit box code the type the CFS reports for a bay holding that code (""
// when no bay does, so an unknown code is never refused).
func (s *Service) materialTypeName(data string) string {
	if _, isCode := cfs.MaterialCode(data); !isCode {
		return data
	}
	view := cfs.FromSnapshot(s.st.Snapshot())
	for _, u := range view.Units {
		for _, sl := range u.Slots {
			if sl.MaterialCode == data && sl.MaterialType != "" {
				return sl.MaterialType
			}
		}
	}
	return ""
}

// CFSOp is the load/unload state shown in k2core_status.
type CFSOp struct {
	Running bool       `json:"running"`
	Action  string     `json:"action"`
	Slot    string     `json:"slot"`
	Step    string     `json:"step"`
	Stage   string     `json:"stage"` // running, done, failed, aborted
	Error   string     `json:"error"`
	Steps   []string   `json:"steps"`
	Started *time.Time `json:"started,omitempty"`
	// Verified: the toolhead sensor confirmed the result and Klipper reported no error.
	Verified bool `json:"verified"`
	// Purpose: "" (k2core_cfs_action), "prep" (the load_slot step), "resume"
	// (k2core_print_load_resume).
	Purpose string `json:"purpose"`
	// Lines are the Klipper error lines ("!! ...", "skip ... due to error") caught during it.
	Lines []string `json:"klipper_lines"`
	// Offer after a failure: "clear_error" (k2core_cfs_action clear_error) and "retry"
	// (Retry: {"method", "arguments"}, with clear_error true).
	Offer []string       `json:"offer"`
	Retry map[string]any `json:"retry,omitempty"`
}

// busy is true while k2core itself runs something that heats or moves (prep, load, unload).
func (s *Service) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepSt.Running || s.cfsOp.Running
}

// cfsUnitConnected reports whether CFS unit box (1..4) is connected. Sending BOX_INFO_REFRESH
// or BOX_MODIFY_TN_DATA to an unconnected RS-485 address blocks Klipper's gcode reactor for
// five 20-minute timeouts.
func cfsUnitConnected(sn cfs.View, box int) bool {
	for _, u := range sn.Units {
		if u.ID == box && u.Connected {
			return true
		}
	}
	return false
}

// CFSSet writes a slot's material and colour: box 1..4 with slot letter A..D, or box 0 for the
// external rack. material is a 6-digit box code (006001) or, for spools without one, a type
// name (PLA). color is any form BoxColor or the device socket's "#0RRGGBB" takes. With refresh
// it then runs BOX_INFO_REFRESH for that slot. Refused while printing, paused or busy.
func (s *Service) CFSSet(ctx context.Context, box int, letter byte, material, color string, refresh bool) ([]string, error) {
	if box < 0 || box > 4 {
		return nil, moon.Errf(400, "box must be 0 (rack) or 1..4")
	}
	if material == "" && color == "" {
		return nil, moon.Errf(400, "material or color is required")
	}
	data := ""
	if material != "" {
		if code, ok := cfs.MaterialCode(material); ok {
			data = code
		} else if box > 0 && reTypeName.MatchString(material) {
			data = material
		} else if box == 0 && cfs.GenericCode(material) != "" {
			// the rack takes codes only: a spool without a Creality id becomes the generic
			// entry of its type (TPU -> Generic TPU), which sets the loading temperature
			data = cfs.GenericCode(material)
		} else {
			return nil, moon.Errf(400, "material must be a 6-digit code like 006001 or a type name like PLA")
		}
		// A CFS bay never takes flexible filament (materials.go): it binds in the hub the
		// first time it is fed. Not forceable. The rack (box 0) takes anything.
		if box > 0 {
			if t := s.materialTypeName(data); materials.Flexible(t) {
				return nil, moon.Errf(409, "%s is flexible filament: the K2 CFS cannot feed it (it bends and binds in the tubes and hub). Load it on the external spool holder (box 0) instead.", t)
			}
		}
	}
	bc := ""
	if color != "" {
		c := strings.TrimSpace(color)
		// Device socket form "#0RRGGBB".
		if len(c) == 8 && c[0] == '#' && c[1] == '0' {
			c = "#" + c[2:]
		}
		var ok bool
		if bc, ok = cfs.BoxColor(c); !ok {
			return nil, moon.Errf(400, "color must be #rrggbb")
		}
	}
	sn := s.st.Snapshot()
	if sn.Active() || s.busy() {
		return nil, moon.Errf(403, "not while printing, paused or loading")
	}
	var cmds []string
	if box == 0 {
		cmd := "FILAMENT_RACK_MODIFY"
		if bc != "" {
			cmd += " COLOR_VALUE=" + bc
		}
		if data != "" {
			cmd += " MATERIAL_TYPE=" + data
		}
		cmds = append(cmds, cmd)
	} else {
		if !strings.ContainsRune("ABCD", rune(letter)) {
			return nil, moon.Errf(400, "slot must be A, B, C or D")
		}
		if !cfsUnitConnected(cfs.FromSnapshot(sn), box) {
			return nil, moon.Errf(409, "CFS unit %d is not connected", box)
		}
		if data != "" {
			cmds = append(cmds, fmt.Sprintf("BOX_MODIFY_TN_DATA ADDR=%d NUM=%c PART=material_type DATA=%s", box, letter, data))
		}
		if bc != "" {
			cmds = append(cmds, fmt.Sprintf("BOX_MODIFY_TN_DATA ADDR=%d NUM=%c PART=color_value DATA=%s", box, letter, bc))
		}
		if refresh {
			cmds = append(cmds, fmt.Sprintf("BOX_INFO_REFRESH ADDR=%d NUM=%d", box, cfs.SlotMask(letter)))
		}
	}
	if err := s.script(ctx, cmds); err != nil {
		return cmds, err
	}
	return cmds, nil
}

// cfsLoadSteps is the stock CFS load for one slot (QUESTIONS.md C10): the slot goes as TNN on
// the extrude and flush steps only.
func cfsLoadSteps(slot string) []string {
	return []string{
		"BOX_LOAD_MATERIAL_HEATING",
		"BOX_LOAD_MATERIAL_CUT_MATERIAL",
		"BOX_LOAD_MATERIAL_RETRUDE_MATERIAL",
		"BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=" + slot,
		"BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=" + slot,
		"BOX_LOAD_MATERIAL_END",
	}
}

// boxErrorClear clears a box error left by an earlier failed operation. Without it Klipper
// skips every later load step ("skip BOX_SET_TEMP due to error: macro_retrude_err") [O].
const boxErrorClear = "BOX_ERROR_CLEAR"

// cfsOpts are the extras of one load or unload.
type cfsOpts struct {
	ClearError bool
	// Purpose "" (a cfs_action call), "prep" (load_slot) or "resume" (k2core_print_load_resume).
	Purpose string
	// Then runs after a verified operation (load-and-resume: reheat and RESUME).
	Then func(ctx context.Context) error
	// Retry is what the status offers to retry the operation with (method and arguments).
	Retry map[string]any
}

// startCFSOp runs a load or unload in the background. box 0 is the external rack.
func (s *Service) startCFSOp(action string, box int, letter byte, clearError bool) (map[string]any, error) {
	if !s.cfg.CFS.LoadUnloadEnabled {
		return nil, moon.Errf(403, "load and unload are off in core.json (cfs.load_unload_enabled)")
	}
	sn := s.st.Snapshot()
	if sn.KlippyState() != "ready" {
		return nil, moon.Errf(409, "Klipper is not ready")
	}
	if sn.Active() {
		return nil, moon.Errf(409, "not while printing or paused")
	}
	if s.unclog.Busy() {
		return nil, moon.Errf(409, "a heat-and-unclog operation is running: stop it first")
	}
	slot := ""
	var steps []string
	switch {
	case action == "unload" && box == 0:
		// the external holder: heat, cut at the toolhead, back the end out of the extruder;
		// the owner pulls the rest out of the tube by hand (gcode_macro.cfg QUIT_MATERIAL)
		steps = []string{"QUIT_MATERIAL"}
		slot = "rack"
	case action == "unload":
		steps = []string{"BOX_QUIT_MATERIAL"}
	case box == 0:
		// LOAD_MATERIAL only heats and purges when the toolhead's switch sees filament;
		// with the switch empty it returns in seconds having done nothing, which looks like
		// a finished load. Refuse that up front.
		if det, known := sn.FilamentDetected(); known && !det {
			return nil, moon.Errf(409, "the toolhead's filament switch reads empty: push the filament to the extruder (or feed it in with the extruder) first")
		}
		steps = []string{"LOAD_MATERIAL"}
		slot = "rack"
	default:
		if box < 1 || box > 4 || !strings.ContainsRune("ABCD", rune(letter)) {
			return nil, moon.Errf(400, "box must be 1..4 and slot A..D (box 0 for the rack)")
		}
		slot = fmt.Sprintf("T%d%c", box, letter)
		unit, sl, ok := cfs.FromSnapshot(sn).Slot(slot)
		if !ok || !unit.Connected {
			return nil, moon.Errf(409, "CFS unit %d is not connected", box)
		}
		if !sl.Loaded {
			return nil, moon.Errf(409, "slot %s has no filament", slot)
		}
		steps = cfsLoadSteps(slot)
	}
	retryArgs := map[string]any{"action": action, "box": box, "clear_error": true}
	if letter != 0 {
		retryArgs["slot"] = string(letter)
	}
	return s.launchCFSOp(action, slot, steps, cfsOpts{ClearError: clearError,
		Retry: map[string]any{"method": "k2core_cfs_action", "arguments": retryArgs}})
}

// launchCFSOp claims the CFS op slot and runs the steps in the background.
func (s *Service) launchCFSOp(action, slot string, steps []string, o cfsOpts) (map[string]any, error) {
	if o.ClearError {
		steps = append([]string{boxErrorClear}, steps...)
	}
	s.mu.Lock()
	if s.prepSt.Running || s.cfsOp.Running {
		s.mu.Unlock()
		return nil, moon.Errf(409, "busy: a print start, load or unload is running")
	}
	root := s.root
	if root == nil {
		root = context.Background()
	}
	ctx, cancel := context.WithCancel(root)
	now := s.now().UTC()
	s.cfsOp = CFSOp{Running: true, Action: action, Slot: slot, Stage: "running", Steps: steps, Started: &now,
		Purpose: o.Purpose, Offer: []string{}, Lines: []string{}}
	s.cfsCancel = cancel
	s.mu.Unlock()
	s.emit("cfs_op")
	s.log.Printf("cfs %s %s: %v", action, slot, steps)
	go s.runCFSOp(ctx, action, slot, steps, o)
	return map[string]any{"started": true, "action": action, "slot": slot, "steps": steps}, nil
}

func (s *Service) runCFSOp(ctx context.Context, action, slot string, steps []string, o cfsOpts) {
	err := s.runVerified(ctx, action, slot, steps)
	if err == nil && o.Then != nil {
		s.setOpStep("then")
		if terr := o.Then(ctx); terr != nil {
			err = &thenError{terr}
		}
	}
	s.mu.Lock()
	s.cfsOp.Running = false
	s.cfsCancel = nil
	switch {
	case err == nil:
		s.cfsOp.Stage, s.cfsOp.Step, s.cfsOp.Verified = "done", "", true
	case ctx.Err() != nil:
		s.cfsOp.Stage, s.cfsOp.Error = "aborted", "aborted"
	default:
		s.cfsOp.Stage, s.cfsOp.Error = "failed", err.Error()
		var te *thenError
		s.cfsOp.Verified = errors.As(err, &te)
		if !s.cfsOp.Verified {
			// a failed or skipped step usually leaves a box error behind: clear it, then retry
			s.cfsOp.Offer = []string{"clear_error", "retry"}
			s.cfsOp.Retry = o.Retry
		}
	}
	s.mu.Unlock()
	var te *thenError
	if err != nil && !errors.As(err, &te) {
		rec := faults.NewRecord(faults.CodeCFSOpFailed, s.now())
		rec.RawMsg = fmt.Sprintf("%s %s: %v", action, slot, err)
		rec.Values = []any{action, slot}
		hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if o.Purpose == "resume" {
			// a paused print: the bed keeps the part stuck, so only the nozzle goes cold
			rec.Action = "extruder_off"
			if herr := s.gcode(hctx, "M104 S0"); herr != nil {
				rec.RawMsg += " M104 S0 failed: " + herr.Error()
				rec.Action = "none"
			}
		} else {
			rec.Action = "heaters_off"
			if herr := s.gcode(hctx, prep.HeatersOff); herr != nil {
				rec.RawMsg += " TURN_OFF_HEATERS failed: " + herr.Error()
				rec.Action = "none"
			}
		}
		cancel()
		rec.RawMsg += " Clear the box error and retry (k2core_cfs_action clear_error, or retry with clear_error true)."
		s.addFault(rec)
		s.log.Printf("cfs %s %s stopped: %v", action, slot, err)
	} else if err != nil {
		s.log.Printf("cfs %s %s done, but what followed failed: %v", action, slot, err)
	} else {
		s.log.Printf("cfs %s %s done and verified", action, slot)
		if action == "load" && s.cfg.Sound.OnLoad {
			go s.playOrBeep(s.cfg.Sound.LoadTune, 0.2)
		}
	}
	s.emit("cfs_op")
}

// thenError is a failure after a verified load (the resume), not of the load itself.
type thenError struct{ err error }

func (e *thenError) Error() string { return "after the load: " + e.err.Error() }
func (e *thenError) Unwrap() error { return e.err }

func (s *Service) cancelCFSOp() error {
	s.mu.Lock()
	cancel := s.cfsCancel
	s.mu.Unlock()
	if cancel == nil {
		return moon.Errf(409, "no load or unload is running")
	}
	cancel()
	return nil
}
