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
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
	"github.com/sworrl/k2ctl/os/core/internal/sysinfo"
)

func (s *Service) registerMethods() {
	h := map[string]moon.Handler{
		"k2core_status":        func(context.Context, json.RawMessage) (any, error) { return s.Status(), nil },
		"k2core_print_start":   s.mPrintStart,
		"k2core_print_check":   s.mPrintCheck,
		"k2core_print_cancel":  s.mPrintCancel,
		"k2core_print_request": s.mPrintRequest,
		"k2core_cfs_map":       s.mCFSMap,
		"k2core_cfs_set":       s.mCFSSet,
		"k2core_cfs_action":    s.mCFSAction,
		"k2core_fault_list":    s.mFaultList,
		"k2core_fault_clear":   s.mFaultClear,
		"k2core_power_loss":    s.mPowerLoss,
		"k2core_confirm":       s.mConfirm,
		"k2core_beep":          s.mBeep,
		"k2core_light":         s.mLight,
		"k2core_wifi_status":   s.mWifiStatus,
		"k2core_wifi_scan":     s.mWifiScan,
		"k2core_wifi_connect":  s.mWifiConnect,
		"k2core_wifi_forget":   s.mWifiForget,
		"k2core_system_info":   s.mSystemInfo,
		"k2core_system_reboot": s.mSystemReboot,
		"k2core_system_logs":   s.mSystemLogs,
		"k2core_system_update": s.mSystemUpdate,
		"k2core_config_get":    func(context.Context, json.RawMessage) (any, error) { return s.cfg.Redacted(), nil },
	}
	for name, fn := range h {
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
		"steps": p.StepNames(), "problems": p.Problems, "file": info}, nil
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
		rec.RawMsg = a.Filename + ": not started. " + msg
		rec.Values = []any{a.Filename}
		s.addFault(rec)
	}
	return res, err
}

// StartPrint checks and starts the prep in the background.
func (s *Service) StartPrint(a startArgs) (any, error) {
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
	go s.runPrep(pctx, p)
	return map[string]any{"started": true, "filename": p.Filename, "mode": p.Mode,
		"steps": p.StepNames(), "problems": p.Problems}, nil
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

func (s *Service) mPrintCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	s.mu.Lock()
	cancel := s.prepCancel
	s.mu.Unlock()
	if cancel == nil {
		return nil, moon.Errf(409, "no print start is running")
	}
	cancel(errPrepCancelled)
	return map[string]any{"aborting": true}, nil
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
		box := 0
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
		return s.startCFSOp(a.Action, box, letter)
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

func (s *Service) mBeep(ctx context.Context, raw json.RawMessage) (any, error) {
	a := struct {
		Seconds float64 `json:"seconds"`
	}{Seconds: 0.1}
	if err := decode(raw, &a); err != nil {
		return nil, err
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
