package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
)

// A material type name, used as BOX_MODIFY_TN_DATA data when there is no 6-digit code.
var reTypeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_-]{0,15}$`)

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
}

// busy is true while k2core itself runs something that heats or moves (prep, load, unload).
func (s *Service) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepSt.Running || s.cfsOp.Running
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
		} else {
			return nil, moon.Errf(400, "material must be a 6-digit code like 006001 or a type name like PLA")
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
	if s.st.Snapshot().Active() || s.busy() {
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

// startCFSOp runs a load or unload in the background. box 0 is the external rack.
func (s *Service) startCFSOp(action string, box int, letter byte) (map[string]any, error) {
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
	slot := ""
	var steps []string
	switch {
	case action == "unload":
		steps = []string{"BOX_QUIT_MATERIAL"}
	case box == 0:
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
		steps = []string{
			"BOX_LOAD_MATERIAL_HEATING",
			"BOX_LOAD_MATERIAL_CUT_MATERIAL",
			"BOX_LOAD_MATERIAL_RETRUDE_MATERIAL",
			"BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=" + slot,
			"BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=" + slot,
			"BOX_LOAD_MATERIAL_END",
		}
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
	s.cfsOp = CFSOp{Running: true, Action: action, Slot: slot, Stage: "running", Steps: steps, Started: &now}
	s.cfsCancel = cancel
	s.mu.Unlock()
	s.emit("cfs_op")
	s.log.Printf("cfs %s %s: %v", action, slot, steps)
	go s.runCFSOp(ctx, action, slot, steps)
	return map[string]any{"started": true, "action": action, "slot": slot, "steps": steps}, nil
}

func (s *Service) runCFSOp(ctx context.Context, action, slot string, steps []string) {
	timeout := time.Duration(s.cfg.CFS.StepTimeoutS) * time.Second
	var err error
	for _, g := range steps {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		s.mu.Lock()
		s.cfsOp.Step = g
		s.mu.Unlock()
		s.emit("cfs_op")
		sctx, cancel := context.WithTimeout(ctx, timeout)
		err = s.mr.Script(sctx, g)
		cancel()
		if err != nil {
			err = fmt.Errorf("%s: %w", g, err)
			break
		}
	}
	s.mu.Lock()
	s.cfsOp.Running = false
	s.cfsCancel = nil
	switch {
	case err == nil:
		s.cfsOp.Stage, s.cfsOp.Step = "done", ""
	case ctx.Err() != nil:
		s.cfsOp.Stage, s.cfsOp.Error = "aborted", "aborted"
	default:
		s.cfsOp.Stage, s.cfsOp.Error = "failed", err.Error()
	}
	s.mu.Unlock()
	if err != nil {
		hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		herr := s.gcode(hctx, prep.HeatersOff)
		cancel()
		rec := faults.NewRecord(faults.CodeCFSOpFailed, s.now())
		rec.RawMsg = fmt.Sprintf("%s %s: %v", action, slot, err)
		rec.Values = []any{action, slot}
		rec.Action = "heaters_off"
		if herr != nil {
			rec.RawMsg += " TURN_OFF_HEATERS failed: " + herr.Error()
			rec.Action = "none"
		}
		s.addFault(rec)
		s.log.Printf("cfs %s %s stopped: %v", action, slot, err)
	} else {
		s.log.Printf("cfs %s %s done", action, slot)
	}
	s.emit("cfs_op")
}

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
