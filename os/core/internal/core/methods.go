package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/materials"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
	"github.com/sworrl/k2ctl/os/core/internal/sysinfo"
)

func (s *Service) registerMethods() {
	h := map[string]moon.Handler{
		"k2core_status":            func(context.Context, json.RawMessage) (any, error) { return s.Status(), nil },
		"k2core_print_start":       s.mPrintStart,
		"k2core_print_check":       s.mPrintCheck,
		"k2core_print_cancel":      s.mPrintCancel,
		"k2core_print_load_resume": s.mPrintLoadResume,
		"k2core_print_request":     s.mPrintRequest,
		"k2core_cfs_map":           s.mCFSMap,
		"k2core_cfs_set":           s.mCFSSet,
		"k2core_cfs_action":        s.mCFSAction,
		"k2core_fault_list":        s.mFaultList,
		"k2core_fault_clear":       s.mFaultClear,
		"k2core_power_loss":        s.mPowerLoss,
		"k2core_confirm":           s.mConfirm,
		"k2core_beep":              s.mBeep,
		"k2core_light":             s.mLight,
		"k2core_wifi_status":       s.mWifiStatus,
		"k2core_wifi_scan":         s.mWifiScan,
		"k2core_wifi_connect":      s.mWifiConnect,
		"k2core_wifi_forget":       s.mWifiForget,
		"k2core_system_info":       s.mSystemInfo,
		"k2core_system_reboot":     s.mSystemReboot,
		"k2core_system_logs":       s.mSystemLogs,
		"k2core_system_update":     s.mSystemUpdate,
		"k2core_config_get":        func(context.Context, json.RawMessage) (any, error) { return s.cfg.Redacted(), nil },
		"k2core_material_rules": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"families": materials.Rules(), "cfs_humidity_warn": materials.CFSHumidityWarn}, nil
		},
		"k2core_tunes": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"tunes": sysinfo.Tunes(), "names": sysinfo.TuneNames(""),
				"complete_names": sysinfo.TuneNames("complete"), "alert_names": sysinfo.TuneNames("alert"),
				"complete": s.cfg.Sound.CompleteTune, "start": s.cfg.Sound.StartTune, "fault": s.cfg.Sound.FaultTune,
				"load": s.cfg.Sound.LoadTune, "unclog": s.cfg.Sound.UnclogTune}, nil
		},
		"k2core_sound":           s.mSound,
		"k2core_unclog_heat":     s.mUnclogHeat,
		"k2core_unclog_jog":      s.mUnclogJog,
		"k2core_unclog_stop":     s.mUnclogStop,
		"k2core_unclog_move":     s.mUnclogMove,
		"k2core_unclog_home":     s.mUnclogHome,
		"k2core_unclog_routine":  s.mUnclogRoutine,
		"k2core_unclog_answer":   s.mUnclogAnswer,
		"k2core_unclog_cancel":   s.mUnclogCancel,
		"k2core_unclog_material": s.mUnclogMaterial,
		"k2core_unclog_unlock":   s.mUnclogUnlock,
	}
	for name, fn := range h {
		if strings.HasPrefix(name, "k2core_unclog_") {
			fn = s.logUnclogCall(name, fn)
		}
		s.mr.Handle(name, fn)
	}
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return moon.Errf(400, "bad arguments: %v", err)
	}
	return nil
}

// ---- print ----

type startArgs struct {
	Filename         string            `json:"filename"`
	SlotMap          map[string]string `json:"slot_map"`
	Skip             []string          `json:"skip"`
	DiscardPowerLoss bool              `json:"discard_power_loss"`
}

// resolveFile turns a Moonraker-relative name into a clean relative name and a full path.
func (s *Service) resolveFile(name string) (string, string, error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "gcodes/")
	if name == "" {
		return "", "", moon.Errf(400, "filename is required")
	}
	clean := path.Clean("/" + name)[1:]
	if clean == "" || strings.HasPrefix(clean, "..") || clean != name {
		return "", "", moon.Errf(400, "bad filename %q", name)
	}
	full := filepath.Join(s.cfg.Paths.Gcodes, filepath.FromSlash(clean))
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() {
		return "", "", moon.Errf(404, "file %s not found", clean)
	}
	return clean, full, nil
}

// plan reads the file and builds the plan. consumeMap takes the stored map when none is given.
func (s *Service) plan(a startArgs, consumeMap bool) (*prep.Plan, *gcodefile.Info, error) {
	for _, st := range a.Skip {
		if !slices.Contains(prep.AllSteps, st) {
			return nil, nil, moon.Errf(400, "unknown step %q", st)
		}
	}
	name, full, err := s.resolveFile(a.Filename)
	if err != nil {
		return nil, nil, err
	}
	info, err := gcodefile.Read(full)
	if err != nil {
		return nil, nil, moon.Errf(500, "read %s: %v", name, err)
	}
	slotMap := map[string]string{}
	if len(a.SlotMap) > 0 {
		slotMap, err = cfs.NormalizeMap(a.SlotMap)
		if err != nil {
			return nil, nil, moon.Errf(400, "slot_map: %v", err)
		}
	} else {
		s.mu.Lock()
		for k, v := range s.pendingMap {
			slotMap[k] = v
		}
		if consumeMap {
			s.pendingMap = map[string]string{}
		}
		s.mu.Unlock()
	}
	sn := s.st.Snapshot()
	pl, plKnown := printer.AsFloat(sn.Get("print_stats", "power_loss"))
	p, err := prep.Build(prep.Input{
		Filename: name, File: info, CFS: cfs.FromSnapshot(sn), SlotMap: slotMap,
		Cfg: s.cfg.Print, Skip: a.Skip, StartCmd: s.startCmd(),
		PowerLoss: pl, PowerLossKnown: plKnown,
	})
	if err != nil {
		return nil, nil, moon.Errf(400, "%v", err)
	}
	return p, info, nil
}

func (s *Service) mPrintCheck(ctx context.Context, raw json.RawMessage) (any, error) {
	var a startArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	p, info, err := s.plan(a, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": !p.Blocked(), "filename": p.Filename, "mode": p.Mode,
		"steps": p.StepNames(), "problems": p.Problems, "file": info, "notes": p.Notes, "load_slot": p.LoadSlot}, nil
}

func (s *Service) mPrintStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var a startArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	return s.StartPrint(a)
}

// mPrintRequest is called by the SDCARD_PRINT_FILE hook macro. There is no caller to answer,
// so a refusal becomes a fault.
func (s *Service) mPrintRequest(ctx context.Context, raw json.RawMessage) (any, error) {
	var a startArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	res, err := s.StartPrint(startArgs{Filename: a.Filename})
	s.reportBlockedStart(a.Filename, res, err)
	return res, err
}

// startPrintFor starts a print for a caller that has no reply channel of its own (the device
// socket, like the hook): a refusal or a blocked start is recorded as fault 9003 so the screen
// says why, and comes back as the error.
func (s *Service) startPrintFor(a startArgs) error {
	res, err := s.StartPrint(a)
	if msg := s.reportBlockedStart(a.Filename, res, err); msg != "" {
		return errors.New(msg)
	}
	return nil
}

// reportBlockedStart records fault 9003 when a start was refused or blocked and returns the
// message, "" when the print started.
func (s *Service) reportBlockedStart(filename string, res any, err error) string {
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if m, ok := res.(map[string]any); ok && m["started"] == false {
		var parts []string
		for _, p := range m["problems"].([]prep.Problem) {
			if p.Severity == "error" {
				parts = append(parts, p.Message)
			}
		}
		msg = strings.Join(parts, " ")
	}
	if msg != "" {
		rec := faults.NewRecord(faults.CodePrepFailed, s.now())
		rec.RawMsg = filename + ": not started. " + msg
		rec.Values = []any{filename}
		s.addFault(rec)
	}
	return msg
}

// StartPrint checks and starts the prep in the background.
func (s *Service) StartPrint(a startArgs) (any, error) {
	s.tryUnjamRS485()
	sn := s.st.Snapshot()
	if sn.KlippyState() != "ready" {
		return nil, moon.Errf(409, "Klipper is not ready (%s)", sn.KlippyState())
	}
	if sn.Active() {
		return nil, moon.Errf(409, "a print is already %s", sn.PrintState())
	}
	if s.busy() {
		return nil, moon.Errf(409, "a print start, load or unload is already running")
	}
	if s.unclog.Busy() {
		return nil, moon.Errf(409, "a heat-and-unclog operation is running: stop it first")
	}
	if sn.PowerLossPending() && !a.DiscardPowerLoss {
		return nil, moon.Errf(409, "a power-loss resume is pending: resume or discard it first (k2core_power_loss), or pass discard_power_loss")
	}
	p, _, err := s.plan(a, true)
	if err != nil {
		return nil, err
	}
	if p.Blocked() {
		s.log.Printf("print %s blocked: %v", p.Filename, p.Problems)
		return map[string]any{"started": false, "filename": p.Filename, "problems": p.Problems}, nil
	}

	s.mu.Lock()
	if s.prepSt.Running {
		s.mu.Unlock()
		return nil, moon.Errf(409, "a print start is already running")
	}
	root := s.root
	if root == nil {
		root = context.Background()
	}
	// The prep runs on the service's root context, never the caller's: Moonraker drops a
	// server.extensions.request after about 60 s, and the reply has gone long before that.
	// Only k2core_print_cancel (with a cause) or k2core shutting down stop it.
	pctx, cancel := context.WithCancelCause(root)
	now := s.now().UTC()
	steps := make([]StepState, 0, len(p.Steps))
	for _, st := range p.Steps {
		steps = append(steps, StepState{Name: st.Name, State: "pending"})
	}
	s.prepSt = PrepStatus{Running: true, Filename: p.Filename, Mode: p.Mode, Stage: "checking", Steps: steps, Started: &now}
	s.prepCancel = cancel
	s.expectFile = p.Filename
	s.mu.Unlock()
	s.emit("prep")
	s.log.Printf("print %s: prep started, mode %s, steps %v", p.Filename, p.Mode, p.StepNames())
	for _, n := range p.Notes {
		s.log.Printf("print %s: %s", p.Filename, n)
	}
	go s.runPrep(pctx, p)
	return map[string]any{"started": true, "filename": p.Filename, "mode": p.Mode,
		"steps": p.StepNames(), "problems": p.Problems, "notes": p.Notes, "load_slot": p.LoadSlot}, nil
}

type prepExec struct{ s *Service }

func (e prepExec) Script(ctx context.Context, g string) error {
	e.s.log.Printf("prep: %s", g)
	if g == "SET_PIN PIN=LED VALUE=1" {
		// The light step fades in instead of jumping, and waits for the fade.
		e.s.Light(1, -1)
		return e.s.light.Wait(ctx)
	}
	return e.s.mr.Script(ctx, g)
}

func (e prepExec) Endpoint(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.s.cfg.Print.EndpointTimeoutS)*time.Second)
	defer cancel()
	e.s.log.Printf("prep: endpoint %s %v", method, params)
	if e.s.uds == nil {
		return nil, errors.New("no Klipper socket configured")
	}
	return e.s.uds.Call(ctx, method, params)
}

var errPrepCancelled = errors.New("cancelled by k2core_print_cancel")

// prepCancelCause says who stopped a prep: k2core_print_cancel, or k2core shutting down
// (the root context ends only on SIGTERM/SIGINT).
func prepCancelCause(ctx context.Context) error {
	cause := context.Cause(ctx)
	if errors.Is(cause, errPrepCancelled) {
		return cause
	}
	return fmt.Errorf("stopped because k2core is shutting down (%v)", cause)
}

func (s *Service) runPrep(ctx context.Context, p *prep.Plan) {
	r := &prep.Runner{
		Exec:        prepExec{s},
		StepTimeout: time.Duration(s.cfg.Print.StepTimeoutS) * time.Second,
		OnStep: func(step, state string) {
			s.mu.Lock()
			for i := range s.prepSt.Steps {
				if s.prepSt.Steps[i].Name == step {
					s.prepSt.Steps[i].State = state
				}
			}
			if state == "running" {
				s.prepSt.Stage = step
				if step == prep.StepStart {
					s.prepSt.Stage = "starting"
				}
			}
			s.mu.Unlock()
			s.emit("prep")
		},
		OnWarn: func(msg string) { s.log.Printf("prep warning: %s", msg) },
	}
	err := r.Run(ctx, p)
	s.mu.Lock()
	s.prepSt.Running = false
	s.prepCancel = nil
	switch {
	case err == nil:
		s.prepSt.Stage = "done"
	case ctx.Err() != nil:
		err = prepCancelCause(ctx)
		s.prepSt.Stage = "aborted"
		s.prepSt.Error = err.Error()
		s.expectFile = ""
	default:
		s.prepSt.Stage = "failed"
		s.prepSt.Error = err.Error()
		s.expectFile = ""
	}
	for i := range s.prepSt.Steps {
		if s.prepSt.Steps[i].State == "pending" && err != nil {
			s.prepSt.Steps[i].State = "skipped"
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.tryUnjamRS485()
		hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		herr := s.gcode(hctx, prep.HeatersOff)
		cancel()
		rec := faults.NewRecord(faults.CodePrepFailed, s.now())
		rec.RawMsg = p.Filename + ": " + err.Error()
		rec.Values = []any{p.Filename}
		rec.Action = "heaters_off"
		if herr != nil {
			rec.RawMsg += " TURN_OFF_HEATERS failed: " + herr.Error()
			rec.Action = "none"
		}
		s.addFault(rec)
		s.log.Printf("print %s: prep stopped: %v", p.Filename, err)
	} else {
		s.log.Printf("print %s: started", p.Filename)
	}
	s.emit("prep")
}

// mPrintCancel stops k2core's print start when one runs, cancels a running or paused print
// (cancelPrint), or resets a finished/cancelled/failed print back to standby via SDCARD_RESET_FILE.
func (s *Service) mPrintCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	s.tryUnjamRS485()
	s.mu.Lock()
	cancel := s.prepCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel(errPrepCancelled)
		return map[string]any{"aborting": true, "what": "prep"}, nil
	}
	sn := s.st.Snapshot()
	if sn.Active() {
		return s.cancelPrint(ctx, sn.PrintState())
	}
	ps := sn.PrintState()
	if ps == "cancelled" || ps == "error" || ps == "complete" {
		rctx, rcancel := context.WithTimeout(ctx, s.callTimeout())
		defer rcancel()
		if sn.AnyHeaterOn() {
			_ = s.gcode(rctx, prep.HeatersOff)
		}
		if err := s.gcode(rctx, "SDCARD_RESET_FILE"); err != nil {
			return nil, moon.Errf(500, "SDCARD_RESET_FILE: %v", err)
		}
		cleared := s.faults.Ack("")
		s.emit("print_cancel")
		return map[string]any{"cancelled": true, "what": "reset", "state": ps, "faults_cleared": cleared}, nil
	}
	return nil, moon.Errf(409, "no print start or print is running (print is %q)", ps)
}

// ---- CFS ----

func (s *Service) mCFSMap(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Map map[string]string `json:"map"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	m, err := cfs.NormalizeMap(a.Map)
	if err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	s.mu.Lock()
	s.pendingMap = m
	s.mu.Unlock()
	return map[string]any{"map": m}, nil
}

type cfsArgs struct {
	Box      *int   `json:"box"`
	Slot     string `json:"slot"`
	Material string `json:"material"`
	Color    string `json:"color"`
	Action   string `json:"action"`
	// ClearError sends BOX_ERROR_CLEAR before a load or unload (the retry after a failure).
	ClearError bool `json:"clear_error"`
}

func (a cfsArgs) slotLetter() (byte, error) {
	sl := strings.ToUpper(strings.TrimSpace(a.Slot))
	if len(sl) != 1 || !strings.Contains("ABCD", sl) {
		return 0, moon.Errf(400, "slot must be A, B, C or D")
	}
	return sl[0], nil
}

func (s *Service) script(ctx context.Context, cmds []string) error {
	for _, c := range cmds {
		cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
		err := s.mr.Script(cctx, c)
		cancel()
		if err != nil {
			return moon.Errf(500, "%s: %v", c, err)
		}
	}
	return nil
}

func (s *Service) mCFSSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var a cfsArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Box == nil {
		return nil, moon.Errf(400, "box must be 0 (rack) or 1..4")
	}
	var letter byte
	if *a.Box > 0 {
		l, err := a.slotLetter()
		if err != nil {
			return nil, err
		}
		letter = l
	}
	cmds, err := s.CFSSet(ctx, *a.Box, letter, a.Material, a.Color, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "sent": cmds}, nil
}

func (s *Service) mCFSAction(ctx context.Context, raw json.RawMessage) (any, error) {
	var a cfsArgs
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	sn := s.st.Snapshot()
	ps := sn.PrintState()
	idle := !sn.Active() && !s.prepRunning()
	var cmds []string
	switch a.Action {
	case "refresh":
		if a.Box == nil || *a.Box < 1 || *a.Box > 4 {
			return nil, moon.Errf(400, "box must be 1..4")
		}
		mask := 15
		if a.Slot != "" {
			l, err := a.slotLetter()
			if err != nil {
				return nil, err
			}
			mask = cfs.SlotMask(l)
		}
		if !idle {
			return nil, moon.Errf(403, "refresh only when idle")
		}
		if !cfsUnitConnected(cfs.FromSnapshot(sn), *a.Box) {
			return nil, moon.Errf(409, "CFS unit %d is not connected", *a.Box)
		}
		cmds = []string{fmt.Sprintf("BOX_INFO_REFRESH ADDR=%d NUM=%d", *a.Box, mask)}
	case "retry":
		if ps != "paused" {
			return nil, moon.Errf(403, "retry only while paused")
		}
		cmds = []string{"BOX_TNN_RETRY_PROCESS"}
	case "clear_error":
		if ps == "printing" || s.prepRunning() {
			return nil, moon.Errf(403, "not while printing")
		}
		cmds = []string{"BOX_ERROR_CLEAR"}
	case "enable", "disable":
		if !idle {
			return nil, moon.Errf(403, "only when idle")
		}
		v := map[string]int{"enable": 1, "disable": 0}[a.Action]
		cmds = []string{fmt.Sprintf("BOX_ENABLE_CFS_PRINT ENABLE=%d", v)}
	case "auto_refill_on", "auto_refill_off":
		if !idle {
			return nil, moon.Errf(403, "only when idle")
		}
		v := map[string]int{"auto_refill_on": 1, "auto_refill_off": 0}[a.Action]
		cmds = []string{fmt.Sprintf("BOX_ENABLE_AUTO_REFILL ENABLE=%d", v)}
	case "load", "unload":
		// no box: a load means the rack, an unload means the CFS (the old shape of the call)
		box := 0
		if a.Action == "unload" {
			box = -1
		}
		if a.Box != nil {
			box = *a.Box
		}
		var letter byte
		if a.Action == "load" && box > 0 {
			l, err := a.slotLetter()
			if err != nil {
				return nil, err
			}
			letter = l
		}
		return s.startCFSOp(a.Action, box, letter, a.ClearError)
	case "cancel":
		if err := s.cancelCFSOp(); err != nil {
			return nil, err
		}
		return map[string]any{"aborting": true}, nil
	default:
		return nil, moon.Errf(400, "unknown action %q", a.Action)
	}
	if err := s.script(ctx, cmds); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "sent": cmds}, nil
}

// ---- faults, power loss, confirms ----

func (s *Service) mFaultList(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Limit int `json:"limit"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	return map[string]any{"active": s.faults.Active(), "history": s.faults.History(a.Limit)}, nil
}

func (s *Service) mFaultClear(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID         string `json:"id"`
		All        bool   `json:"all"`
		ClearMotor bool   `json:"clear_motor"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.ID == "" && !a.All {
		return nil, moon.Errf(400, "id or all is required")
	}
	if a.ClearMotor {
		if s.st.Snapshot().Active() || s.prepRunning() {
			return nil, moon.Errf(403, "motor codes can only be cleared when idle")
		}
		if err := s.script(ctx, []string{"MOTOR_CLEAR_ERR_WARN_CODE NUM=0 DATA=5"}); err != nil {
			return nil, err
		}
	}
	id := a.ID
	if a.All {
		id = ""
	}
	n := s.faults.Ack(id)
	if a.ID != "" && n == 0 {
		return nil, moon.Errf(404, "no active fault %s", a.ID)
	}
	s.emit("fault_cleared")
	return map[string]any{"cleared": n}, nil
}

func (s *Service) mPowerLoss(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Action  string `json:"action"`
		Confirm bool   `json:"confirm"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	sn := s.st.Snapshot()
	switch a.Action {
	case "discard":
		if sn.Active() {
			return nil, moon.Errf(409, "a print is running")
		}
		if s.uds == nil {
			return nil, moon.Errf(500, "no Klipper socket configured")
		}
		cctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.Print.EndpointTimeoutS)*time.Second)
		defer cancel()
		if _, err := s.uds.Call(cctx, "pause_resume/cancel_continue_print", map[string]any{}); err != nil {
			return nil, moon.Errf(500, "%v", err)
		}
		s.emit("power_loss")
		return map[string]any{"ok": true}, nil
	case "resume":
		if !s.cfg.Safety.PowerLossResume {
			return nil, moon.Errf(501, "Power-loss resume is not supported. The print must be restarted.")
		}
		if !a.Confirm {
			return nil, moon.Errf(400, "confirm must be true")
		}
		if sn.Active() || s.prepRunning() {
			return nil, moon.Errf(409, "a print is running")
		}
		if !sn.PowerLossPending() {
			return nil, moon.Errf(409, "no power-loss resume is pending")
		}
		file := sn.Filename()
		if file == "" || strings.ContainsAny(file, "'\"\n") {
			return nil, moon.Errf(409, "the interrupted file name is unknown")
		}
		s.mu.Lock()
		s.expectFile = file
		s.mu.Unlock()
		cmd := fmt.Sprintf("%s FILENAME='%s' ISCONTINUEPRINT=True", s.startCmd(), file)
		if err := s.script(ctx, []string{cmd}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "filename": file}, nil
	}
	return nil, moon.Errf(400, "action must be discard or resume")
}

func (s *Service) mConfirm(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	s.mu.Lock()
	c := s.confirms[a.ID]
	delete(s.confirms, a.ID)
	s.mu.Unlock()
	if c == nil {
		return nil, moon.Errf(404, "no pending confirm %s", a.ID)
	}
	s.emit("confirm")
	if !a.Accept {
		s.log.Printf("confirm %s (%s) declined", c.ID, c.Action)
		return map[string]any{"ok": true, "ran": false}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
	defer cancel()
	if err := c.run(cctx); err != nil {
		return nil, moon.Errf(500, "%s: %v", c.Action, err)
	}
	s.log.Printf("confirm %s (%s) accepted", c.ID, c.Action)
	return map[string]any{"ok": true, "ran": true}, nil
}

func (s *Service) mLight(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		On     *bool    `json:"on"`
		Level  *float64 `json:"level"`
		RampMS *int     `json:"ramp_ms"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	level := 1.0
	switch {
	case a.Level != nil:
		if *a.Level < 0 || *a.Level > 1 {
			return nil, moon.Errf(400, "level must be 0..1")
		}
		level = *a.Level
		if a.On != nil && !*a.On {
			level = 0
		}
	case a.On != nil:
		if !*a.On {
			level = 0
		}
	default:
		return nil, moon.Errf(400, "on or level is required")
	}
	ramp := time.Duration(-1)
	if a.RampMS != nil {
		if *a.RampMS < 0 || *a.RampMS > 10000 {
			return nil, moon.Errf(400, "ramp_ms must be 0..10000")
		}
		ramp = time.Duration(*a.RampMS) * time.Millisecond
	}
	s.Light(level, ramp)
	if ramp < 0 {
		ramp = time.Duration(s.cfg.Light.RampMS) * time.Millisecond
	}
	return map[string]any{"level": level, "ramp_ms": ramp.Milliseconds()}, nil
}

// mSound changes the sound settings and keeps them in core.json: the finish tune (a preset
// name, notes, or "" for the plain beep) and the on/off switches.
func (s *Service) mSound(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		CompleteTune *string  `json:"complete_tune"`
		StartTune    *string  `json:"start_tune"`
		FaultTune    *string  `json:"fault_tune"`
		LoadTune     *string  `json:"load_tune"`
		UnclogTune   *string  `json:"unclog_tune"`
		OnStart      *bool    `json:"on_start"`
		OnLoad       *bool    `json:"on_load"`
		TuneShift    *string  `json:"tune_shift"`
		TuneTempo    *float64 `json:"tune_tempo"`
		TuneVolume   *int     `json:"tune_volume"`
		OnComplete   *bool    `json:"on_complete"`
		OnFault      *bool    `json:"on_fault"`
		Enabled      *bool    `json:"enabled"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	values := map[string]any{}
	if a.TuneVolume != nil {
		if *a.TuneVolume < 1 || *a.TuneVolume > 50 {
			return nil, moon.Errf(400, "tune_volume must be 1..50 (percent duty, 50 loudest)")
		}
		values["tune_volume"] = *a.TuneVolume
	}
	if a.TuneShift != nil {
		t := strings.TrimSpace(*a.TuneShift)
		if t != "" && t != "auto" {
			if _, err := strconv.Atoi(strings.TrimPrefix(t, "+")); err != nil {
				return nil, moon.Errf(400, "tune_shift must be auto or semitones")
			}
		}
		values["tune_shift"] = t
	}
	if a.TuneTempo != nil {
		if *a.TuneTempo < 0.25 || *a.TuneTempo > 4 {
			return nil, moon.Errf(400, "tune_tempo must be 0.25..4")
		}
		values["tune_tempo"] = *a.TuneTempo
	}
	for key, v := range map[string]*string{"complete_tune": a.CompleteTune, "start_tune": a.StartTune, "fault_tune": a.FaultTune, "load_tune": a.LoadTune, "unclog_tune": a.UnclogTune} {
		if v == nil {
			continue
		}
		t := strings.TrimSpace(*v)
		if t != "" {
			if _, err := sysinfo.ParseTune(t); err != nil {
				return nil, moon.Errf(400, "%s: %v", key, err)
			}
		}
		values[key] = t
	}
	if a.OnStart != nil {
		values["on_start"] = *a.OnStart
	}
	if a.OnLoad != nil {
		values["on_load"] = *a.OnLoad
	}
	if a.OnComplete != nil {
		values["on_complete"] = *a.OnComplete
	}
	if a.OnFault != nil {
		values["on_fault"] = *a.OnFault
	}
	if a.Enabled != nil {
		values["enabled"] = *a.Enabled
	}
	if len(values) == 0 {
		return nil, moon.Errf(400, "nothing to change: complete_tune, start_tune, fault_tune, load_tune, unclog_tune, tune_shift, tune_tempo, on_start, on_complete, on_fault or enabled")
	}
	if s.cfg.Path != "" {
		if err := config.Patch(s.cfg.Path, "sound", values); err != nil {
			return nil, moon.Errf(500, "saving core.json: %v", err)
		}
	}
	s.mu.Lock()
	if a.CompleteTune != nil {
		s.cfg.Sound.CompleteTune = values["complete_tune"].(string)
	}
	if a.StartTune != nil {
		s.cfg.Sound.StartTune = values["start_tune"].(string)
	}
	if a.FaultTune != nil {
		s.cfg.Sound.FaultTune = values["fault_tune"].(string)
	}
	if a.OnStart != nil {
		s.cfg.Sound.OnStart = *a.OnStart
	}
	if a.LoadTune != nil {
		s.cfg.Sound.LoadTune = values["load_tune"].(string)
	}
	if a.OnLoad != nil {
		s.cfg.Sound.OnLoad = *a.OnLoad
	}
	if a.UnclogTune != nil {
		s.cfg.Sound.UnclogTune = values["unclog_tune"].(string)
	}
	if a.TuneShift != nil {
		s.cfg.Sound.TuneShift = values["tune_shift"].(string)
	}
	if a.TuneTempo != nil {
		s.cfg.Sound.TuneTempo = *a.TuneTempo
	}
	if a.TuneVolume != nil {
		s.cfg.Sound.TuneVolume = *a.TuneVolume
	}
	if a.OnComplete != nil {
		s.cfg.Sound.OnComplete = *a.OnComplete
	}
	if a.OnFault != nil {
		s.cfg.Sound.OnFault = *a.OnFault
	}
	if a.Enabled != nil {
		s.cfg.Sound.Enabled = *a.Enabled
	}
	snd := s.cfg.Sound
	s.mu.Unlock()
	return map[string]any{"ok": true, "sound": snd}, nil
}

func (s *Service) mBeep(ctx context.Context, raw json.RawMessage) (any, error) {
	a := struct {
		Seconds float64 `json:"seconds"`
		Tune    string  `json:"tune"`   // notes, see sysinfo.ParseTune; "complete" plays the finish jingle
		Shift   *string `json:"shift"`  // this play only: "auto" or semitones, over sound.tune_shift
		Tempo   float64 `json:"tempo"`  // this play only: 1 as written, 1.25 a quarter faster
		Volume  int     `json:"volume"` // this play only: 1..50 percent duty
	}{Seconds: 0.1}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if a.Tune != "" {
		switch a.Tune {
		case "complete":
			a.Tune = s.cfg.Sound.CompleteTune
		case "start":
			a.Tune = s.cfg.Sound.StartTune
		case "fault":
			a.Tune = s.cfg.Sound.FaultTune
		case "load":
			a.Tune = s.cfg.Sound.LoadTune
		case "unclog":
			a.Tune = s.cfg.Sound.UnclogTune
		}
		if _, err := sysinfo.ParseTune(a.Tune); err != nil {
			return nil, moon.Errf(400, "%v", err)
		}
		snd := s.cfg.Sound
		if a.Shift != nil {
			snd.TuneShift = *a.Shift
		}
		if a.Tempo > 0.25 && a.Tempo < 4 {
			snd.TuneTempo = a.Tempo
		}
		if a.Volume >= 1 && a.Volume <= 50 {
			snd.TuneVolume = a.Volume
		}
		tctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if err := sysinfo.PlayTune(tctx, snd, a.Tune); err != nil {
			return nil, moon.Errf(500, "%v", err)
		}
		return map[string]any{"ok": true, "tune": a.Tune, "shift": snd.TuneShift}, nil
	}
	if err := sysinfo.Beep(s.cfg.Sound, s.Exec, a.Seconds); err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	return map[string]any{"ok": true}, nil
}

// ---- Wi-Fi ----

func (s *Service) wifiOn() error {
	if !s.cfg.Wifi.Enabled {
		return moon.Errf(403, "Wi-Fi management is off in core.json")
	}
	return nil
}

func (s *Service) mWifiStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := s.wifiOn(); err != nil {
		return nil, err
	}
	st, err := s.wifi.Status(ctx)
	if err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	return st, nil
}

func (s *Service) mWifiScan(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := s.wifiOn(); err != nil {
		return nil, err
	}
	nets, err := s.wifi.Scan(ctx)
	if err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	return map[string]any{"networks": nets}, nil
}

func (s *Service) mWifiConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := s.wifiOn(); err != nil {
		return nil, err
	}
	var a struct {
		SSID   string `json:"ssid"`
		PSK    string `json:"psk"`
		Hidden bool   `json:"hidden"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	id, err := s.wifi.Connect(ctx, a.SSID, a.PSK, a.Hidden)
	if err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	s.log.Printf("wifi: connecting to %q", a.SSID)
	go func() {
		time.Sleep(5 * time.Second)
		s.refreshWifi(context.Background())
	}()
	return map[string]any{"ok": true, "network_id": id}, nil
}

func (s *Service) mWifiForget(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := s.wifiOn(); err != nil {
		return nil, err
	}
	var a struct {
		SSID string `json:"ssid"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	n, err := s.wifi.Forget(ctx, a.SSID)
	if err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	if n == 0 {
		return nil, moon.Errf(404, "no saved network %q", a.SSID)
	}
	return map[string]any{"removed": n}, nil
}

// ---- system ----

func (s *Service) mSystemInfo(ctx context.Context, raw json.RawMessage) (any, error) {
	in := s.sys.Info()
	var pi struct {
		SoftwareVersion string `json:"software_version"`
	}
	if s.mr.Call(ctx, "printer.info", nil, &pi) == nil {
		in.KlipperVersion = pi.SoftwareVersion
	}
	var si struct {
		MoonrakerVersion string `json:"moonraker_version"`
	}
	if s.mr.Call(ctx, "server.info", nil, &si) == nil {
		in.MoonrakerVersion = si.MoonrakerVersion
	}
	return in, nil
}

func (s *Service) idleForSystem() error {
	if s.st.Snapshot().Active() || s.prepRunning() {
		return moon.Errf(409, "not while printing or paused")
	}
	return nil
}

func (s *Service) mSystemReboot(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Confirm bool `json:"confirm"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if !a.Confirm {
		return nil, moon.Errf(400, "confirm must be true")
	}
	if err := s.idleForSystem(); err != nil {
		return nil, err
	}
	s.log.Printf("reboot requested")
	s.sys.Reboot()
	return map[string]any{"rebooting": true}, nil
}

func (s *Service) mSystemLogs(ctx context.Context, raw json.RawMessage) (any, error) {
	p, n, err := s.sys.CollectLogs(ctx, s.now())
	if err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	return map[string]any{"path": p, "bytes": n}, nil
}

func (s *Service) mSystemUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	if !s.cfg.System.AllowLocalUpdate {
		return nil, moon.Errf(403, "local updates are off in core.json (system.allow_local_update)")
	}
	var a struct {
		Path    string `json:"path"`
		Confirm bool   `json:"confirm"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	if !a.Confirm {
		return nil, moon.Errf(400, "confirm must be true")
	}
	if err := s.idleForSystem(); err != nil {
		return nil, err
	}
	p, err := s.sys.CheckUpdatePath(a.Path)
	if err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	s.log.Printf("local update requested: %s", p)
	if err := s.sys.StartUpdate(p); err != nil {
		return nil, moon.Errf(500, "%v", err)
	}
	return map[string]any{"started": true, "path": p}, nil
}
