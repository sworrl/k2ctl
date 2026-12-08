// Package core is k2core's main service: it owns the Moonraker agent connection, the printer
// state, the print prep, the safety monitor, the fault store and the agent methods.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/devsock"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/feedwatch"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/light"
	"github.com/sworrl/k2ctl/os/core/internal/materials"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/prep"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
	"github.com/sworrl/k2ctl/os/core/internal/safety"
	"github.com/sworrl/k2ctl/os/core/internal/sysinfo"
	"github.com/sworrl/k2ctl/os/core/internal/unclog"
	"github.com/sworrl/k2ctl/os/core/internal/wifi"
)

const (
	Name       = "k2core"
	ProjectURL = "https://github.com/sworrl/k2ctl"
)

// Klippy calls Klipper API endpoints (klippy.Client in production).
type Klippy interface {
	Call(ctx context.Context, method string, params any) (map[string]any, error)
}

type Service struct {
	cfg       *config.Config
	log       *log.Logger
	version   string
	mr        *moon.Client
	uds       Klippy
	st        *printer.State
	faults    *faults.Store
	mon       *safety.Monitor
	wifi      *wifi.Manager
	sys       *sysinfo.Manager
	devsock   *devsock.Server
	light     *light.Fader
	lightIdle *light.IdleOff
	unclog    *unclog.Engine
	feed      *feedwatch.Engine
	httpc     *http.Client
	// Exec runs helper programs (beep, reboot). Swapped in tests.
	Exec wifi.Runner
	now  func() time.Time

	events chan string
	// Moonraker link watch (watchLink).
	downSince  time.Time
	downLogged time.Time
	tickMu     sync.Mutex

	mu         sync.Mutex
	root       context.Context
	sess       context.Context
	subscribed []string
	hook       bool
	prepSt     PrepStatus
	prepCancel context.CancelCauseFunc
	cfsOp      CFSOp
	cfsCancel  context.CancelFunc
	expectFile string
	jobOwner   string
	jobFile    string
	lastPS     string
	pendingMap map[string]string
	confirms   map[string]*pendingConfirm
	confirmSeq int
	// flexFlagged: CFS bay -> flexible type already reported as fault 9009, so one report
	// per spool, not one per status update.
	flexFlagged map[string]string
	waits       []pauseWait
	recent      map[string]time.Time
	wifiCache   *wifi.Status
	// tuneHook replaces the unclog tune player in tests (guarded by mu).
	tuneHook func(tune string)

	// toolhead and CFS loads (headload.go)
	headSlot       string        // slot k2core last loaded into the toolhead, "" unknown or empty
	headSlotAt     time.Time     // when it was set
	opCapture      *[]string     // Klipper error lines caught while a load or unload runs
	gcodeLines     int64         // notify_gcode_response lines seen since start
	emptyHead      EmptyHead
	cfsVerifyMax   time.Duration // how long a load/unload waits for the toolhead sensor
	cancelling     bool          // CANCEL_PRINT is already in flight in Klipper
	pausedHotendC  float64       // hotend target saved while printing/pausing in case RESUME zeroes it
	pausedBedC     float64       // bed target saved when safety turns heaters off during a pause
	pausedChamberC float64       // chamber target saved when safety turns heaters off during a pause
}

type PrepStatus struct {
	Running  bool        `json:"running"`
	Filename string      `json:"filename"`
	Mode     string      `json:"mode"`
	Stage    string      `json:"stage"`
	Error    string      `json:"error"`
	Steps    []StepState `json:"steps"`
	Started  *time.Time  `json:"started,omitempty"`
}

type StepState struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type pendingConfirm struct {
	ID      string    `json:"id"`
	Action  string    `json:"action"`
	From    string    `json:"from"`
	Expires time.Time `json:"expires"`
	run     func(ctx context.Context) error
}

type pauseWait struct {
	at    time.Time
	rec   faults.Record
	pause bool
}

// New builds the service. uds may be nil (endpoints then fail with an error).
func New(cfg *config.Config, l *log.Logger, version string, uds Klippy) *Service {
	s := &Service{
		cfg: cfg, log: l, version: version, uds: uds,
		st:         printer.New(),
		faults:     faults.NewStore(filepath.Join(cfg.Paths.StateDir, "faults.json"), cfg.Faults.HistoryMax),
		mon:        safety.New(cfg.Safety),
		wifi:       wifi.New(cfg.Wifi),
		sys:        sysinfo.New(cfg, version),
		Exec:       wifi.ExecRunner,
		now:        time.Now,
		events:     make(chan string, 64),
		confirms:   map[string]*pendingConfirm{},
		recent:     map[string]time.Time{},
		prepSt:     PrepStatus{Stage: "idle", Mode: cfg.Print.Mode, Steps: []StepState{}},
		pendingMap: map[string]string{},
	}
	s.mr = moon.New(moon.Options{
		URL: cfg.Moonraker.URL, APIKey: cfg.Moonraker.APIKey, Name: Name, Version: version,
		ProjectURL: ProjectURL, ReconnectMax: time.Duration(cfg.Moonraker.ReconnectMaxS) * time.Second,
		Log: l, OnConnect: s.onConnect, OnNotify: s.onNotify, OnDisconnect: func() {
			s.mu.Lock()
			s.subscribed = nil
			s.mu.Unlock()
		},
	})
	s.httpc = &http.Client{Timeout: 10 * time.Second}
	s.light = &light.Fader{
		Send: s.lightSend, Current: s.lightDuty,
		StepsPerS: cfg.Light.StepsPerS, Gamma: cfg.Light.Gamma, Log: l.Printf,
	}
	s.lightIdle = &light.IdleOff{After: time.Duration(cfg.Light.IdleOffMin) * time.Minute}
	s.unclog = s.newUnclog()
	s.feed = s.newFeedwatch()
	s.registerMethods()
	return s
}

// Wifi and Sys expose the managers so tests can swap their runners.
func (s *Service) Wifi() *wifi.Manager         { return s.wifi }
func (s *Service) Sys() *sysinfo.Manager       { return s.sys }
func (s *Service) Moon() *moon.Client          { return s.mr }
func (s *Service) SetClock(f func() time.Time) { s.now = f }

// Run serves until ctx ends.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	s.root = ctx
	s.mu.Unlock()
	os.MkdirAll(s.cfg.Paths.StateDir, 0o755)
	go s.emitLoop(ctx)
	go s.mr.Run(ctx)
	go s.startupSystem(ctx)
	if s.cfg.DevSock.Enabled {
		s.devsock = devsock.New(s.cfg, devBackend{s}, s.log)
		s.devsock.SetIdentity(s.identity)
		vctx, vcancel := context.WithTimeout(ctx, 3*time.Second)
		s.devsock.SetModelVersion(s.sys.ModelVersion(vctx))
		vcancel()
		if err := s.devsock.Start(ctx); err != nil {
			s.log.Printf("devsock: %v (compat server off)", err)
		}
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	wifiT := time.NewTicker(30 * time.Second)
	defer wifiT.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			s.watchLink(s.now())
			s.Tick()
		case <-poll.C:
			go s.poll(ctx)
		case <-wifiT.C:
			if s.cfg.Wifi.Enabled {
				go s.refreshWifi(ctx)
			}
		}
	}
}

// startupSystem runs the one-time system duties: Wi-Fi supplicant and NTP servers.
func (s *Service) startupSystem(ctx context.Context) {
	if s.cfg.Wifi.Enabled {
		if started, err := s.wifi.EnsureSupplicant(ctx); err != nil {
			s.log.Printf("wifi: %v", err)
		} else if started {
			s.log.Printf("wifi: started wpa_supplicant on %s", s.cfg.Wifi.Iface)
		}
		s.refreshWifi(ctx)
	}
	if changed, err := s.sys.ApplyNTP(ctx); err != nil {
		s.log.Printf("ntp: %v", err)
	} else if changed {
		s.log.Printf("ntp: servers set to %s", strings.Join(s.cfg.NTP.Servers, ", "))
	}
}

func (s *Service) refreshWifi(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, err := s.wifi.Status(cctx)
	if err != nil {
		return
	}
	s.mu.Lock()
	changed := s.wifiCache == nil || s.wifiCache.State != st.State || s.wifiCache.SSID != st.SSID || s.wifiCache.IP != st.IP
	s.wifiCache = &st
	s.mu.Unlock()
	if changed {
		s.emit("wifi")
	}
}

// ---- Moonraker connection ----

func (s *Service) onConnect(ctx context.Context) {
	s.mu.Lock()
	s.sess = ctx
	s.mu.Unlock()
	s.emit("startup")
	s.subscribe(ctx)
}

// subscribe retries until Klipper is ready, then subscribes to the objects k2core uses.
func (s *Service) subscribe(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.trySubscribe(ctx)
		if err == nil {
			return
		}
		s.log.Printf("subscribe: %v", err)
		var info struct {
			KlippyState string `json:"klippy_state"`
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if s.mr.Call(cctx, "server.info", nil, &info) == nil && info.KlippyState != "" {
			s.st.Merge(map[string]any{"webhooks": map[string]any{"state": info.KlippyState}})
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Service) trySubscribe(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
	defer cancel()
	var list struct {
		Objects []string `json:"objects"`
	}
	if err := s.mr.Call(cctx, "printer.objects.list", nil, &list); err != nil {
		return err
	}
	objs := map[string]any{}
	names := []string{}
	for _, o := range printer.Objects {
		if slices.Contains(list.Objects, o) {
			objs[o] = nil
			names = append(names, o)
		}
	}
	var res struct {
		Status map[string]any `json:"status"`
	}
	if err := s.mr.Call(cctx, "printer.objects.subscribe", map[string]any{"objects": objs}, &res); err != nil {
		return err
	}
	s.st.Reset()
	s.st.Merge(res.Status)
	s.mu.Lock()
	s.subscribed = names
	s.hook = slices.Contains(list.Objects, printer.HookObject)
	s.mu.Unlock()
	s.log.Printf("subscribed to %d objects, hook installed: %v", len(names), s.hookInstalled())
	if s.hookInstalled() && !s.mr.RemoteMethods() {
		s.log.Printf("WARNING: the SDCARD_PRINT_FILE hook is installed but this Moonraker has no " +
			"register_remote_method, so every print start will fail in Klipper. Remove [include k2core_hook.cfg].")
	}
	s.emit("klippy")
	return nil
}

// poll re-queries the subscribed objects, in case notifications are missed.
func (s *Service) poll(ctx context.Context) {
	s.mu.Lock()
	names := s.subscribed
	s.mu.Unlock()
	if !s.mr.Connected() {
		s.klippyPoll(ctx)
		return
	}
	if len(names) == 0 {
		return
	}
	objs := map[string]any{}
	for _, n := range names {
		objs[n] = nil
	}
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout())
	defer cancel()
	var res struct {
		Status map[string]any `json:"status"`
	}
	if err := s.mr.Call(cctx, "printer.objects.query", map[string]any{"objects": objs}, &res); err == nil {
		s.st.Merge(res.Status)
	}
}

// klippyPoll reads printer state straight from Klipper's API socket while Moonraker is down,
// so the safety monitor keeps working on fresh data.
func (s *Service) klippyPoll(ctx context.Context) {
	if s.uds == nil {
		return
	}
	objs := map[string]any{}
	for _, n := range printer.Objects {
		objs[n] = nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.uds.Call(cctx, "objects/query", map[string]any{"objects": objs})
	if err != nil {
		s.st.Merge(map[string]any{"webhooks": map[string]any{"state": "unreachable"}})
		s.log.Printf("klippy: objects/query failed: %v", err)
		return
	}
	status, _ := res["status"].(map[string]any)
	clean := map[string]any{}
	for k, v := range status {
		// Objects this printer doesn't have come back empty; leave them out.
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			clean[k] = m
		}
	}
	s.st.Merge(clean)
}

// gcode runs a script through Moonraker, or straight through Klipper's API socket
// (gcode/script) when Moonraker is down. Safety actions use it so they never depend on
// Moonraker.
func (s *Service) gcode(ctx context.Context, script string) error {
	if s.mr.Connected() {
		err := s.mr.Script(ctx, script)
		if err == nil || !errors.Is(err, moon.ErrNotConnected) {
			return err
		}
	}
	if s.uds == nil {
		return errors.New("Moonraker is down and no Klipper socket is configured")
	}
	s.log.Printf("MOONRAKER DOWN: sending %q through %s", script, s.cfg.KlippyUDS)
	_, err := s.uds.Call(ctx, "gcode/script", map[string]any{"script": script})
	return err
}

// printAction pauses or cancels through Moonraker, or with PAUSE / CANCEL_PRINT on the
// Klipper socket when Moonraker is down.
func (s *Service) printAction(ctx context.Context, action string) error {
	if s.mr.Connected() {
		err := s.mr.Call(ctx, "printer.print."+action, nil, nil)
		if err == nil || !errors.Is(err, moon.ErrNotConnected) {
			return err
		}
	}
	return s.gcode(ctx, map[string]string{"pause": "PAUSE", "cancel": "CANCEL_PRINT", "resume": "RESUME"}[action])
}

// watchLink logs loudly once a minute while Moonraker is down. Safety keeps running on the
// Klipper socket meanwhile.
func (s *Service) watchLink(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mr.Connected() {
		if !s.downSince.IsZero() {
			s.log.Printf("moonraker: back after %s", now.Sub(s.downSince).Round(time.Second))
		}
		s.downSince, s.downLogged = time.Time{}, time.Time{}
		return
	}
	if s.downSince.IsZero() {
		s.downSince = now
	}
	if now.Sub(s.downLogged) >= time.Minute {
		s.downLogged = now
		s.log.Printf("MOONRAKER DOWN for %s: k2core can't serve the screen or send events. "+
			"Safety duties keep running on the Klipper socket %s (state polled every 5 s, gcode via gcode/script). "+
			"Klipper fault lines are not seen until Moonraker is back.",
			now.Sub(s.downSince).Round(time.Second), s.cfg.KlippyUDS)
	}
}

func (s *Service) onNotify(method string, params json.RawMessage) {
	switch method {
	case "notify_status_update":
		var p []json.RawMessage
		if json.Unmarshal(params, &p) == nil && len(p) > 0 {
			s.st.MergeJSON(p[0])
		}
	case "notify_gcode_response":
		var p []string
		if json.Unmarshal(params, &p) == nil {
			for _, line := range p {
				s.HandleGcodeLine(line)
			}
		}
	case "notify_klippy_ready":
		s.mu.Lock()
		ctx := s.sess
		s.mu.Unlock()
		if ctx != nil {
			go s.subscribe(ctx)
		}
	case "notify_klippy_shutdown":
		s.st.Merge(map[string]any{"webhooks": map[string]any{"state": "shutdown"}})
	case "notify_klippy_disconnected":
		s.st.Merge(map[string]any{"webhooks": map[string]any{"state": "startup"}})
		s.mu.Lock()
		s.subscribed = nil
		s.mu.Unlock()
	}
}

func (s *Service) callTimeout() time.Duration {
	return time.Duration(s.cfg.Moonraker.CallTimeoutS) * time.Second
}

func (s *Service) hookInstalled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hook
}

// startCmd is the command that really starts a file.
func (s *Service) startCmd() string {
	if s.hookInstalled() {
		return s.cfg.Print.HookMacro
	}
	return "SDCARD_PRINT_FILE"
}

// ---- events ----

func (s *Service) emit(reason string) {
	select {
	case s.events <- reason:
	default:
	}
}

// emitLoop sends k2core:state at most twice a second, coalescing reasons.
func (s *Service) emitLoop(ctx context.Context) {
	for {
		var reason string
		select {
		case <-ctx.Done():
			return
		case reason = <-s.events:
		}
		s.mr.SendEvent("state", map[string]any{"reason": reason, "status": s.Status()})
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Service) addFault(r faults.Record) faults.Record {
	r = s.faults.Add(r)
	s.log.Printf("fault %d %s: %s %s", r.Code, r.Key, r.Message, r.RawMsg)
	if err := s.mr.SendEvent("fault", r); err != nil && err != moon.ErrNotConnected {
		s.log.Printf("send fault event: %v", err)
	}
	if s.cfg.Sound.OnFault {
		go s.playOrBeep(s.cfg.Sound.FaultTune, 0.5)
	}
	return r
}

// HandleGcodeLine looks for a Klipper fault in one gcode output line.
func (s *Service) HandleGcodeLine(line string) {
	s.noteGcodeLine(line)
	raw, ok := faults.ParseLine(line)
	if !ok {
		return
	}
	now := s.now()
	vals, _ := json.Marshal(raw.Values)
	dedupe := fmt.Sprintf("%d|%s", raw.Key, vals)
	s.mu.Lock()
	if t, seen := s.recent[dedupe]; seen && now.Sub(t) < 5*time.Second {
		s.mu.Unlock()
		return
	}
	s.recent[dedupe] = now
	for k, t := range s.recent {
		if now.Sub(t) > time.Minute {
			delete(s.recent, k)
		}
	}
	s.mu.Unlock()

	sn := s.st.Snapshot()
	rec := faults.NewRecord(2000+raw.Key, now)
	rec.RawMsg = raw.Msg
	rec.Values = raw.Values
	rec.Printing = sn.PrintState() == "printing"
	if rec.Printing && rec.Source == "box" {
		rec.Action = "klipper_pauses"
	}
	rec = s.addFault(rec)
	if rec.Printing && rec.Severity == "error" {
		pause := slices.Contains(s.cfg.Faults.PauseIfNotPaused, rec.Key)
		s.mu.Lock()
		s.waits = append(s.waits, pauseWait{at: now.Add(time.Duration(s.cfg.Faults.PauseWaitS) * time.Second), rec: rec, pause: pause})
		s.mu.Unlock()
	}
}

// ---- periodic work ----

// Tick runs the once-a-second checks. Exported for tests.
func (s *Service) Tick() {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	now := s.now()
	sn := s.st.Snapshot()
	s.trackJob(sn)
	s.trackHead(sn)
	busy := s.busy()
	for _, a := range s.mon.Tick(now, sn, busy) {
		s.doSafety(a, sn)
	}
	s.checkPausedHeaters(sn)
	s.checkCFSMaterials(sn)
	s.checkLightIdle(now, sn, busy)
	s.checkUnclog(now, sn)
	s.checkFeed(now, sn)
	s.checkWaits(now, sn)
	s.expireConfirms(now)
}

// checkCFSMaterials raises fault 9009 the moment a CFS bay reports flexible filament
// (materials.go): the K2 CFS cannot feed it, and the first load attempt binds it in the hub.
// Once per spool: the record repeats only after the bay changes to something else and back.
func (s *Service) checkCFSMaterials(sn printer.Snapshot) {
	view := cfs.FromSnapshot(sn)
	if !view.Present {
		return
	}
	if s.flexFlagged == nil {
		s.flexFlagged = map[string]string{}
	}
	still := map[string]bool{}
	for _, u := range view.Units {
		if !u.Connected {
			continue
		}
		for _, sl := range u.Slots {
			if !sl.Loaded || !materials.Flexible(sl.MaterialType) {
				continue
			}
			still[sl.Name] = true
			if s.flexFlagged[sl.Name] == sl.MaterialType {
				continue
			}
			s.flexFlagged[sl.Name] = sl.MaterialType
			rec := faults.NewRecord(faults.CodeFlexInCFS, s.now())
			rec.Message = fmt.Sprintf("CFS bay %s holds %s: the K2 CFS cannot feed flexible filament (it binds in the tubes and hub). Move the spool to the external spool holder.", sl.Name, sl.MaterialType)
			rec.RawMsg = fmt.Sprintf("bay %s material_type %s code %s", sl.Name, sl.MaterialType, sl.MaterialCode)
			rec.Values = []any{u.ID, sl.Slot}
			rec.Printing = sn.PrintState() == "printing"
			s.log.Printf("materials: %s", rec.Message)
			s.addFault(rec)
		}
	}
	for name := range s.flexFlagged {
		if !still[name] {
			delete(s.flexFlagged, name)
		}
	}
}

// checkLightIdle runs the chamber light's idle-off timer on the subscribed status. Idle means
// Klipper ready, print_stats known and not printing or paused, and no k2core prep or CFS load
// running (the prep fades the light on before print_stats says printing).
func (s *Service) checkLightIdle(now time.Time, sn printer.Snapshot, busy bool) {
	ps := sn.PrintState()
	idle := sn.KlippyState() == "ready" && ps != "" && !sn.Active() && !busy
	duty, known := printer.AsFloat(sn.Get("output_pin LED", "value"))
	_, wasRunning := s.lightIdle.Remaining(now)
	fire := s.lightIdle.Update(now, idle, duty, known)
	_, running := s.lightIdle.Remaining(now)
	if fire {
		s.log.Printf("light: on at duty %.3f with no print for %d min (print_stats %s), fading it off",
			duty, s.cfg.Light.IdleOffMin, ps)
		s.Light(0, -1)
	}
	if fire || running != wasRunning {
		s.emit("light")
	}
}

func (s *Service) prepRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepSt.Running
}

func (s *Service) trackJob(sn printer.Snapshot) {
	ps := sn.PrintState()
	s.mu.Lock()
	prev := s.lastPS
	if ps == prev {
		s.mu.Unlock()
		return
	}
	s.lastPS = ps
	observe := false
	emptyCheck := false
	file := sn.Filename()
	if ps == "printing" && prev != "paused" {
		s.jobFile = file
		if s.expectFile != "" && s.expectFile == file {
			s.jobOwner = "k2core"
			s.expectFile = ""
		} else if prev != "" {
			s.jobOwner = "moonraker"
			observe = s.cfg.Print.Observe
			// not started through k2core: no load_slot ran, check the toolhead now
			emptyCheck = true
		} else {
			// k2core started mid-print: owner unknown, don't second-guess the job.
			s.jobOwner = "moonraker"
		}
	}
	if ps == "standby" {
		s.jobOwner = ""
	}
	recheck := ps == "printing" && prev == "paused" && s.emptyHead.Active && !s.cfsOp.Running
	restoreHotend := float64(0)
	if ps == "printing" && prev == "paused" && sn.Num("extruder", "target") == 0 && s.pausedHotendC > 0 {
		restoreHotend = s.pausedHotendC
	}
	if !sn.Active() {
		s.cancelling = false
		s.pausedHotendC = 0
		if s.emptyHead.Active {
			s.log.Printf("empty head: print is %s, the load-and-resume offer for %s is withdrawn", ps, s.emptyHead.Slot)
			s.emptyHead = EmptyHead{}
		}
	}
	s.mu.Unlock()
	if restoreHotend > 0 {
		s.log.Printf("safety: extruder target is 0 C on resume from pause; restoring %.0f C", restoreHotend)
		ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
		_ = s.gcode(ctx, fmt.Sprintf("M104 S%.0f", restoreHotend))
		cancel()
	}
	if emptyCheck && file != "" {
		go s.checkEmptyHead(file, false)
	}
	if recheck {
		go s.checkEmptyHead(file, true)
	}
	if ps != prev && prev != "" {
		s.log.Printf("job: %s -> %s", prev, ps)
	}
	if ps == "complete" && prev == "printing" && s.cfg.Sound.OnComplete {
		go s.playOrBeep(s.cfg.Sound.CompleteTune, 0.3)
	}
	if ps == "printing" && prev != "printing" && prev != "paused" && prev != "" {
		if !slices.Contains(s.cfg.Print.Skip, prep.StepLight) {
			if duty, ok := printer.AsFloat(sn.Get("output_pin LED", "value")); !ok || duty <= 0.05 {
				s.Light(1, -1)
			}
		}
		if s.cfg.Sound.OnStart && s.cfg.Sound.StartTune != "" {
			go s.playOrBeep(s.cfg.Sound.StartTune, 0)
		}
	}
	if observe && file != "" {
		go s.observe(file)
	}
	s.emit("print_state")
}

// playOrBeep plays a tune (a preset name, notes, or "random"), or beeps for beepSeconds
// when there is no tune or it cannot play (beepSeconds 0: silence instead).
func (s *Service) playOrBeep(tune string, beepSeconds float64) {
	if tune != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		picked := sysinfo.Pick(tune)
		if def, ok := sysinfo.Tunes()[strings.ToLower(picked)]; ok {
			s.log.Printf("sound: playing %s (%s)", picked, def.Title)
		} else {
			s.log.Printf("sound: playing %q", tune)
		}
		if err := sysinfo.PlayTune(ctx, s.cfg.Sound, picked); err == nil {
			return
		} else {
			s.log.Printf("sound: tune %q: %v", tune, err)
		}
	}
	if beepSeconds > 0 {
		sysinfo.Beep(s.cfg.Sound, s.Exec, beepSeconds)
	}
}

func (s *Service) doSafety(a safety.Action, sn printer.Snapshot) {
	rec := faults.NewRecord(a.Code, s.now())
	rec.RawMsg = a.Reason
	rec.Printing = sn.PrintState() == "printing"
	switch a.Kind {
	case safety.ActHeatersOff:
		if sn.PrintState() == "paused" {
			s.mu.Lock()
			if b := sn.Num("heater_bed", "target"); b > 0 {
				s.pausedBedC = b
			}
			if c := sn.Num("heater_generic chamber_heater", "target"); c > 0 {
				s.pausedChamberC = c
			}
			s.mu.Unlock()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := s.gcode(ctx, prep.HeatersOff)
		cancel()
		if err != nil {
			s.log.Printf("safety: %s failed: %v", prep.HeatersOff, err)
			rec.RawMsg += " Sending TURN_OFF_HEATERS failed: " + err.Error()
		}
		rec.Action = "heaters_off"
	case safety.ActFault:
		if a.Code == faults.CodeKlippyShutdown || a.Code == faults.CodeRunout {
			rec.Action = "none"
			if a.Code == faults.CodeRunout {
				rec.Action = "klipper_pauses"
			}
		}
		if a.Code == faults.CodePowerLoss {
			s.emit("power_loss")
		}
	}
	s.addFault(rec)
}

// checkPausedHeaters restores the bed and chamber targets saved when safety turned heaters
// off during a long pause once a resume begins (Klipper's RESUME macro reheats the nozzle
// with M109 while still "paused", or transitions straight to "printing", without restoring
// heater_bed).
func (s *Service) checkPausedHeaters(sn printer.Snapshot) {
	ps := sn.PrintState()
	if !sn.Active() {
		s.mu.Lock()
		s.pausedHotendC, s.pausedBedC, s.pausedChamberC = 0, 0, 0
		s.mu.Unlock()
		return
	}
	if ps == "printing" {
		if t := sn.Num("extruder", "target"); t >= 170 {
			s.mu.Lock()
			s.pausedHotendC = t
			s.mu.Unlock()
		}
	} else if ps == "paused" {
		if t := sn.Num("gcode_macro PRINTER_PARAM", "hotend_temp"); t >= 170 {
			s.mu.Lock()
			s.pausedHotendC = t
			s.mu.Unlock()
		}
	}
	resuming := ps == "printing" || (ps == "paused" && sn.Num("extruder", "target") > 0)
	if !resuming {
		return
	}
	s.restorePausedHeaters(sn)
}

func (s *Service) restorePausedHeaters(sn printer.Snapshot) {
	s.mu.Lock()
	bedC, chamberC := s.pausedBedC, s.pausedChamberC
	s.pausedBedC, s.pausedChamberC = 0, 0
	s.mu.Unlock()
	if bedC > 0 && sn.Num("heater_bed", "target") == 0 {
		s.log.Printf("safety: restoring bed target %.0f C on resume after paused heater timeout", bedC)
		ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
		_ = s.gcode(ctx, fmt.Sprintf("M140 S%.0f", bedC))
		cancel()
	}
	if chamberC > 0 && sn.Num("heater_generic chamber_heater", "target") == 0 {
		s.log.Printf("safety: restoring chamber target %.0f C on resume after paused heater timeout", chamberC)
		ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
		_ = s.gcode(ctx, fmt.Sprintf("M141 S%.0f", chamberC))
		cancel()
	}
}

func (s *Service) checkWaits(now time.Time, sn printer.Snapshot) {
	s.mu.Lock()
	var due []pauseWait
	keep := s.waits[:0]
	for _, w := range s.waits {
		if now.Before(w.at) {
			keep = append(keep, w)
		} else {
			due = append(due, w)
		}
	}
	s.waits = keep
	s.mu.Unlock()
	for _, w := range due {
		if sn.PrintState() != "printing" {
			continue
		}
		rec := faults.NewRecord(faults.CodeNotPaused, now)
		rec.RawMsg = fmt.Sprintf("%s (%d) did not pause the print within %d s.", w.rec.Key, w.rec.Code, s.cfg.Faults.PauseWaitS)
		rec.Printing = true
		if w.pause {
			ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
			if err := s.printAction(ctx, "pause"); err != nil {
				rec.RawMsg += " Pause failed: " + err.Error()
			} else {
				rec.Action = "k2core_paused"
			}
			cancel()
		}
		s.addFault(rec)
	}
}

// observe runs the read-only checks on a job another Moonraker client started.
func (s *Service) observe(file string) {
	info, err := gcodefile.Read(filepath.Join(s.cfg.Paths.Gcodes, file))
	if err != nil {
		s.log.Printf("observe %s: %v", file, err)
		return
	}
	view := cfs.FromSnapshot(s.st.Snapshot())
	plan, err := prep.Build(prep.Input{Filename: file, File: info, CFS: view, SlotMap: view.Map, Cfg: s.cfg.Print, Observe: true})
	if err != nil {
		s.log.Printf("observe %s: %v", file, err)
		return
	}
	var msgs []string
	for _, p := range plan.Problems {
		s.log.Printf("observe %s: %s %s: %s", file, p.Severity, p.Step, p.Message)
		if p.Severity == "error" {
			msgs = append(msgs, p.Message)
		}
	}
	if len(msgs) == 0 {
		return
	}
	rec := faults.NewRecord(faults.CodeJobCheck, s.now())
	rec.RawMsg = file + ": " + strings.Join(msgs, " ")
	rec.Printing = true
	rec.Values = []any{file}
	if s.cfg.Print.OnProblem != "warn" {
		ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
		if err := s.printAction(ctx, s.cfg.Print.OnProblem); err != nil {
			rec.RawMsg += " (" + s.cfg.Print.OnProblem + " failed: " + err.Error() + ")"
		} else {
			rec.Action = "k2core_" + map[string]string{"pause": "paused", "cancel": "cancelled"}[s.cfg.Print.OnProblem]
		}
		cancel()
	}
	s.addFault(rec)
	s.emit("job_check")
}

// ---- confirms ----

// Confirm queues an action until the screen accepts it, or runs it now when confirms are off.
func (s *Service) Confirm(action, from string, run func(ctx context.Context) error) error {
	if !s.cfg.DevSock.RequireConfirm {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		return run(ctx)
	}
	s.mu.Lock()
	s.confirmSeq++
	id := fmt.Sprintf("c-%d", s.confirmSeq)
	s.confirms[id] = &pendingConfirm{ID: id, Action: action, From: from, run: run,
		Expires: s.now().Add(time.Duration(s.cfg.DevSock.ConfirmTimeout) * time.Second)}
	s.mu.Unlock()
	s.log.Printf("confirm %s: %s from %s waits for the screen", id, action, from)
	s.emit("confirm")
	return nil
}

func (s *Service) expireConfirms(now time.Time) {
	s.mu.Lock()
	n := 0
	for id, c := range s.confirms {
		if now.After(c.Expires) {
			delete(s.confirms, id)
			n++
		}
	}
	s.mu.Unlock()
	if n > 0 {
		s.emit("confirm")
	}
}

// ---- status ----

// Status is the k2core_status result.
func (s *Service) Status() map[string]any {
	sn := s.st.Snapshot()
	view := cfs.FromSnapshot(sn)
	s.mu.Lock()
	prepCopy := s.prepSt
	cfsOpCopy := s.cfsOp
	cfsOpCopy.Steps = append([]string{}, s.cfsOp.Steps...)
	prepCopy.Steps = append([]StepState{}, s.prepSt.Steps...)
	job := map[string]any{"state": sn.PrintState(), "filename": sn.Filename(), "owner": s.jobOwner}
	confirms := []map[string]any{}
	for _, c := range s.confirms {
		confirms = append(confirms, map[string]any{"id": c.ID, "action": c.Action, "from": c.From, "expires": c.Expires.UTC()})
	}
	var wifiSt any = nil
	if s.wifiCache != nil {
		wifiSt = *s.wifiCache
	}
	hook := s.hook
	remote := s.mr.RemoteMethods()
	cfsOpCopy.Offer = append([]string{}, s.cfsOp.Offer...)
	cfsOpCopy.Lines = append([]string{}, s.cfsOp.Lines...)
	empty := s.emptyHead
	headSlot := s.headSlot
	gcodeLines := s.gcodeLines
	s.mu.Unlock()
	var fil any
	if det, ok := sn.FilamentDetected(); ok {
		fil = det
	}
	slices.SortFunc(confirms, func(a, b map[string]any) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
	return map[string]any{
		"version":        s.version,
		"klippy_state":   sn.KlippyState(),
		"hook_installed": hook,
		"hook_usable":    hook && remote,
		"moonraker": map[string]any{
			"connected":      s.mr.Connected(),
			"remote_methods": remote,
			// notify_gcode_response lines k2core received; 0 for long means Moonraker does
			// not send them to agents (QUESTIONS.md k2core 1) and only server.gcode_store is used
			"gcode_responses": gcodeLines,
		},
		// toolhead sensor (filament_detected; "enabled" reads false with the CFS on) and the
		// slot k2core loaded into it, "" when it does not know
		"toolhead": map[string]any{
			"filament":       fil,
			"sensor_enabled": sn.Get("filament_switch_sensor filament_sensor", "enabled"),
			"slot":           headSlot,
		},
		"empty_head": empty,
		"job":        job,
		"prep":       prepCopy,
		"cfs_op":     cfsOpCopy,
		"cfs":        view,
		"chamber": map[string]any{
			"temp_c":       sn.Num("temperature_sensor chamber_temp", "temperature"),
			"target_c":     sn.Num("heater_generic chamber_heater", "target"),
			"fan_target_c": sn.Num("temperature_fan chamber_fan", "target"),
		},
		"faults": s.faults.Active(),
		"power_loss": map[string]any{
			"pending": sn.PowerLossPending(), "filename": sn.Filename(),
			"resume_supported": s.cfg.Safety.PowerLossResume,
		},
		"light":    s.lightStatus(sn),
		"unclog":   s.unclogStatus(sn),
		"confirms": confirms,
		"wifi":     wifiSt,
		"system":   s.sys.Short(),
		// feed watchdog (feedwatch.go)
		"feedwatch": s.feed.Status(s.now()),
	}
}

// lightStatus is k2core_status.light: the pin's reported value (nil until reported) and the
// seconds left on the idle-off timer (nil when no timer runs).
func (s *Service) lightStatus(sn printer.Snapshot) map[string]any {
	var value, left any
	if v, ok := printer.AsFloat(sn.Get("output_pin LED", "value")); ok {
		value = v
	}
	if d, ok := s.lightIdle.Remaining(s.now()); ok {
		left = int64(d.Round(time.Second) / time.Second)
	}
	return map[string]any{"value": value, "idle_off_min": s.cfg.Light.IdleOffMin, "idle_off_s": left}
}

func (s *Service) identity() (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sn, err1 := s.Exec(ctx, "get_sn_mac.sh", "sn")
	mac, err2 := s.Exec(ctx, "get_sn_mac.sh", "mac")
	if err1 != nil || err2 != nil {
		return "", ""
	}
	return strings.TrimSpace(sn), strings.TrimSpace(mac)
}

// lightDuty reads the light pin's present duty: a fresh query when Moonraker is up, else the
// last known value.
func (s *Service) lightDuty(ctx context.Context) (float64, error) {
	if s.mr.Connected() {
		var res struct {
			Status map[string]map[string]any `json:"status"`
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err := s.mr.Call(cctx, "printer.objects.query", map[string]any{"objects": map[string]any{"output_pin LED": []string{"value"}}}, &res)
		if err == nil {
			// Only a value that is really there; a missing field is not 0.
			if v, ok := printer.AsFloat(res.Status["output_pin LED"]["value"]); ok {
				return v, nil
			}
		}
	}
	// Fall back to the subscription only if it has actually reported a value.
	if v, ok := printer.AsFloat(s.st.Snapshot().Get("output_pin LED", "value")); ok {
		return v, nil
	}
	return 0, errors.New("light pin value unknown")
}

// Light fades the chamber light to level (0..1) over ramp; ramp < 0 means the configured
// default. Returns at once.
func (s *Service) Light(level float64, ramp time.Duration) {
	if ramp < 0 {
		ramp = time.Duration(s.cfg.Light.RampMS) * time.Millisecond
	}
	s.light.Set(level, ramp)
}

// devBackend adapts the service to devsock.Backend.
type devBackend struct{ s *Service }

func (d devBackend) Snapshot() printer.Snapshot {
	sn := d.s.st.Snapshot()
	d.s.mu.Lock()
	prep := d.s.prepSt
	now := d.s.now()
	d.s.mu.Unlock()
	if prep.Running {
		elapsed := 0.0
		if prep.Started != nil {
			if dt := now.Sub(*prep.Started).Seconds(); dt > 0 {
				elapsed = dt
			}
		}
		sn["k2core_prep"] = map[string]any{
			"running":  true,
			"filename": prep.Filename,
			"stage":    prep.Stage,
			"elapsed":  elapsed,
		}
	}
	if active := d.s.faults.Active(); len(active) > 0 {
		f := active[len(active)-1]
		key := f.Code
		if f.Code >= 2000 && f.Code < 9000 {
			key = f.Code - 2000
		}
		msg := f.Message
		if f.RawMsg != "" && !strings.Contains(msg, f.RawMsg) {
			msg = msg + " (" + f.RawMsg + ")"
		}
		sn["k2core_fault"] = map[string]any{
			"errcode": f.Code,
			"key":     key,
			"value":   msg,
		}
	}
	return sn
}
func (d devBackend) Script(ctx context.Context, g string) error {
	return d.s.mr.Script(ctx, g)
}
func (d devBackend) Moonraker(ctx context.Context, m string, p any, out any) error {
	if m == "printer.print.cancel" {
		_, err := d.s.mPrintCancel(ctx, nil)
		return err
	}
	if m == "printer.print.resume" {
		d.s.restorePausedHeaters(d.s.st.Snapshot())
	}
	return d.s.mr.Call(ctx, m, p, out)
}
func (d devBackend) ModifyMaterial(ctx context.Context, box int, slot byte, material, color string) error {
	_, err := d.s.CFSSet(ctx, box, slot, material, color, true)
	return err
}
func (d devBackend) CFSAction(ctx context.Context, box int, slot byte, action string) error {
	switch action {
	case "load", "unload":
		_, err := d.s.startCFSOp(action, box, slot, false)
		return err
	case "refresh":
		s := ""
		if slot != 0 {
			s = string(slot)
		}
		raw, _ := json.Marshal(cfsArgs{Box: &box, Slot: s, Action: "refresh"})
		_, err := d.s.mCFSAction(ctx, raw)
		return err
	default:
		return fmt.Errorf("unsupported CFS action %q", action)
	}
}
func (d devBackend) Light(level float64, ramp time.Duration) { d.s.Light(level, ramp) }
func (d devBackend) Confirm(action, from string, run func(ctx context.Context) error) error {
	return d.s.Confirm(action, from, run)
}
func (d devBackend) StartPrint(ctx context.Context, filename string, slotMap map[string]string, from string) error {
	d.s.log.Printf("print %s requested by %s", filename, from)
	return d.s.startPrintFor(startArgs{Filename: filename, SlotMap: slotMap})
}
