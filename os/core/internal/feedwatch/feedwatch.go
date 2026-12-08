// Package feedwatch is k2core's feed watchdog (STATUS.md change request "feed watchdog,
// 2026-10-17"): every few seconds it compares the commanded extrusion with every available
// measurement, weights each detector by how reliable it is, fuses the evidence and says when
// to warn and when to act.
//
// The engine has no I/O of its own except the reliability file. k2core feeds it one Sample a
// second from the subscribed Klipper status (Observe), evidence posted by outside sensors and
// k2eye (Evidence) and the owner's false-alarm feedback (Feedback); Observe returns what to do.
//
// Detectors (evidence e in -1..+1, +1 = feed stopped, confidence c in 0..1):
//
//	D1 cfs_wheel     box.T<n>.measuring_wheel change vs commanded mm, scale learned per print
//	D2 external      posted cumulative counters (ESP32 motion sensors), own calibration
//	D3 heater        extruder.power vs commanded volumetric flow, fitted per print with lag
//	D4 strain_gauge  prtouch_v3.pres_data, placeholder: logs whether it ever changes, no evidence
//	D5 camera        posted verdicts (k2eye), valid for camera_valid_s
//	D6 toolhead      toolhead filament sensor: absent while printing is definite
package feedwatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// Detector names, in D1..D6 order.
const (
	DCFSWheel    = "cfs_wheel"
	DExternal    = "external"
	DHeater      = "heater"
	DStrainGauge = "strain_gauge"
	DCamera      = "camera"
	DToolhead    = "toolhead"
)

var detectorOrder = []string{DCFSWheel, DExternal, DHeater, DStrainGauge, DCamera, DToolhead}

var detectorID = map[string]string{DCFSWheel: "D1", DExternal: "D2", DHeater: "D3", DStrainGauge: "D4", DCamera: "D5", DToolhead: "D6"}

// States.
const (
	StateOK    = "ok"
	StateWarn  = "warn"
	StateActed = "acted"
)

// heaterHistory is how much sample history the heater fit and window use.
const heaterHistory = 20 * time.Minute

// FanNames are the fan covariates of the heater fit, keys of Sample.Fans: output_pin fan0..2
// value (part, case, auxiliary), heater_fan hotend_fan speed, temperature_fan chamber_fan speed.
var FanNames = [...]string{"fan0", "fan1", "fan2", "hotend_fan", "chamber_fan"}

// historyKeep is how long window scores stay in the status.
const historyKeep = 10 * time.Minute

// Sample is the printer status at one moment (one a second from k2core's tick).
type Sample struct {
	T time.Time
	// State is print_stats.state; Prep is true while k2core's own print prep runs.
	State string
	Prep  bool
	// FilamentUsed is print_stats.filament_used (mm, cumulative, commanded).
	FilamentUsed float64
	HasUsed      bool
	// Velocity is motion_report.live_extruder_velocity (mm/s, commanded).
	Velocity    float64
	HasVelocity bool
	// Power is extruder.power (0..1 heater duty).
	Power    float64
	HasPower bool
	// BoxEnable is box.enable (CFS printing on); Wheels the numeric box.T<n>.measuring_wheel.
	BoxEnable bool
	Wheels    map[int]float64
	// Filament is the toolhead filament sensor (filament_switch_sensor filament_sensor).
	Filament    bool
	HasFilament bool
	// Pres is prtouch_v3.pres_data.
	Pres    []float64
	HasPres bool
	// Fans are the fan covariates (FanNames, 0..1); FanFeedback is fan_feedback (RPMs),
	// logged only.
	Fans        map[string]float64
	FanFeedback map[string]any
}

// Evidence is one post to the evidence method (k2core_feed_evidence).
type Evidence struct {
	Source     string   `json:"source"`
	Kind       string   `json:"kind"`
	MM         *float64 `json:"mm"`
	Runout     *bool    `json:"runout"`
	Verdict    string   `json:"verdict"`
	Confidence *float64 `json:"confidence"`
	TS         *float64 `json:"ts"`
}

// Result is what Observe asks k2core to do.
type Result struct {
	// Changed: the state changed (k2core sends k2core:state with reason "feed").
	Changed  bool
	From, To string
	// Warn: raise the warning (log, fault entry, fault tune). Act: do the configured action.
	Warn  bool
	Act   bool
	Alarm Alarm
}

// Alarm is one warning episode; an act in the same episode updates it.
type Alarm struct {
	ID           int        `json:"id"`
	Kind         string     `json:"kind"` // warn or act
	At           time.Time  `json:"at"`
	ActedAt      *time.Time `json:"acted_at,omitempty"`
	Score        float64    `json:"score"`
	Contributors []string   `json:"contributors"`
	Detail       string     `json:"detail"`
	// Mark is "", "false_alarm" or "real" (owner feedback).
	Mark string `json:"mark"`
}

// Out is one detector's opinion on one window.
type Out struct {
	Available  bool    `json:"available"`
	Calibrated bool    `json:"calibrated"`
	E          float64 `json:"e"`
	C          float64 `json:"c"`
	Note       string  `json:"note,omitempty"`
}

// counts is the persisted reliability record of one detector.
type counts struct {
	Hits        int `json:"hits"`
	FalseAlarms int `json:"false_alarms"`
}

type relFile struct {
	Detectors map[string]counts `json:"detectors"`
	Updated   time.Time         `json:"updated"`
}

// scaleCal learns measured units per commanded mm (with sign) from windows with enough flow.
type scaleCal struct {
	ratios     []float64
	scale      float64
	calibrated bool
}

func (c *scaleCal) reset() { *c = scaleCal{} }

// learn adds one ratio; calibrated once need ratios agree (same sign, each within 2x of the
// median). Disagreeing ratios drop the oldest and keep collecting.
func (c *scaleCal) learn(r float64, need int) {
	if c.calibrated || r == 0 || math.IsNaN(r) || math.IsInf(r, 0) {
		return
	}
	c.ratios = append(c.ratios, r)
	if len(c.ratios) > need {
		c.ratios = c.ratios[len(c.ratios)-need:]
	}
	if len(c.ratios) < need {
		return
	}
	s := append([]float64{}, c.ratios...)
	sort.Float64s(s)
	med := s[len(s)/2]
	for _, x := range s {
		q := x / med
		if q < 0.5 || q > 2 {
			c.ratios = c.ratios[1:]
			return
		}
	}
	c.scale, c.calibrated = med, true
}

// refine follows slow drift once calibrated, only from windows that look like normal feeding.
func (c *scaleCal) refine(r float64) {
	if !c.calibrated || c.scale == 0 {
		return
	}
	if n := r / c.scale; n >= 0.7 && n <= 1.4 {
		c.scale = 0.9*c.scale + 0.1*r
	}
}

// ratioEvidence maps a normalised measured/commanded ratio to evidence: under 0.3 strong stop
// evidence (+1), 0.7 and over feeding fine (-1), linear between.
func ratioEvidence(n float64) float64 {
	switch {
	case n <= 0.3:
		return 1
	case n >= 0.7:
		return -1
	}
	return 1 - 2*(n-0.3)/0.4
}

type point struct {
	t  time.Time
	mm float64
}

type source struct {
	Name     string
	Kind     string
	pts      []point
	last     time.Time
	runout   bool
	verdict  string
	conf     float64
	ts       float64
	cal      scaleCal
	lastOut  Out
	accepted int
}

type heaterFit struct {
	ok      bool
	a, b    float64
	sigma   float64
	lagS    int
	corr    float64
	samples int
	at      time.Time
	fanIdx  []int
	fanCoef []float64
	// sigmaW is the noise of a heater-window mean of the residuals.
	sigmaW float64
}

// fitMinSamples is the least fit history (one a second) for the heater detector.
const fitMinSamples = 600

type windowScore struct {
	T         time.Time `json:"t"`
	Raw       float64   `json:"raw"`
	Score     float64   `json:"score"`
	Commanded float64   `json:"commanded_mm"`
	Skipped   string    `json:"skipped,omitempty"`
}

// Engine is the watchdog. Safe for concurrent use.
type Engine struct {
	cfg  config.FeedwatchConfig
	path string
	log  func(string, ...any)

	mu sync.Mutex

	// print tracking
	lastState    string
	printStart   time.Time
	usedAtStart  float64
	firstExtrude time.Time
	samples      []Sample
	lastEval     time.Time

	// detectors
	wheel      map[int]*scaleCal
	activeUnit int
	sources    map[string]*source
	fit        heaterFit
	presPrev   []float64
	presChange int
	presFirst  time.Time
	outs       map[string]Out

	// fusion
	raw       float64
	smoothed  float64
	aboveWarn int
	aboveAct  int
	belowWarn int
	lowAgree  int
	state     string
	history   []windowScore
	alarms    []Alarm
	alarmSeq  int

	rel map[string]counts

	// fan_feedback (fan RPMs), logged and shown, no detector
	fanFB     map[string]any
	fanLogged time.Time
}

// New builds an engine. path is the reliability file (state_dir/feedwatch.json); "" keeps the
// counts in memory only.
func New(cfg config.FeedwatchConfig, path string, logf func(string, ...any)) *Engine {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	e := &Engine{cfg: cfg, path: path, log: logf, state: StateOK,
		wheel: map[int]*scaleCal{}, sources: map[string]*source{}, outs: map[string]Out{}, rel: map[string]counts{}}
	e.loadRel()
	return e
}

func (e *Engine) loadRel() {
	if e.path == "" {
		return
	}
	b, err := os.ReadFile(e.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			e.log("feedwatch: read %s: %v", e.path, err)
		}
		return
	}
	var f relFile
	if err := json.Unmarshal(b, &f); err != nil {
		e.log("feedwatch: %s: %v (starting with no reliability history)", e.path, err)
		return
	}
	for k, v := range f.Detectors {
		if v.Hits >= 0 && v.FalseAlarms >= 0 {
			e.rel[k] = v
		}
	}
}

func (e *Engine) saveRelLocked() error {
	if e.path == "" {
		return nil
	}
	f := relFile{Detectors: e.rel, Updated: time.Now().UTC()}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.path), 0o755); err != nil {
		return err
	}
	tmp := e.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, e.path)
}

// det returns a detector's config.
func (e *Engine) det(name string) config.FeedDetector {
	d := e.cfg.Detectors
	switch name {
	case DCFSWheel:
		return d.CFSWheel
	case DExternal:
		return d.External
	case DHeater:
		return d.Heater
	case DStrainGauge:
		return d.StrainGauge
	case DCamera:
		return d.Camera
	case DToolhead:
		return d.Toolhead
	}
	return config.FeedDetector{}
}

// Factor is the reliability scale (hits+1)/(hits+false+2), normalised so that no history is
// 1x (the raw formula is 0.5 with no history), within 0.25x..1.5x.
func Factor(hits, falseAlarms int) float64 {
	f := 2 * float64(hits+1) / float64(hits+falseAlarms+2)
	return math.Max(0.25, math.Min(1.5, f))
}

func (e *Engine) learnedLocked(name string) float64 {
	c := e.rel[name]
	return e.det(name).Weight * Factor(c.Hits, c.FalseAlarms)
}

// LearnedWeight is a detector's base weight times its reliability factor.
func (e *Engine) LearnedWeight(name string) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.learnedLocked(name)
}

// ---- evidence ----

// Evidence takes one post from an outside sensor or k2eye. now is the receive time; windows
// use it rather than the sender's ts (the sender's clock may be off).
func (e *Engine) Evidence(ev Evidence, now time.Time) error {
	name := strings.TrimSpace(ev.Source)
	if name == "" || len(name) > 64 {
		return errors.New("source must be 1..64 characters")
	}
	kind := strings.TrimSpace(ev.Kind)
	if kind == "" {
		if ev.MM != nil {
			kind = "counter"
		} else if ev.Verdict != "" {
			kind = "verdict"
		}
	}
	conf := 1.0
	if ev.Confidence != nil {
		conf = *ev.Confidence
		if conf < 0 || conf > 1 || math.IsNaN(conf) {
			return errors.New("confidence must be 0..1")
		}
	}
	switch kind {
	case "counter":
		if ev.MM == nil && ev.Runout == nil {
			return errors.New("a counter needs mm (cumulative measured mm) or runout")
		}
		if ev.MM != nil && (math.IsNaN(*ev.MM) || math.IsInf(*ev.MM, 0)) {
			return errors.New("mm must be a number")
		}
	case "verdict":
		switch ev.Verdict {
		case "feeding", "not_feeding", "unknown":
		default:
			return errors.New(`verdict must be "feeding", "not_feeding" or "unknown"`)
		}
		if ev.Confidence == nil {
			conf = 0.5
		}
	default:
		return errors.New(`kind must be "counter" or "verdict"`)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	src := e.sources[name]
	if src == nil {
		if len(e.sources) >= 32 {
			return errors.New("too many evidence sources (32)")
		}
		src = &source{Name: name, Kind: kind}
		e.sources[name] = src
		e.log("feedwatch: new evidence source %s (%s)", name, kind)
	}
	if src.Kind != kind {
		return fmt.Errorf("source %s posts %s, not %s", name, src.Kind, kind)
	}
	src.last = now
	src.accepted++
	if ev.TS != nil {
		src.ts = *ev.TS
	}
	if ev.Runout != nil {
		if *ev.Runout && !src.runout {
			e.log("feedwatch: %s reports runout", name)
		}
		src.runout = *ev.Runout
	}
	if kind == "counter" && ev.MM != nil {
		src.pts = append(src.pts, point{now, *ev.MM})
		e.trimSourceLocked(src, now)
	}
	if kind == "verdict" {
		src.verdict, src.conf = ev.Verdict, conf
	}
	return nil
}

func (e *Engine) trimSourceLocked(src *source, now time.Time) {
	keep := time.Duration(e.cfg.WindowS+e.cfg.ExternalStaleS+30) * time.Second
	i := 0
	for i < len(src.pts)-1 && now.Sub(src.pts[i].t) > keep {
		i++
	}
	if i > 0 {
		src.pts = append([]point{}, src.pts[i:]...)
	}
}

// valueAt interpolates a counter at t. ok is false when the points do not cover t.
func valueAt(pts []point, t time.Time, tol time.Duration) (float64, bool) {
	if len(pts) == 0 {
		return 0, false
	}
	if t.Before(pts[0].t) {
		if pts[0].t.Sub(t) <= tol {
			return pts[0].mm, true
		}
		return 0, false
	}
	for i := len(pts) - 1; i >= 0; i-- {
		if !pts[i].t.After(t) {
			if i == len(pts)-1 {
				if t.Sub(pts[i].t) <= tol {
					return pts[i].mm, true
				}
				return 0, false
			}
			a, b := pts[i], pts[i+1]
			span := b.t.Sub(a.t).Seconds()
			if span <= 0 {
				return b.mm, true
			}
			f := t.Sub(a.t).Seconds() / span
			return a.mm + f*(b.mm-a.mm), true
		}
	}
	return 0, false
}

// ---- feedback ----

// Feedback marks the last alarm (id 0) or alarm id as "false_alarm" or "real" and updates
// the reliability counts of the detectors that raised it. Marking again changes the mark.
func (e *Engine) Feedback(verdict string, id int) (Alarm, error) {
	if verdict != "false_alarm" && verdict != "real" {
		return Alarm{}, errors.New(`verdict must be "false_alarm" or "real"`)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.alarms) == 0 {
		return Alarm{}, errors.New("no warning or pause to mark")
	}
	idx := len(e.alarms) - 1
	if id != 0 {
		idx = slices.IndexFunc(e.alarms, func(a Alarm) bool { return a.ID == id })
		if idx < 0 {
			return Alarm{}, fmt.Errorf("no alarm %d (the last %d are kept)", id, len(e.alarms))
		}
	}
	a := &e.alarms[idx]
	if a.Mark == verdict {
		return *a, nil
	}
	for _, d := range a.Contributors {
		c := e.rel[d]
		switch a.Mark {
		case "real":
			c.Hits = max(0, c.Hits-1)
		case "false_alarm":
			c.FalseAlarms = max(0, c.FalseAlarms-1)
		}
		if verdict == "real" {
			c.Hits++
		} else {
			c.FalseAlarms++
		}
		e.rel[d] = c
	}
	a.Mark = verdict
	e.log("feedwatch: alarm %d marked %s (detectors %s)", a.ID, verdict, strings.Join(a.Contributors, ", "))
	if err := e.saveRelLocked(); err != nil {
		e.log("feedwatch: save %s: %v", e.path, err)
		return *a, fmt.Errorf("marked, but saving failed: %v", err)
	}
	return *a, nil
}

// ---- observe ----

// Observe takes one sample, and every eval_s evaluates a window.
func (e *Engine) Observe(s Sample) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	var res Result
	from := e.state
	e.trackPrint(s)
	if s.FanFeedback != nil {
		e.fanFB = s.FanFeedback
		if s.State == "printing" && s.T.Sub(e.fanLogged) >= 5*time.Minute {
			e.fanLogged = s.T
			e.log("feedwatch: fan_feedback %v, fans %v", fmtAny(s.FanFeedback), fmtAny(s.Fans))
		}
	}
	if e.cfg.Enable && s.State == "printing" {
		e.samples = append(e.samples, s)
		keep := max(heaterHistory, time.Duration(e.cfg.WindowS)*time.Second) + 10*time.Second
		i := 0
		for i < len(e.samples) && s.T.Sub(e.samples[i].T) > keep {
			i++
		}
		if i > 0 {
			e.samples = append([]Sample{}, e.samples[i:]...)
		}
		e.trackPres(s)
		if e.lastEval.IsZero() || s.T.Sub(e.lastEval) >= time.Duration(e.cfg.EvalS)*time.Second {
			e.lastEval = s.T
			res = e.evaluate(s)
		}
	}
	if e.state != from {
		res.Changed, res.From, res.To = true, from, e.state
		e.log("feedwatch: %s -> %s (score %.2f)", from, e.state, e.smoothed)
	}
	return res
}

// trackPrint resets per-print state on a new print, refills the window on resume, and
// returns to ok when the print ends.
func (e *Engine) trackPrint(s Sample) {
	prev := e.lastState
	e.lastState = s.State
	if s.State == "printing" {
		if prev != "printing" && prev != "paused" {
			e.newPrint(s)
		} else if prev == "paused" {
			// Resumed: the owner looked at it. Start the window afresh, keep calibrations.
			e.samples = nil
			e.resetFusion()
			e.state = StateOK
			e.firstExtrude = time.Time{}
			e.usedAtStart = s.FilamentUsed
		}
		if e.firstExtrude.IsZero() && s.HasUsed && s.FilamentUsed > e.usedAtStart+0.1 {
			e.firstExtrude = s.T
		}
		return
	}
	if prev == "printing" || prev == "paused" {
		if s.State != "paused" {
			e.endPrint()
		}
	}
	if s.State != "paused" && s.State != "printing" {
		e.state = StateOK
	}
}

func (e *Engine) newPrint(s Sample) {
	e.printStart = s.T
	e.usedAtStart = s.FilamentUsed
	e.firstExtrude = time.Time{}
	e.samples = nil
	e.lastEval = time.Time{}
	e.wheel = map[int]*scaleCal{}
	e.activeUnit = 0
	for _, src := range e.sources {
		src.cal.reset()
	}
	e.fit = heaterFit{}
	e.presPrev, e.presChange, e.presFirst = nil, 0, time.Time{}
	e.fanLogged = time.Time{}
	e.outs = map[string]Out{}
	e.history = nil
	e.resetFusion()
	e.state = StateOK
}

func (e *Engine) resetFusion() {
	e.raw, e.smoothed = 0, 0
	e.aboveWarn, e.aboveAct, e.belowWarn, e.lowAgree = 0, 0, 0, 0
}

func (e *Engine) endPrint() {
	if e.det(DStrainGauge).Enable || e.presPrev != nil {
		if e.presChange > 0 {
			e.log("feedwatch: strain gauge: prtouch_v3.pres_data changed %d times during the print (first at %s)",
				e.presChange, e.presFirst.UTC().Format(time.RFC3339))
		} else if e.presPrev != nil {
			e.log("feedwatch: strain gauge: prtouch_v3.pres_data never changed during the print")
		}
	}
}

// trackPres is D4: count changes of pres_data during a print.
func (e *Engine) trackPres(s Sample) {
	if !s.HasPres {
		return
	}
	if e.presPrev != nil && !slices.Equal(e.presPrev, s.Pres) {
		e.presChange++
		if e.presFirst.IsZero() {
			e.presFirst = s.T
			e.log("feedwatch: strain gauge: prtouch_v3.pres_data changed during a print: %v", s.Pres)
		}
	}
	e.presPrev = append([]float64{}, s.Pres...)
}

// sampleAt is the latest sample at or before t.
func (e *Engine) sampleAt(t time.Time) (Sample, bool) {
	for i := len(e.samples) - 1; i >= 0; i-- {
		if !e.samples[i].T.After(t) {
			return e.samples[i], true
		}
	}
	return Sample{}, false
}

// commanded is the commanded mm between two samples: filament_used, or the positive part of
// the extruder velocity integrated when filament_used is missing.
func (e *Engine) commanded(a, b Sample) float64 {
	if a.HasUsed && b.HasUsed {
		return b.FilamentUsed - a.FilamentUsed
	}
	sum := 0.0
	var prev *Sample
	for i := range e.samples {
		sm := &e.samples[i]
		if sm.T.Before(a.T) || sm.T.After(b.T) {
			continue
		}
		if prev != nil && sm.HasVelocity && sm.Velocity > 0 {
			sum += sm.Velocity * sm.T.Sub(prev.T).Seconds()
		}
		prev = sm
	}
	return sum
}

func (e *Engine) skip(now time.Time, why string, cmd float64) Result {
	e.history = append(e.history, windowScore{T: now, Raw: e.raw, Score: e.smoothed, Commanded: round(cmd, 2), Skipped: why})
	e.trimHistory(now)
	return Result{}
}

func (e *Engine) trimHistory(now time.Time) {
	i := 0
	for i < len(e.history) && now.Sub(e.history[i].T) > historyKeep {
		i++
	}
	if i > 0 {
		e.history = append([]windowScore{}, e.history[i:]...)
	}
}

// evaluate runs one window ending at s.
func (e *Engine) evaluate(s Sample) Result {
	now := s.T
	win := time.Duration(e.cfg.WindowS) * time.Second
	if s.Prep {
		return e.skip(now, "prep", 0)
	}
	if e.firstExtrude.IsZero() {
		return e.skip(now, "no_extrusion_yet", 0)
	}
	if now.Sub(e.firstExtrude) < time.Duration(e.cfg.StartGraceS)*time.Second {
		return e.skip(now, "start_grace", 0)
	}
	start, ok := e.sampleAt(now.Add(-win))
	if !ok || now.Sub(start.T) < win-2*time.Second {
		return e.skip(now, "filling", 0)
	}
	cmd := e.commanded(start, s)
	if cmd < e.cfg.MinCommandedMM {
		return e.skip(now, "low_commanded", cmd)
	}

	outs := map[string]Out{
		DCFSWheel:    e.dWheel(start, s, cmd),
		DExternal:    e.dExternal(start, s, cmd),
		DHeater:      e.dHeater(s),
		DStrainGauge: e.dStrain(s),
		DCamera:      e.dCamera(now),
		DToolhead:    e.dToolhead(s),
	}
	for _, name := range detectorOrder {
		if !e.det(name).Enable {
			o := outs[name]
			o.E, o.C, o.Note = 0, 0, "disabled"
			outs[name] = o
		}
	}
	e.outs = outs

	num, den := 0.0, 0.0
	var high, low []string
	for _, name := range detectorOrder {
		o := outs[name]
		w := e.learnedLocked(name)
		num += w * o.C * o.E
		den += w * o.C
		if o.E > 0 && o.C > 0 && w > 0 {
			if w >= e.cfg.LowWeight {
				high = append(high, name)
			} else {
				low = append(low, name)
			}
		}
	}
	raw := num
	if e.cfg.Score == "mean" {
		raw = 0
		if d := math.Max(den, e.cfg.MinMass); d > 1e-9 {
			raw = num / d
		}
	}
	e.raw = raw
	a := e.cfg.Smoothing
	e.smoothed = a*raw + (1-a)*e.smoothed
	S := e.smoothed
	e.history = append(e.history, windowScore{T: now, Raw: round(raw, 3), Score: round(S, 3), Commanded: round(cmd, 2)})
	e.trimHistory(now)

	if S > e.cfg.Warn {
		e.aboveWarn++
		e.belowWarn = 0
	} else {
		e.aboveWarn = 0
		e.belowWarn++
	}
	if S > e.cfg.Act {
		e.aboveAct++
	} else {
		e.aboveAct = 0
	}
	if len(low) >= 2 && S > e.cfg.Act {
		e.lowAgree++
	} else {
		e.lowAgree = 0
	}

	// Heater fit learns only while things look normal.
	if e.state == StateOK && raw <= 0 {
		e.refit(now.Add(-time.Duration(e.cfg.HeaterWindowS) * time.Second))
	}

	contributors := append(append([]string{}, high...), low...)
	var res Result
	switch e.state {
	case StateOK:
		if e.aboveWarn >= e.cfg.WarnWindows {
			e.state = StateWarn
			e.alarmSeq++
			al := Alarm{ID: e.alarmSeq, Kind: "warn", At: now.UTC(), Score: round(S, 3), Contributors: contributors,
				Detail: e.detailLocked(outs, cmd)}
			e.alarms = append(e.alarms, al)
			if len(e.alarms) > 10 {
				e.alarms = e.alarms[len(e.alarms)-10:]
			}
			res.Warn, res.Alarm = true, al
			e.log("feedwatch: WARN feed may have stopped: %s", al.Detail)
		}
	case StateWarn:
		if e.aboveAct >= e.cfg.ActWindows {
			canAct := len(high) > 0 || e.lowAgree >= 2*e.cfg.ActWindows
			if canAct {
				e.state = StateActed
				al := &e.alarms[len(e.alarms)-1]
				at := now.UTC()
				al.Kind, al.ActedAt, al.Score = "act", &at, round(S, 3)
				for _, c := range contributors {
					if !slices.Contains(al.Contributors, c) {
						al.Contributors = append(al.Contributors, c)
					}
				}
				al.Detail = e.detailLocked(outs, cmd)
				res.Act, res.Alarm = true, *al
				e.log("feedwatch: ACT feed stopped: %s", al.Detail)
			}
		} else if e.belowWarn >= 2*e.cfg.WarnWindows {
			e.state = StateOK
			e.log("feedwatch: score back under warn (%.2f)", S)
		}
	}
	return res
}

func (e *Engine) detailLocked(outs map[string]Out, cmd float64) string {
	parts := []string{fmt.Sprintf("score %.2f over %d s, %.1f mm commanded", e.smoothed, e.cfg.WindowS, cmd)}
	for _, name := range detectorOrder {
		o := outs[name]
		if o.C > 0 {
			parts = append(parts, fmt.Sprintf("%s %s e=%+.2f c=%.2f w=%.2f", detectorID[name], name, o.E, o.C, e.learnedLocked(name)))
		}
	}
	if e.fanFB != nil {
		parts = append(parts, "fan_feedback "+fmtAny(e.fanFB))
	}
	return strings.Join(parts, "; ")
}

func fmtAny(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---- detectors ----

const (
	// cfsBufferMM is one CFS buffer refill stroke (~28 mm on the K2, with margin): the wheel
	// stands still between bursts while the extruder draws this much slack from the buffer.
	cfsBufferMM = 35.0
	// cfsWheelWindowMM is the minimum commanded filament a CFS wheel window spans once enough
	// history exists, so slow extrusion (e.g. 5..18 mm over 30 s) covers about two buffer
	// refill cycles instead of falling between two bursts.
	cfsWheelWindowMM = 60.0
)

// wheelWindowStart widens the window start backwards in e.samples when cmd is under
// cfsWheelWindowMM, so slow extrusion spans at least cfsWheelWindowMM once available.
func (e *Engine) wheelWindowStart(a, b Sample, cmd float64) (Sample, float64) {
	if cmd >= cfsWheelWindowMM {
		return a, cmd
	}
	best := a
	for i := len(e.samples) - 1; i >= 0; i-- {
		s := e.samples[i]
		if s.T.After(a.T) || !s.BoxEnable || len(s.Wheels) == 0 {
			continue
		}
		best = s
		if c := e.commanded(s, b); c >= cfsWheelWindowMM {
			return s, c
		}
	}
	return best, e.commanded(best, b)
}

// wheelSinceMoveMM returns the commanded mm since unit id's wheel last changed value in
// e.samples (or since the earliest sample with unit id's wheel if it has not changed).
func (e *Engine) wheelSinceMoveMM(id int, b Sample) float64 {
	wNow, ok := b.Wheels[id]
	if !ok || len(e.samples) == 0 {
		return 0
	}
	ref := b
	for i := len(e.samples) - 1; i >= 0; i-- {
		s := e.samples[i]
		w, has := s.Wheels[id]
		if !has {
			continue
		}
		ref = s
		if w != wNow {
			break
		}
	}
	return e.commanded(ref, b)
}

// dWheel is D1: the active CFS unit's measuring wheel against commanded mm.
func (e *Engine) dWheel(a, b Sample, cmd float64) Out {
	if !b.BoxEnable || len(b.Wheels) == 0 {
		return Out{Note: "CFS not feeding (box.enable 0 or no wheel)"}
	}
	a, cmd = e.wheelWindowStart(a, b, cmd)
	moved := map[int]float64{}
	for id, w1 := range b.Wheels {
		w0, ok := a.Wheels[id]
		if !ok {
			continue
		}
		if d := w1 - w0; d != 0 {
			moved[id] = d
		}
	}
	enough := cmd >= max(2*e.cfg.MinCommandedMM, cfsBufferMM)
	cal := func(id int) *scaleCal {
		if e.wheel[id] == nil {
			e.wheel[id] = &scaleCal{}
		}
		return e.wheel[id]
	}
	// Which unit is feeding: the one whose wheel moved; with several, the one closest to its
	// calibrated scale; with none, the last active one.
	if len(moved) == 1 {
		for id := range moved {
			e.activeUnit = id
		}
	} else if len(moved) > 1 {
		best, bestDiff := 0, math.Inf(1)
		for id, d := range moved {
			c := cal(id)
			diff := math.Inf(1)
			if c.calibrated {
				diff = math.Abs(d/(c.scale*cmd) - 1)
			}
			if best == 0 || diff < bestDiff {
				best, bestDiff = id, diff
			}
		}
		e.activeUnit = best
	}
	if e.activeUnit == 0 {
		return Out{Available: true, Note: "no wheel has moved yet"}
	}
	id := e.activeUnit
	c := cal(id)
	d := moved[id]
	if _, ok := a.Wheels[id]; !ok {
		return Out{Available: true, Calibrated: c.calibrated, Note: fmt.Sprintf("unit T%d wheel missing at window start", id)}
	}
	if _, ok := b.Wheels[id]; !ok {
		return Out{Available: true, Calibrated: c.calibrated, Note: fmt.Sprintf("unit T%d wheel missing", id)}
	}
	if !c.calibrated {
		if enough && d != 0 && len(moved) == 1 {
			c.learn(d/cmd, e.cfg.CalibrationWindows)
			if c.calibrated {
				e.log("feedwatch: CFS unit T%d wheel calibrated: %.4f units per mm", id, c.scale)
			}
		}
		return Out{Available: true, Calibrated: c.calibrated, Note: fmt.Sprintf("unit T%d calibrating", id)}
	}
	sinceMove := e.wheelSinceMoveMM(id, b)
	if d == 0 && sinceMove < cfsBufferMM {
		return Out{Available: true, Calibrated: true,
			Note: fmt.Sprintf("unit T%d buffer slack (%.1f/%.0f mm)", id, sinceMove, cfsBufferMM)}
	}
	n := d / (c.scale * cmd)
	c.refine(d / cmd)
	ev := ratioEvidence(n)
	if ev > 0 && sinceMove < cfsBufferMM {
		return Out{Available: true, Calibrated: true,
			Note: fmt.Sprintf("unit T%d ratio %.2f (within buffer %.1f/%.0f mm)", id, n, sinceMove, cfsBufferMM)}
	}
	conf := math.Max(0.5, math.Min(1, cmd/(2*e.cfg.MinCommandedMM)))
	return Out{Available: true, Calibrated: true, E: ev, C: conf,
		Note: fmt.Sprintf("unit T%d ratio %.2f", id, n)}
}

// dExternal is D2: every posted counter, each with its own calibration; combined as the
// confidence-weighted mean, confidence the highest.
func (e *Engine) dExternal(a, b Sample, cmd float64) Out {
	stale := time.Duration(e.cfg.ExternalStaleS) * time.Second
	enough := cmd >= 2*e.cfg.MinCommandedMM
	out := Out{}
	num, den := 0.0, 0.0
	names := []string{}
	for name, src := range e.sources {
		if src.Kind == "counter" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	notes := []string{}
	for _, name := range names {
		src := e.sources[name]
		out.Available = true
		o := Out{Available: true, Calibrated: src.cal.calibrated}
		switch {
		case b.T.Sub(src.last) > stale:
			o.Note = "stale"
		case src.runout:
			o.E, o.C, o.Note = 1, 1, "runout"
		default:
			v0, ok0 := valueAt(src.pts, a.T, 2*time.Second)
			v1, ok1 := valueAt(src.pts, b.T, stale)
			if !ok0 || !ok1 {
				o.Note = "window not covered"
				break
			}
			d := v1 - v0
			if !src.cal.calibrated {
				if enough && d != 0 {
					src.cal.learn(d/cmd, e.cfg.CalibrationWindows)
					if src.cal.calibrated {
						e.log("feedwatch: %s calibrated: %.4f per commanded mm", name, src.cal.scale)
					}
				}
				o.Calibrated = src.cal.calibrated
				o.Note = "calibrating"
				break
			}
			n := d / (src.cal.scale * cmd)
			src.cal.refine(d / cmd)
			o.E, o.C = ratioEvidence(n), math.Max(0.5, math.Min(1, cmd/(2*e.cfg.MinCommandedMM)))
			o.Note = fmt.Sprintf("ratio %.2f", n)
		}
		src.lastOut = o
		if o.Calibrated {
			out.Calibrated = true
		}
		num += o.C * o.E
		den += o.C
		out.C = math.Max(out.C, o.C)
		notes = append(notes, name+": "+o.Note)
	}
	if den > 0 {
		out.E = num / den
	}
	if !out.Available {
		out.Note = "no external sensor has posted"
	} else {
		out.Note = strings.Join(notes, ", ")
	}
	return out
}

// flowAt is commanded volumetric flow (mm3/s) of a sample.
func (e *Engine) flowAt(s Sample) float64 {
	if !s.HasVelocity || s.Velocity <= 0 {
		return 0
	}
	r := e.cfg.FilamentDiameterMM / 2
	return math.Pi * r * r * s.Velocity
}

// heaterRow is one sample of the heater series: power, 5-sample smoothed flow and the fan
// covariates.
type heaterRow struct {
	t    time.Time
	p, q float64
	fans [len(FanNames)]float64
}

// heaterSeries returns the samples with power and velocity up to end, oldest first.
func (e *Engine) heaterSeries(end time.Time) []heaterRow {
	rows := []heaterRow{}
	raw := []float64{}
	for _, s := range e.samples {
		if s.T.After(end) {
			break
		}
		if !s.HasPower || !s.HasVelocity {
			continue
		}
		r := heaterRow{t: s.T, p: s.Power}
		for i, n := range FanNames {
			r.fans[i] = s.Fans[n]
		}
		rows = append(rows, r)
		raw = append(raw, e.flowAt(s))
	}
	sum := 0.0
	for i, x := range raw {
		sum += x
		if i >= 5 {
			sum -= raw[i-5]
		}
		rows[i].q = sum / float64(min(i+1, 5))
	}
	return rows
}

// refit fits power = a + b * flow(t - lag) + sum g_i * fan_i on the history up to end (the
// heater window before now is left out), the lag (0..30 s, one sample a second) by the best
// correlation. Fans that did not change are left out (they fold into a). Flow must vary: a
// constant commanded rate says nothing about the heater's response (the heater's own control
// loop cycles power by 0.0..0.66 over minutes at steady flow, spec side 2026-10-17).
func (e *Engine) refit(end time.Time) {
	rows := e.heaterSeries(end)
	const maxLag = 30
	// At least ten minutes (two heater cycles) of fit data.
	if len(rows) < fitMinSamples+maxLag {
		return
	}
	p := make([]float64, len(rows))
	q := make([]float64, len(rows))
	for i, r := range rows {
		p[i], q[i] = r.p, r.q
	}
	best, bestLag := -2.0, 0
	for lag := 0; lag <= maxLag; lag++ {
		if r := corr(p[lag:], q[:len(q)-lag]); r > best {
			best, bestLag = r, lag
		}
	}
	n := len(rows) - bestLag
	f := heaterFit{lagS: bestLag, corr: best, samples: n, at: end}
	if stddev(q[:n]) < 0.5 { // mm3/s: flow hardly varied, nothing to fit
		e.fit = f
		return
	}
	// columns: 1, flow, then each fan that varied
	cols := [][]float64{make([]float64, n), q[:n]}
	for i := range cols[0] {
		cols[0][i] = 1
	}
	f.fanIdx = nil
	for k := range FanNames {
		c := make([]float64, n)
		for i := 0; i < n; i++ {
			c[i] = rows[i+bestLag].fans[k]
		}
		if stddev(c) > 0.02 {
			cols = append(cols, c)
			f.fanIdx = append(f.fanIdx, k)
		}
	}
	y := p[bestLag:]
	beta, ok := leastSquares(cols, y)
	if !ok {
		e.fit = f
		return
	}
	f.a, f.b = beta[0], beta[1]
	f.fanCoef = beta[2:]
	ss := 0.0
	for i := 0; i < n; i++ {
		pred := 0.0
		for j, c := range cols {
			pred += beta[j] * c[i]
		}
		ss += (y[i] - pred) * (y[i] - pred)
	}
	f.sigma = math.Sqrt(ss / float64(n))
	// Noise on the scale that matters: the spread of heater-window means of the residuals.
	// This is what the heater loop's slow cycle shows up as; per-sample noise would not.
	resid := make([]float64, n)
	for i := 0; i < n; i++ {
		pred := 0.0
		for j, c := range cols {
			pred += beta[j] * c[i]
		}
		resid[i] = y[i] - pred
	}
	w := e.cfg.HeaterWindowS
	if n >= w+60 {
		var means []float64
		sum := 0.0
		for i, r := range resid {
			sum += r
			if i >= w {
				sum -= resid[i-w]
			}
			if i >= w-1 {
				means = append(means, sum/float64(w))
			}
		}
		f.sigmaW = math.Max(stddev(means), f.sigma/math.Sqrt(float64(w)))
	}
	f.ok = f.b > 0 && best > 0.05 && f.sigmaW > 0
	e.fit = f
}

// dHeater is D3: over the long heater window, the heater duty the commanded flow should add
// (fans accounted for), against what it does. No opinion under heater_min_flow_mm3_s.
func (e *Engine) dHeater(b Sample) Out {
	if !b.HasPower {
		return Out{Note: "no extruder.power"}
	}
	f := e.fit
	if !f.ok {
		if f.samples > 0 && f.b == 0 {
			return Out{Available: true, Note: "fitting (flow has not varied enough to fit)"}
		}
		return Out{Available: true, Note: "fitting"}
	}
	hw := time.Duration(e.cfg.HeaterWindowS) * time.Second
	rows := e.heaterSeries(b.T)
	if len(rows) == 0 || b.T.Sub(rows[0].t) < hw {
		return Out{Available: true, Calibrated: true, Note: "heater window filling"}
	}
	var pw, qw, fanAdj []float64
	for i := f.lagS; i < len(rows); i++ {
		if b.T.Sub(rows[i].t) > hw {
			continue
		}
		pw = append(pw, rows[i].p)
		qw = append(qw, rows[i-f.lagS].q)
		adj := 0.0
		for j, k := range f.fanIdx {
			adj += f.fanCoef[j] * rows[i].fans[k]
		}
		fanAdj = append(fanAdj, adj)
	}
	if len(pw) < 30 {
		return Out{Available: true, Calibrated: true, Note: "too few samples"}
	}
	qm := mean(qw)
	if qm < e.cfg.HeaterMinFlow {
		return Out{Available: true, Calibrated: true, Note: fmt.Sprintf("flow %.1f mm3/s under %.1f: no opinion", qm, e.cfg.HeaterMinFlow)}
	}
	expected := f.b * qm
	snr := expected / f.sigmaW
	if snr < 2 {
		return Out{Available: true, Calibrated: true, Note: fmt.Sprintf("effect too small for the power noise (snr %.1f)", snr)}
	}
	frac := (mean(pw) - f.a - mean(fanAdj)) / expected
	return Out{Available: true, Calibrated: true, E: ratioEvidence(frac), C: math.Min(1, (snr-2)/4),
		Note: fmt.Sprintf("extra duty %.2f of expected over %d s, flow %.1f mm3/s, snr %.1f, lag %d s", frac, e.cfg.HeaterWindowS, qm, snr, f.lagS)}
}

// leastSquares solves the normal equations by Gaussian elimination with partial pivoting.
func leastSquares(cols [][]float64, y []float64) ([]float64, bool) {
	k := len(cols)
	m := make([][]float64, k)
	for i := range m {
		m[i] = make([]float64, k+1)
		for j := 0; j < k; j++ {
			for t := range y {
				m[i][j] += cols[i][t] * cols[j][t]
			}
		}
		for t := range y {
			m[i][k] += cols[i][t] * y[t]
		}
	}
	for c := 0; c < k; c++ {
		piv := c
		for r := c + 1; r < k; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[piv][c]) {
				piv = r
			}
		}
		if math.Abs(m[piv][c]) < 1e-9 {
			return nil, false
		}
		m[c], m[piv] = m[piv], m[c]
		for r := 0; r < k; r++ {
			if r == c {
				continue
			}
			f := m[r][c] / m[c][c]
			for j := c; j <= k; j++ {
				m[r][j] -= f * m[c][j]
			}
		}
	}
	out := make([]float64, k)
	for i := range out {
		out[i] = m[i][k] / m[i][i]
	}
	return out, true
}

func stddev(x []float64) float64 {
	m := mean(x)
	s := 0.0
	for _, v := range x {
		s += (v - m) * (v - m)
	}
	if len(x) == 0 {
		return 0
	}
	return math.Sqrt(s / float64(len(x)))
}

// dStrain is D4: a placeholder until a live readout is verified on hardware.
func (e *Engine) dStrain(s Sample) Out {
	if !s.HasPres {
		return Out{Note: "no prtouch_v3.pres_data"}
	}
	return Out{Available: true, Note: fmt.Sprintf("pres_data changed %d times this print, no evidence until verified", e.presChange)}
}

// dCamera is D5: the newest valid verdict.
func (e *Engine) dCamera(now time.Time) Out {
	valid := time.Duration(e.cfg.CameraValidS) * time.Second
	var best *source
	seen := false
	for _, src := range e.sources {
		if src.Kind != "verdict" {
			continue
		}
		seen = true
		if now.Sub(src.last) > valid {
			continue
		}
		if best == nil || src.last.After(best.last) {
			best = src
		}
	}
	if best == nil {
		if seen {
			return Out{Available: true, Note: "no verdict in the last " + valid.String()}
		}
		return Out{Note: "no verdict posted"}
	}
	o := Out{Available: true, Calibrated: true, C: best.conf, Note: best.Name + ": " + best.verdict}
	switch best.verdict {
	case "not_feeding":
		o.E = 1
	case "feeding":
		o.E = -1
	default:
		o.C = 0
	}
	return o
}

// dToolhead is D6: filament absent while printing is definite; present says nothing (slipping
// filament still reads present).
func (e *Engine) dToolhead(s Sample) Out {
	if !s.HasFilament {
		return Out{Note: "no toolhead sensor"}
	}
	if !s.Filament {
		return Out{Available: true, Calibrated: true, E: 1, C: 1, Note: "filament absent (Klipper's runout handling acts)"}
	}
	return Out{Available: true, Calibrated: true, Note: "filament present"}
}

// ---- status ----

// DetectorStatus is one detector in the status.
type DetectorStatus struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Enabled       bool    `json:"enabled"`
	Available     bool    `json:"available"`
	Calibrated    bool    `json:"calibrated"`
	E             float64 `json:"e"`
	C             float64 `json:"c"`
	Weight        float64 `json:"weight"`
	LearnedWeight float64 `json:"learned_weight"`
	Hits          int     `json:"hits"`
	FalseAlarms   int     `json:"false_alarms"`
	Note          string  `json:"note,omitempty"`
}

// SourceStatus is one evidence source in the status.
type SourceStatus struct {
	Source     string   `json:"source"`
	Kind       string   `json:"kind"`
	AgeS       float64  `json:"age_s"`
	Posts      int      `json:"posts"`
	MM         *float64 `json:"mm,omitempty"`
	Runout     bool     `json:"runout,omitempty"`
	Verdict    string   `json:"verdict,omitempty"`
	Confidence *float64 `json:"confidence,omitempty"`
	Calibrated bool     `json:"calibrated,omitempty"`
	Scale      float64  `json:"scale,omitempty"`
	E          float64  `json:"e"`
	C          float64  `json:"c"`
	Note       string   `json:"note,omitempty"`
}

// Status is k2core_status.feedwatch and k2core_feed_status.
type Status struct {
	Enabled   bool             `json:"enabled"`
	State     string           `json:"state"`
	Phase     string           `json:"phase"`
	Score     float64          `json:"score"`
	Raw       float64          `json:"raw"`
	Warn      float64          `json:"warn"`
	Act       float64          `json:"act"`
	WindowS   int              `json:"window_s"`
	Detectors []DetectorStatus `json:"detectors"`
	Sources   []SourceStatus   `json:"sources"`
	Heater    map[string]any   `json:"heater_fit"`
	Wheel     map[string]any   `json:"cfs_wheel"`
	History   []windowScore    `json:"history"`
	LastAlarm *Alarm           `json:"last_alarm"`
	// FanFeedback is the last fan_feedback (RPMs), for the log and the owner.
	FanFeedback map[string]any `json:"fan_feedback"`
}

// Status reports everything the change request asks for.
func (e *Engine) Status(now time.Time) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := Status{Enabled: e.cfg.Enable, State: e.state, Score: round(e.smoothed, 3), Raw: round(e.raw, 3),
		Warn: e.cfg.Warn, Act: e.cfg.Act, WindowS: e.cfg.WindowS,
		Detectors: []DetectorStatus{}, Sources: []SourceStatus{}, History: append([]windowScore{}, e.history...)}
	switch {
	case !e.cfg.Enable:
		st.Phase = "disabled"
	case e.lastState != "printing":
		st.Phase = "not_printing"
	case len(e.history) > 0 && e.history[len(e.history)-1].Skipped != "":
		st.Phase = e.history[len(e.history)-1].Skipped
	default:
		st.Phase = "watching"
	}
	for _, name := range detectorOrder {
		o := e.outs[name]
		c := e.rel[name]
		d := e.det(name)
		st.Detectors = append(st.Detectors, DetectorStatus{ID: detectorID[name], Name: name, Enabled: d.Enable,
			Available: o.Available, Calibrated: o.Calibrated, E: round(o.E, 3), C: round(o.C, 3),
			Weight: d.Weight, LearnedWeight: round(e.learnedLocked(name), 4), Hits: c.Hits, FalseAlarms: c.FalseAlarms, Note: o.Note})
	}
	names := make([]string, 0, len(e.sources))
	for n := range e.sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		src := e.sources[n]
		ss := SourceStatus{Source: n, Kind: src.Kind, AgeS: round(now.Sub(src.last).Seconds(), 1), Posts: src.accepted,
			Runout: src.runout, Calibrated: src.cal.calibrated, Scale: round(src.cal.scale, 4),
			E: round(src.lastOut.E, 3), C: round(src.lastOut.C, 3), Note: src.lastOut.Note}
		if len(src.pts) > 0 {
			v := src.pts[len(src.pts)-1].mm
			ss.MM = &v
		}
		if src.Kind == "verdict" {
			ss.Verdict = src.verdict
			cf := src.conf
			ss.Confidence = &cf
		}
		st.Sources = append(st.Sources, ss)
	}
	st.Heater = map[string]any{"fitted": e.fit.ok, "baseline": round(e.fit.a, 4), "per_mm3_s": round(e.fit.b, 5),
		"noise": round(e.fit.sigma, 4), "window_noise": round(e.fit.sigmaW, 4), "lag_s": e.fit.lagS, "correlation": round(e.fit.corr, 3), "samples": e.fit.samples}
	units := map[string]any{}
	for id, c := range e.wheel {
		units[fmt.Sprintf("T%d", id)] = map[string]any{"calibrated": c.calibrated, "scale": round(c.scale, 4)}
	}
	st.Wheel = map[string]any{"active_unit": e.activeUnit, "units": units}
	st.FanFeedback = e.fanFB
	st.Heater["window_s"] = e.cfg.HeaterWindowS
	st.Heater["fans"] = e.fitFans()
	if len(e.alarms) > 0 {
		a := e.alarms[len(e.alarms)-1]
		a.Contributors = append([]string{}, a.Contributors...)
		st.LastAlarm = &a
	}
	return st
}

// ---- math ----

func mean(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func corr(x, y []float64) float64 {
	n := min(len(x), len(y))
	if n < 3 {
		return 0
	}
	x, y = x[:n], y[:n]
	mx, my := mean(x), mean(y)
	sxy, sxx, syy := 0.0, 0.0, 0.0
	for i := 0; i < n; i++ {
		dx, dy := x[i]-mx, y[i]-my
		sxy += dx * dy
		sxx += dx * dx
		syy += dy * dy
	}
	if sxx <= 0 || syy <= 0 {
		return 0
	}
	return sxy / math.Sqrt(sxx*syy)
}

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

// fitFans lists the fitted fan coefficients by name.
func (e *Engine) fitFans() map[string]float64 {
	out := map[string]float64{}
	for j, k := range e.fit.fanIdx {
		if j < len(e.fit.fanCoef) {
			out[FanNames[k]] = round(e.fit.fanCoef[j], 4)
		}
	}
	return out
}
