package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
	"github.com/sworrl/k2ctl/os/core/internal/unclog"
)

// Heat and unclog (STATUS.md change request 2026-10-17). The engine (internal/unclog) runs
// the jogs, positions and routines; this file holds the agent methods and the guards:
//
//   - nothing while printing (stop, cancel and answers always work),
//   - while paused only heat, extruder jogs and the purge-chute position,
//   - positions and the cutter need the printer homed; Home only when idle,
//   - not while a print prep or CFS load/unload runs, and those refuse while this runs,
//   - the unclog heater watchdog (unclog.idle_off_min) in Tick.

func (s *Service) newUnclog() *unclog.Engine {
	return &unclog.Engine{
		Cfg:      s.cfg.Unclog,
		M:        unclogMachine{s},
		Log:      s.log.Printf,
		OnChange: func() { s.emit("unclog") },
		Now:      func() time.Time { return s.now() },
	}
}

type unclogMachine struct{ s *Service }

func (m unclogMachine) Script(ctx context.Context, g string) error { return m.s.gcode(ctx, g) }
func (m unclogMachine) Nozzle() (float64, float64, bool) {
	sn := m.s.st.Snapshot()
	t, ok := printer.AsFloat(sn.Get("extruder", "temperature"))
	return t, sn.Num("extruder", "target"), ok
}
func (m unclogMachine) Sensor() (bool, bool) { return m.s.st.Snapshot().FilamentDetected() }

// homed reports X, Y and Z homed (toolhead.homed_axes).
func homed(sn printer.Snapshot) bool {
	h := strings.ToLower(sn.Str("toolhead", "homed_axes"))
	return strings.Contains(h, "x") && strings.Contains(h, "y") && strings.Contains(h, "z")
}

// unclogGate refuses what the print state does not allow. what: heat, jog, purge_pos, other.
func (s *Service) unclogGate(sn printer.Snapshot, what string) error {
	if sn.KlippyState() != "ready" {
		return moon.Errf(409, "Klipper is not ready (%s)", sn.KlippyState())
	}
	switch sn.PrintState() {
	case "printing":
		return moon.Errf(409, "not while printing")
	case "paused":
		if what != "heat" && what != "jog" && what != "purge_pos" {
			return moon.Errf(409, "while paused only heat, extruder jogs and the purge chute are allowed; resume or cancel the print first")
		}
	}
	s.mu.Lock()
	busy := s.prepSt.Running || s.cfsOp.Running
	s.mu.Unlock()
	if busy && what != "heat" {
		return moon.Errf(409, "a print start, load or unload is running")
	}
	return nil
}

// nozzleCold returns an error when the nozzle is below min_extrude_temp.
func (s *Service) nozzleCold(sn printer.Snapshot) error {
	t, ok := printer.AsFloat(sn.Get("extruder", "temperature"))
	minC := s.cfg.Unclog.MinExtrudeC
	if !ok {
		return moon.Errf(409, "nozzle temperature unknown")
	}
	if t < minC {
		return moon.Errf(409, "nozzle is %.0f C: heat to %.0f C first (min_extrude_temp)", t, minC)
	}
	if v, ok := sn.Get("extruder", "can_extrude").(bool); ok && !v {
		return moon.Errf(409, "Klipper says the nozzle is too cold to extrude: heat to %.0f C first", minC)
	}
	return nil
}

func (s *Service) unclogBegin(kind, name, material string, steps []string, body func(ctx context.Context, r *unclog.Run) error) error {
	s.mu.Lock()
	root := s.root
	s.mu.Unlock()
	if err := s.unclog.Begin(root, kind, name, material, steps, body); err != nil {
		return moon.Errf(409, "%v", err)
	}
	return nil
}

func (s *Service) unclogMaterial(name string) (config.UnclogMaterial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "" {
		name = "PLA"
	}
	m, ok := s.cfg.Unclog.Material(name)
	if !ok {
		names := []string{}
		for _, x := range s.cfg.Unclog.Materials {
			names = append(names, x.Name)
		}
		return m, moon.Errf(400, "unknown material %q (%s)", name, strings.Join(names, ", "))
	}
	return m, nil
}

// ---- methods ----

// mUnclogHeat: {"temp_c": 230} or {"material": "TPU"}; 0 turns the nozzle off.
func (s *Service) mUnclogHeat(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		TempC    *float64 `json:"temp_c"`
		Material string   `json:"material"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	sn := s.st.Snapshot()
	var target float64
	switch {
	case a.TempC != nil:
		target = *a.TempC
	case a.Material != "":
		m, err := s.unclogMaterial(a.Material)
		if err != nil {
			return nil, err
		}
		target = m.HotC
	default:
		return nil, moon.Errf(400, "temp_c or material is required")
	}
	if target < 0 || math.IsNaN(target) {
		return nil, moon.Errf(400, "temp_c must be >= 0")
	}
	if target > 0 {
		if err := s.unclogGate(sn, "heat"); err != nil {
			return nil, err
		}
	} else if sn.PrintState() == "printing" {
		// off is allowed everywhere except mid-print (that would ruin the print)
		return nil, moon.Errf(409, "not while printing")
	}
	clamped := false
	if max := s.cfg.Print.MaxExtruderC; target > max {
		target, clamped = max, true
	}
	target = math.Round(target)
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
	defer cancel()
	if err := s.gcode(cctx, unclog.HeatGcode(target)); err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	s.unclog.Arm(target > 0)
	s.log.Printf("unclog: nozzle target %.0f C (clamped %v)", target, clamped)
	s.emit("unclog")
	return map[string]any{"ok": true, "target_c": target, "clamped": clamped}, nil
}

// mUnclogJog: {"action": "extrude"|"retract", "mm": 10, "speed": 3}.
func (s *Service) mUnclogJog(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Action string  `json:"action"`
		MM     float64 `json:"mm"`
		Speed  float64 `json:"speed"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	sign := map[string]float64{"extrude": 1, "retract": -1}[a.Action]
	if sign == 0 {
		return nil, moon.Errf(400, "action must be extrude or retract")
	}
	if a.MM < 1 || a.MM > 150 {
		return nil, moon.Errf(400, "mm must be 1..150")
	}
	if a.Speed == 0 {
		a.Speed = 3
	}
	if a.Speed < 0.5 || a.Speed > 8 {
		return nil, moon.Errf(400, "speed must be 0.5..8 mm/s")
	}
	sn := s.st.Snapshot()
	if err := s.unclogGate(sn, "jog"); err != nil {
		return nil, err
	}
	if err := s.nozzleCold(sn); err != nil {
		return nil, err
	}
	s.unclog.Touch()
	segs := unclog.Segments(sign*a.MM, a.Speed, s.cfg.Unclog.SegmentS)
	mm, speed := sign*a.MM, a.Speed
	err := s.unclogBegin("jog", a.Action, "", []string{a.Action}, func(ctx context.Context, r *unclog.Run) error {
		r.Step(a.Action, fmt.Sprintf("%.0f mm at %.1f mm/s", a.MM, speed))
		_, err := r.Move(mm, speed, func(moved float64) (bool, float64) {
			r.Progress(moved/a.MM, fmt.Sprintf("%.0f of %.0f mm", moved, a.MM))
			return false, 0
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"started": true, "mm": mm, "speed": speed, "segments": len(segs)}, nil
}

// mUnclogStop ends a jog or routine after the current segment. Leaves the heater as it is.
func (s *Service) mUnclogStop(ctx context.Context, raw json.RawMessage) (any, error) {
	s.unclog.Touch()
	return map[string]any{"stopping": s.unclog.Stop("k2core_unclog_stop")}, nil
}

// mUnclogMove: {"to": "purge"|"access"}.
func (s *Service) mUnclogMove(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		To string `json:"to"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	sn := s.st.Snapshot()
	var g string
	switch a.To {
	case "purge":
		if err := s.unclogGate(sn, "purge_pos"); err != nil {
			return nil, err
		}
		g = unclog.GcodePurgePos
	case "access":
		if err := s.unclogGate(sn, "other"); err != nil {
			return nil, err
		}
		g = s.accessGcode(sn)
	default:
		return nil, moon.Errf(400, "to must be purge or access")
	}
	if !homed(sn) {
		return nil, moon.Errf(409, "the printer is not homed: home it first (k2core_unclog_home)")
	}
	s.unclog.Touch()
	if err := s.unclogBegin("move", a.To, "", []string{a.To}, func(ctx context.Context, r *unclog.Run) error {
		r.Step(a.To, "")
		return r.Script(g)
	}); err != nil {
		return nil, err
	}
	return map[string]any{"started": true, "to": a.To}, nil
}

// accessGcode lowers the bed to at least unclog.access_z, then brings the head to the front
// middle, in absolute coordinates inside a saved gcode state.
func (s *Service) accessGcode(sn printer.Snapshot) string {
	u := s.cfg.Unclog
	z := u.AccessZ
	if pos, ok := sn.Get("toolhead", "position").([]any); ok && len(pos) >= 3 {
		if cz, ok := printer.AsFloat(pos[2]); ok && cz > z {
			z = cz
		}
	}
	if mx, ok := sn.Get("toolhead", "axis_maximum").([]any); ok && len(mx) >= 3 {
		if m, ok := printer.AsFloat(mx[2]); ok && m > 0 && z > m {
			z = m
		}
	}
	return fmt.Sprintf("SAVE_GCODE_STATE NAME=k2core_access\nG90\nG1 Z%.1f F600\nG1 X%.1f Y%.1f F6000\nM400\nRESTORE_GCODE_STATE NAME=k2core_access", z, u.AccessX, u.AccessY)
}

// mUnclogHome runs G28, only when idle.
func (s *Service) mUnclogHome(ctx context.Context, raw json.RawMessage) (any, error) {
	sn := s.st.Snapshot()
	if err := s.unclogGate(sn, "other"); err != nil {
		return nil, err
	}
	if sn.Active() {
		return nil, moon.Errf(409, "home only when idle")
	}
	s.unclog.Touch()
	if err := s.unclogBegin("home", "home", "", []string{"home"}, func(ctx context.Context, r *unclog.Run) error {
		r.Step("home", "G28")
		return r.Script("G28")
	}); err != nil {
		return nil, err
	}
	return map[string]any{"started": true}, nil
}

// mUnclogRoutine: {"name": "pull_out", "material": "TPU", "mm": 50, "speed": 2}.
func (s *Service) mUnclogRoutine(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Name     string  `json:"name"`
		Material string  `json:"material"`
		MM       float64 `json:"mm"`
		Speed    float64 `json:"speed"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if !slices.Contains(unclog.Routines, a.Name) {
		return nil, moon.Errf(400, "name must be one of %s", strings.Join(unclog.Routines, ", "))
	}
	if a.Speed != 0 && (a.Speed < 0.5 || a.Speed > 8) {
		return nil, moon.Errf(400, "speed must be 0.5..8 mm/s")
	}
	sn := s.st.Snapshot()
	if err := s.unclogGate(sn, "routine"); err != nil {
		return nil, err
	}
	m, err := s.unclogMaterial(a.Material)
	if err != nil {
		return nil, err
	}
	spec, err := s.unclog.Build(a.Name, unclog.Params{Material: m, MM: a.MM, Speed: a.Speed})
	if err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	if spec.NeedsHomed && !homed(sn) {
		return nil, moon.Errf(409, "the printer is not homed: home it first (k2core_unclog_home)")
	}
	s.unclog.Touch()
	if err := s.unclogBegin("routine", a.Name, m.Name, spec.Steps, spec.Body); err != nil {
		return nil, err
	}
	s.playUnclogTune()
	return map[string]any{"started": true, "name": a.Name, "material": m.Name, "steps": spec.Steps}, nil
}

// playUnclogTune plays sound.unclog_tune in the background: it never holds up the routine.
func (s *Service) playUnclogTune() {
	s.mu.Lock()
	tune, on := s.cfg.Sound.UnclogTune, s.cfg.Sound.Enabled
	hook := s.tuneHook
	s.mu.Unlock()
	if tune == "" || !on {
		return
	}
	if hook != nil {
		go hook(tune)
		return
	}
	go s.playOrBeep(tune, 0)
}

// mUnclogAnswer: {"prompt_id": "p-3", "answer": "done"|"again"|"cancel"|"cut"}.
func (s *Service) mUnclogAnswer(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		PromptID string `json:"prompt_id"`
		Answer   string `json:"answer"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if err := s.unclog.Answer(a.PromptID, a.Answer); err != nil {
		return nil, moon.Errf(409, "%v", err)
	}
	return map[string]any{"ok": true}, nil
}

// mUnclogCancel cancels the running routine (or jog) at any step.
func (s *Service) mUnclogCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	s.unclog.Touch()
	if !s.unclog.Stop("k2core_unclog_cancel") {
		return nil, moon.Errf(409, "nothing is running")
	}
	return map[string]any{"cancelling": true}, nil
}

// mUnclogUnlock releases the motors (M84) so the head can be moved by hand: {"confirm": true}.
// Klipper forgets the homed position with the motors; k2core marks the axes unhomed at once
// so the next status already says so. Refused while a print is printing or paused, and while
// another operation runs. The screen confirms first; the result carries a warning when the
// nozzle is at or above unclog.unlock_warn_c.
func (s *Service) mUnclogUnlock(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Confirm bool `json:"confirm"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if !a.Confirm {
		return nil, moon.Errf(400, "confirm must be true: the motors release and the head can drop or move freely")
	}
	sn := s.st.Snapshot()
	if st := sn.PrintState(); st == "printing" || st == "paused" {
		return nil, moon.Errf(409, "not while a print is %s: the head would lose its position", st)
	}
	if err := s.unclogGate(sn, "other"); err != nil {
		return nil, err
	}
	if s.unclog.Busy() {
		return nil, moon.Errf(409, "%v", unclog.ErrBusy)
	}
	s.unclog.Touch()
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
	defer cancel()
	if err := s.gcode(cctx, unclog.GcodeUnlock); err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	s.st.Merge(map[string]any{"toolhead": map[string]any{"homed_axes": ""}})
	t, tok := printer.AsFloat(sn.Get("extruder", "temperature"))
	res := map[string]any{"ok": true, "homed": false}
	if tok {
		res["nozzle_c"] = math.Round(t)
		if t >= s.cfg.Unclog.UnlockWarnC {
			res["warning"] = fmt.Sprintf("the nozzle is %.0f C: do not touch the hotend until it is under %.0f C", t, s.cfg.Unclog.UnlockWarnC)
		}
	}
	s.log.Printf("unclog: head unlocked (M84), nozzle %.0f C", t)
	s.emit("unclog")
	return res, nil
}

// logUnclogCall logs every k2core_unclog_* call, its arguments and its result, one line.
func (s *Service) logUnclogCall(name string, fn moon.Handler) moon.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		args := strings.TrimSpace(string(raw))
		if args == "" || args == "null" {
			args = "{}"
		}
		res, err := fn(ctx, raw)
		if err != nil {
			s.log.Printf("unclog call %s %s -> error: %v", name, clip(args, 200), err)
			return res, err
		}
		b, _ := json.Marshal(res)
		s.log.Printf("unclog call %s %s -> %s", name, clip(args, 200), clip(string(b), 300))
		return res, nil
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// mUnclogMaterial adds or changes a preset and saves the list in core.json:
// {"name": "PLA", "hot_c": 215, "pull_c": 90, "slow_mm_s": 2}, or {"name": "X", "delete": true}.
func (s *Service) mUnclogMaterial(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		config.UnclogMaterial
		Delete bool `json:"delete"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	a.Name = strings.TrimSpace(a.Name)
	s.mu.Lock()
	list := append([]config.UnclogMaterial{}, s.cfg.Unclog.Materials...)
	s.mu.Unlock()
	idx := slices.IndexFunc(list, func(m config.UnclogMaterial) bool { return strings.EqualFold(m.Name, a.Name) })
	if a.Delete {
		if idx < 0 {
			return nil, moon.Errf(404, "no material %q", a.Name)
		}
		list = slices.Delete(list, idx, idx+1)
	} else {
		if err := config.ValidateMaterial(a.UnclogMaterial, s.cfg.Unclog.MinExtrudeC, s.cfg.Print.MaxExtruderC); err != nil {
			return nil, moon.Errf(400, "%v", err)
		}
		if idx >= 0 {
			list[idx] = a.UnclogMaterial
		} else {
			list = append(list, a.UnclogMaterial)
		}
	}
	if s.cfg.Path != "" {
		if err := config.Patch(s.cfg.Path, "unclog", map[string]any{"materials": list}); err != nil {
			return nil, moon.Errf(500, "saving core.json: %v", err)
		}
	}
	s.mu.Lock()
	s.cfg.Unclog.Materials = list
	s.mu.Unlock()
	s.emit("unclog")
	return map[string]any{"ok": true, "materials": list}, nil
}

// ---- tick and status ----

// checkUnclog runs once a second: it cancels anything running when a print starts printing,
// and runs the unclog heater watchdog.
func (s *Service) checkUnclog(now time.Time, sn printer.Snapshot) {
	if sn.PrintState() == "printing" && s.unclog.Busy() {
		s.unclog.Stop("a print is printing")
	}
	if !s.unclog.CheckWatchdog(now, sn.Num("extruder", "target")) {
		return
	}
	s.log.Printf("unclog: nozzle heated through heat-and-unclog with no command or answer for %d min: turning it off",
		s.cfg.Unclog.IdleOffMin)
	s.unclog.Stop("heater watchdog")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := s.gcode(ctx, unclog.HeatGcode(0)); err != nil {
		s.log.Printf("unclog: watchdog M104 S0 failed: %v", err)
	}
	cancel()
	s.emit("unclog")
}

// unclogStatus is k2core_status.unclog.
func (s *Service) unclogStatus(sn printer.Snapshot) map[string]any {
	op := s.unclog.Status()
	t, tok := printer.AsFloat(sn.Get("extruder", "temperature"))
	var temp any
	if tok {
		temp = math.Round(t*10) / 10
	}
	var sensor any
	if det, known := sn.FilamentDetected(); known {
		sensor = det
	}
	var left any
	if d, armed := s.unclog.Watchdog(s.now()); armed && sn.Num("extruder", "target") > 0 {
		left = int64(d.Round(time.Second) / time.Second)
	}
	allowed := "all"
	switch {
	case sn.PrintState() == "printing":
		allowed = "none"
	case sn.PrintState() == "paused":
		allowed = "heat_jog"
	}
	s.mu.Lock()
	mats := append([]config.UnclogMaterial{}, s.cfg.Unclog.Materials...)
	s.mu.Unlock()
	return map[string]any{
		"op":            op,
		"nozzle":        map[string]any{"temp_c": temp, "target_c": sn.Num("extruder", "target"), "min_extrude_c": s.cfg.Unclog.MinExtrudeC, "max_c": s.cfg.Print.MaxExtruderC, "can_extrude": s.nozzleCold(sn) == nil},
		"filament":      sensor,
		"homed":         homed(sn),
		"allowed":       allowed,
		"idle_off_min":  s.cfg.Unclog.IdleOffMin,
		"idle_off_s":    left,
		"materials":     mats,
		"part_fan":      sn.Num("output_pin fan0", "value"),
		"segment_s":     s.cfg.Unclog.SegmentS,
		"pull_speed":    s.cfg.Unclog.PullSpeedMMS,
		"cool_down_c":   s.cfg.Unclog.CoolDownC,
		"slip_mm":       s.cfg.Unclog.SlipMM,
		"unlock_warn_c": s.cfg.Unclog.UnlockWarnC,
		"routines":      unclog.Routines,
	}
}
