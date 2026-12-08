package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// Toolhead filament for CFS jobs (STATUS.md "Hub mount print start, 2026-10-18"):
//   - verified loads and unloads: done only when the toolhead sensor shows the result and
//     Klipper printed no error line while they ran;
//   - the prep's load_slot step: the slot the first extrusion uses ends up in the toolhead;
//   - prints k2core did not start: an empty toolhead with the CFS on is paused at once, with
//     k2core_print_load_resume offered.

const toolheadSensor = "filament_switch_sensor filament_sensor"

// EmptyHead is k2core_status.empty_head: a print k2core paused because the toolhead was empty.
type EmptyHead struct {
	Active bool   `json:"active"`
	Slot   string `json:"slot"`
	File   string `json:"file"`
	// Stage: pausing (PAUSE sent; Klipper runs it when the command in progress, often
	// START_PRINT's heating, returns), paused, loading, resuming, failed.
	Stage   string     `json:"stage"`
	Error   string     `json:"error"`
	FaultID string     `json:"fault_id"`
	Method  string     `json:"method"` // the agent method that loads Slot and resumes
	Since   *time.Time `json:"since,omitempty"`
}

// Klipper lines that mean a load or unload step did not do its work. "!!" is a Klipper error
// (fault JSON or plain); the box module prints "skip <CMD> due to error: <err>" and returns
// normally when an earlier error is still set [O 2026-10-18].
var reSkipLine = regexp.MustCompile(`(?i)\bskip\b.*\bdue to error\b`)

func opErrorLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "!!") || reSkipLine.MatchString(t)
}

// noteGcodeLine counts gcode responses and catches error lines while a load or unload runs.
func (s *Service) noteGcodeLine(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcodeLines++
	if s.opCapture != nil && opErrorLine(line) {
		*s.opCapture = append(*s.opCapture, strings.TrimSpace(line))
	}
}

// headFilament reads the toolhead sensor fresh (printer.objects.query), falling back to the
// subscription. filament_detected follows the filament even while "enabled" reads false,
// which it does with the CFS on [O 2026-10-18].
func (s *Service) headFilament(ctx context.Context) (bool, bool) {
	if s.mr.Connected() {
		var res struct {
			Status map[string]map[string]any `json:"status"`
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.mr.Call(cctx, "printer.objects.query",
			map[string]any{"objects": map[string]any{toolheadSensor: []string{"filament_detected", "enabled"}}}, &res)
		cancel()
		if err == nil {
			if o, ok := res.Status[toolheadSensor]; ok {
				if b, ok := o["filament_detected"].(bool); ok {
					s.st.Merge(map[string]any{toolheadSensor: map[string]any(o)})
					return b, true
				}
			}
		}
	}
	return s.st.Snapshot().FilamentDetected()
}

func sensorEnabled(sn printer.Snapshot) string {
	return printer.AsString(sn.Get(toolheadSensor, "enabled"))
}

// trackHead forgets the loaded slot once the toolhead sensor reads empty (an unload, a
// cancelled CFS print pulling the filament back, a runout).
func (s *Service) trackHead(sn printer.Snapshot) {
	det, ok := sn.FilamentDetected()
	if !ok || det {
		return
	}
	s.mu.Lock()
	old := s.headSlot
	s.headSlot = ""
	s.mu.Unlock()
	if old != "" {
		s.log.Printf("toolhead: sensor reads empty, %s no longer loaded", old)
		s.emit("toolhead")
	}
}

func (s *Service) setHeadSlot(slot string) {
	s.mu.Lock()
	s.headSlot = slot
	s.headSlotAt = s.now()
	s.mu.Unlock()
	s.emit("toolhead")
}

func (s *Service) headSlotNow() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headSlot
}

func (s *Service) setOpStep(step string) {
	s.mu.Lock()
	s.cfsOp.Step = step
	s.mu.Unlock()
	s.emit("cfs_op")
}

// opFailure is a step Klipper ran but reported as not done.
type opFailure struct {
	Step  string
	Lines []string
}

func (e *opFailure) Error() string {
	return fmt.Sprintf("%s: Klipper reported: %s", e.Step, strings.Join(e.Lines, " | "))
}

// runVerified sends the steps one by one, stops at the first one Klipper reports an error
// line for, and then checks the toolhead sensor shows the expected result: filament after a
// load, none after a CFS unload.
func (s *Service) runVerified(ctx context.Context, action, slot string, steps []string) error {
	timeout := time.Duration(s.cfg.CFS.StepTimeoutS) * time.Second
	caught := []string{}
	s.mu.Lock()
	s.opCapture = &caught
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.opCapture = nil
		s.mu.Unlock()
	}()
	start := time.Now()
	seen := map[string]bool{}
	for _, g := range steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.setOpStep(g)
		sctx, cancel := context.WithTimeout(ctx, timeout)
		err := s.mr.Script(sctx, g)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %w", g, err)
		}
		if bad := s.newErrorLines(ctx, start, seen); len(bad) > 0 {
			s.mu.Lock()
			s.cfsOp.Lines = append(s.cfsOp.Lines, bad...)
			s.mu.Unlock()
			s.log.Printf("cfs %s %s: %s: Klipper reported %q", action, slot, g, bad)
			return &opFailure{Step: g, Lines: bad}
		}
	}
	return s.verifyHead(ctx, action, slot)
}

// newErrorLines returns error lines not reported yet: caught from notify_gcode_response, and
// from Moonraker's server.gcode_store since start (the same lines, in case Moonraker does not
// send gcode responses to agents; QUESTIONS.md k2core 1).
func (s *Service) newErrorLines(ctx context.Context, start time.Time, seen map[string]bool) []string {
	var out []string
	add := func(l string) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	s.mu.Lock()
	if s.opCapture != nil {
		for _, l := range *s.opCapture {
			add(l)
		}
	}
	s.mu.Unlock()
	var store struct {
		Store []struct {
			Message string  `json:"message"`
			Time    float64 `json:"time"`
			Type    string  `json:"type"`
		} `json:"gcode_store"`
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := s.mr.Call(cctx, "server.gcode_store", map[string]any{"count": 100}, &store)
	cancel()
	if err == nil {
		from := float64(start.UnixNano())/1e9 - 1
		for _, e := range store.Store {
			if e.Type != "command" && e.Time >= from && opErrorLine(e.Message) {
				add(strings.TrimSpace(e.Message))
			}
		}
	}
	return out
}

func (s *Service) verifyWait() time.Duration {
	if s.cfsVerifyMax > 0 {
		return s.cfsVerifyMax
	}
	return 10 * time.Second
}

// verifyHead waits up to verifyWait for the toolhead sensor to show the result.
func (s *Service) verifyHead(ctx context.Context, action, slot string) error {
	if action == "unload" && slot == "rack" {
		// QUIT_MATERIAL backs the end out of the extruder only; the owner pulls the rest out
		// of the tube by hand, so the switch may still see it. Logged, not required.
		det, known := s.headFilament(ctx)
		s.log.Printf("cfs unload rack: toolhead sensor after QUIT_MATERIAL: filament %v (known %v)", det, known)
		s.setHeadSlot("")
		return nil
	}
	want := action == "load"
	deadline := time.Now().Add(s.verifyWait())
	s.setOpStep("verify")
	for {
		det, known := s.headFilament(ctx)
		if known && det == want {
			if want {
				s.setHeadSlot(slot)
			} else {
				s.setHeadSlot("")
			}
			s.log.Printf("cfs %s %s verified: toolhead sensor filament %v (sensor enabled %s)", action, slot, det, sensorEnabled(s.st.Snapshot()))
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !known {
				return fmt.Errorf("the toolhead filament sensor did not report, so the %s of %s cannot be confirmed", action, slot)
			}
			if want {
				return fmt.Errorf("every step returned, but the toolhead sensor still reads empty %s after the load of %s", s.verifyWait(), slot)
			}
			return fmt.Errorf("every step returned, but the toolhead sensor still sees filament %s after the unload", s.verifyWait())
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// ---- prep: load_slot ----

func (e prepExec) Op(ctx context.Context, op string, args map[string]any) error {
	switch op {
	case prep.OpLoadSlot:
		slot, _ := args["slot"].(string)
		fileLoadsTool, _ := args["file_loads_tool"].(bool)
		return e.s.loadSlotOp(ctx, slot, fileLoadsTool)
	}
	return fmt.Errorf("unknown operation %q", op)
}

// loadSlotOp makes sure the toolhead holds slot before the print starts (or, when the file
// selects its own T<n> after START_PRINT before extruding, leaves the nozzle empty for clean
// 140 °C strain-gauge Z probing so the file's T<n> loads slot at print temp right before the
// prime line).
func (s *Service) loadSlotOp(ctx context.Context, slot string, fileLoadsTool bool) error {
	if _, _, ok := cfs.ParseSlot(slot); !ok {
		return fmt.Errorf("bad slot %q", slot)
	}
	det, known := s.headFilament(ctx)
	sn := s.st.Snapshot()
	if !known {
		return fmt.Errorf("the toolhead filament sensor reports nothing, so k2core cannot tell whether %s must be loaded", slot)
	}
	cur := s.headSlotNow()
	if det {
		switch {
		case cur == slot:
			s.log.Printf("load_slot: the toolhead already holds %s (k2core loaded it), no load", slot)
			return nil
		case cur == "":
			s.log.Printf("load_slot: the toolhead holds filament k2core did not load (sensor enabled %s); trusting it is %s, no load", sensorEnabled(sn), slot)
			return nil
		case cur == "rack":
			return fmt.Errorf("the toolhead holds the external spool's filament, but the job needs CFS slot %s: unload it (k2core_cfs_action unload box 0) and pull it out first", slot)
		}
		if fileLoadsTool {
			s.log.Printf("load_slot: the toolhead holds %s, the job needs %s and selects its own tool: unloading %s so T<n> loads %s after START_PRINT", cur, slot, cur, slot)
			return s.prepCFS(ctx, "unload", cur, []string{boxErrorClear, "BOX_QUIT_MATERIAL"})
		}
		s.log.Printf("load_slot: the toolhead holds %s, the job needs %s: unload, then load", cur, slot)
		if err := s.prepCFS(ctx, "unload", cur, []string{boxErrorClear, "BOX_QUIT_MATERIAL"}); err != nil {
			return err
		}
	} else {
		if fileLoadsTool {
			s.log.Printf("load_slot: the toolhead is empty and the file selects its own tool before extruding; leaving empty for START_PRINT Z-homing so T<n> loads %s", slot)
			return nil
		}
		s.log.Printf("load_slot: the toolhead is empty, loading %s", slot)
	}
	steps := cfsLoadSteps(slot)
	if !det {
		steps = append([]string{boxErrorClear}, steps...)
	}
	return s.prepCFS(ctx, "load", slot, steps)
}

// prepCFS runs a verified load or unload inside the prep, shown in k2core_status.cfs_op.
func (s *Service) prepCFS(ctx context.Context, action, slot string, steps []string) error {
	s.mu.Lock()
	now := s.now().UTC()
	s.cfsOp = CFSOp{Running: true, Action: action, Slot: slot, Stage: "running", Steps: steps, Started: &now,
		Purpose: "prep", Offer: []string{}, Lines: []string{}}
	s.mu.Unlock()
	s.emit("cfs_op")
	s.log.Printf("prep: cfs %s %s: %v", action, slot, steps)
	err := s.runVerified(ctx, action, slot, steps)
	s.mu.Lock()
	s.cfsOp.Running = false
	switch {
	case err == nil:
		s.cfsOp.Stage, s.cfsOp.Step, s.cfsOp.Verified = "done", "", true
	case ctx.Err() != nil:
		s.cfsOp.Stage, s.cfsOp.Error = "aborted", "aborted"
	default:
		s.cfsOp.Stage, s.cfsOp.Error = "failed", err.Error()
		s.cfsOp.Offer = []string{"clear_error", "retry"}
		s.cfsOp.Retry = map[string]any{"method": "k2core_print_start", "arguments": map[string]any{"filename": s.prepSt.Filename}}
	}
	s.mu.Unlock()
	s.emit("cfs_op")
	if err != nil {
		return fmt.Errorf("%s %s: %w", action, slot, err)
	}
	return nil
}

// ---- prints k2core did not start ----

// checkEmptyHead runs when a print k2core did not prepare starts (or one it paused for an
// empty toolhead is resumed by someone else). With the CFS on and nothing in the toolhead, and
// a file that extrudes before any T<n> (so nothing will load a slot), it pauses the print and
// raises fault 9010 naming the slot to load. It never acts while the head holds filament.
func (s *Service) checkEmptyHead(file string, resumed bool) {
	if !s.cfg.Print.EmptyHeadPause {
		return
	}
	sn := s.st.Snapshot()
	view := cfs.FromSnapshot(sn)
	if !view.Present || view.Enable != 1 {
		s.log.Printf("empty head check %s: CFS not on (present %v, enable %d), nothing to do", file, view.Present, view.Enable)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	det, known := s.headFilament(ctx)
	cancel()
	if !known {
		s.log.Printf("empty head check %s: toolhead sensor state unknown, not acting", file)
		return
	}
	if det {
		s.log.Printf("empty head check %s: the toolhead holds filament (sensor enabled %s), nothing to do", file, sensorEnabled(sn))
		if resumed {
			s.mu.Lock()
			s.emptyHead = EmptyHead{}
			s.mu.Unlock()
			s.emit("empty_head")
		}
		return
	}
	tool, extrudeFirst, err := gcodefile.ReadStart(filepath.Join(s.cfg.Paths.Gcodes, file))
	switch {
	case err != nil:
		s.log.Printf("empty head check %s: cannot read the file (%v): treating it as having no T<n>", file, err)
	case tool >= 0 && !extrudeFirst && !resumed:
		s.log.Printf("empty head check %s: the file selects T%d before it extrudes, so the CFS loads that slot itself; not pausing", file, tool)
		return
	}
	if tool < 0 {
		tool = 0
	}
	logical, _ := cfs.ToolSlot(tool)
	slot := view.Mapped(logical)
	if ps := s.st.Snapshot().PrintState(); ps != "printing" {
		s.log.Printf("empty head check %s: print is %s now, not pausing", file, ps)
		return
	}
	now := s.now().UTC()
	rec := faults.NewRecord(faults.CodeEmptyHead, s.now())
	rec.Message = fmt.Sprintf("No filament in the toolhead: load %s and resume", slot)
	rec.RawMsg = fmt.Sprintf("%s started outside k2core with the CFS on and an empty toolhead (first extrusion uses T%d -> %s, file %s). Paused. Call k2core_print_load_resume.",
		file, tool, slot, map[bool]string{true: "has no T<n> before it extrudes", false: "was resumed with the head still empty"}[!resumed])
	rec.Values = []any{slot, file}
	rec.Printing = true
	rec.Action = "k2core_paused"
	rec = s.addFault(rec)
	s.mu.Lock()
	s.emptyHead = EmptyHead{Active: true, Slot: slot, File: file, Stage: "pausing", FaultID: rec.ID,
		Method: "k2core_print_load_resume", Since: &now}
	s.mu.Unlock()
	s.emit("empty_head")
	s.log.Printf("empty head: %s: pausing, load %s and resume", file, slot)
	// PAUSE goes through the gcode queue: while START_PRINT heats or homes, Klipper runs it
	// when that command returns, before the next file line. Wait for it that long.
	pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Minute)
	perr := s.printAction(pctx, "pause")
	pcancel()
	s.mu.Lock()
	if s.emptyHead.Active && s.emptyHead.Stage == "pausing" {
		if perr != nil {
			s.emptyHead.Stage, s.emptyHead.Error = "failed", "pause failed: "+perr.Error()
		} else {
			s.emptyHead.Stage = "paused"
		}
	}
	s.mu.Unlock()
	if perr != nil {
		s.log.Printf("empty head: pause failed: %v", perr)
	} else {
		s.log.Printf("empty head: %s paused", file)
	}
	s.emit("empty_head")
}

// mPrintLoadResume loads the slot an empty-toolhead pause names (or the slot given), verifies
// it, brings the nozzle back to the paused print's target and resumes. Paused prints only. With
// filament already in the toolhead it loads nothing and only resumes.
func (s *Service) mPrintLoadResume(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Slot       string `json:"slot"`
		ClearError *bool  `json:"clear_error"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if !s.cfg.CFS.LoadUnloadEnabled {
		return nil, moon.Errf(403, "load and unload are off in core.json (cfs.load_unload_enabled)")
	}
	sn := s.st.Snapshot()
	if sn.PrintState() != "paused" {
		return nil, moon.Errf(409, "only while a print is paused (print is %q)", sn.PrintState())
	}
	if s.busy() {
		return nil, moon.Errf(409, "busy: a print start, load or unload is running")
	}
	if s.unclog.Busy() {
		return nil, moon.Errf(409, "a heat-and-unclog operation is running: stop it first")
	}
	view := cfs.FromSnapshot(sn)
	if !view.Present {
		return nil, moon.Errf(409, "no CFS is connected")
	}
	slot := strings.ToUpper(strings.TrimSpace(a.Slot))
	s.mu.Lock()
	if slot == "" {
		slot = s.emptyHead.Slot
	}
	s.mu.Unlock()
	if slot == "" {
		tool, _, err := gcodefile.ReadStart(filepath.Join(s.cfg.Paths.Gcodes, sn.Filename()))
		if err != nil || tool < 0 {
			tool = 0
		}
		logical, _ := cfs.ToolSlot(tool)
		slot = view.Mapped(logical)
	}
	unit, sl, ok := view.Slot(slot)
	if !ok {
		return nil, moon.Errf(400, "slot must be T1A..T4D")
	}
	if !unit.Connected || !sl.Loaded {
		return nil, moon.Errf(409, "slot %s has no filament or its CFS unit is not connected", slot)
	}
	det, known := s.headFilament(ctx)
	if !known {
		return nil, moon.Errf(409, "the toolhead filament sensor reports nothing; load by hand and resume")
	}
	target := sn.Num("extruder", "target")
	if target < 170 {
		if pt := sn.Num("gcode_macro PRINTER_PARAM", "hotend_temp"); pt >= 170 {
			target = pt
		} else {
			s.mu.Lock()
			if s.pausedHotendC >= 170 {
				target = s.pausedHotendC
			}
			s.mu.Unlock()
		}
	}
	resume := func(rctx context.Context) error {
		s.mu.Lock()
		s.emptyHead.Stage = "resuming"
		s.mu.Unlock()
		if target > 0 {
			// the load macros leave the nozzle at their own temperature
			if err := s.gcode(rctx, fmt.Sprintf("M109 S%.0f", target)); err != nil {
				return fmt.Errorf("reheat to %.0f C: %w", target, err)
			}
		}
		cctx, cancel := context.WithTimeout(rctx, s.callTimeout())
		defer cancel()
		if err := s.printAction(cctx, "resume"); err != nil {
			s.mu.Lock()
			s.emptyHead.Stage, s.emptyHead.Error = "failed", "resume failed: "+err.Error()
			s.mu.Unlock()
			return fmt.Errorf("resume: %w", err)
		}
		s.mu.Lock()
		id := s.emptyHead.FaultID
		s.emptyHead = EmptyHead{}
		s.mu.Unlock()
		if id != "" {
			s.faults.Ack(id)
		}
		s.emit("empty_head")
		return nil
	}
	if det {
		s.log.Printf("load_resume: the toolhead already holds filament: no load, resuming")
		if err := resume(ctx); err != nil {
			return nil, moon.Errf(500, "%v", err)
		}
		return map[string]any{"started": false, "loaded": false, "resumed": true,
			"reason": "the toolhead already holds filament"}, nil
	}
	clearErr := a.ClearError == nil || *a.ClearError
	s.mu.Lock()
	if s.emptyHead.Active {
		s.emptyHead.Stage, s.emptyHead.Error = "loading", ""
	}
	s.mu.Unlock()
	s.log.Printf("load_resume: loading %s into the empty toolhead while paused, then resume (nozzle target %.0f)", slot, target)
	res, err := s.launchCFSOp("load", slot, cfsLoadSteps(slot), cfsOpts{ClearError: clearErr, Purpose: "resume", Then: resume,
		Retry: map[string]any{"method": "k2core_print_load_resume", "arguments": map[string]any{"slot": slot, "clear_error": true}}})
	if err != nil {
		return nil, err
	}
	res["resume_after"] = true
	return res, nil
}

// ---- cancel ----

// cancelPrint cancels a running or paused print through Moonraker (printer.print.cancel,
// CANCEL_PRINT on the Klipper socket when Moonraker is down). The safety monitor then turns
// the heaters off safety.heaters_off_after_cancel_s after print_stats reads cancelled, as for
// any cancel. A CANCEL_PRINT waits in Klipper's queue behind the command in progress (a
// START_PRINT heating), so the answer may come later than the reply.
func (s *Service) cancelPrint(ctx context.Context, ps string) (map[string]any, error) {
	if s.cancelCFSOp() == nil {
		s.log.Printf("print cancel: stopped the running load first")
	}
	res := map[string]any{"cancelled": true, "what": "print", "state": ps,
		"heaters_off_after_s": s.cfg.Safety.HeatersOffAfterCancelS}
	s.mu.Lock()
	if s.cancelling {
		s.mu.Unlock()
		res["pending"] = true
		s.log.Printf("print cancel: CANCEL_PRINT is already running in Klipper; ignoring duplicate cancel request")
		return res, nil
	}
	s.cancelling = true
	s.mu.Unlock()
	s.log.Printf("print cancel: cancelling the %s print %s", ps, s.st.Snapshot().Filename())
	done := make(chan error, 1)
	go func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := s.printAction(cctx, "cancel")
		s.mu.Lock()
		s.cancelling = false
		s.mu.Unlock()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return nil, moon.Errf(500, "cancel: %v", err)
		}
	case <-time.After(s.callTimeout()):
		res["pending"] = true
		s.log.Printf("print cancel: CANCEL_PRINT is queued behind the command Klipper is running")
	case <-ctx.Done():
		return nil, errors.New("cancel: " + ctx.Err().Error())
	}
	s.mu.Lock()
	s.emptyHead = EmptyHead{}
	s.mu.Unlock()
	s.emit("print_cancel")
	return res, nil
}
