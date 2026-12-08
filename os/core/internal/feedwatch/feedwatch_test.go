package feedwatch

import (
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

var t0 = time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

// sim drives an engine with a synthetic print at one sample a second.
type sim struct {
	t    *testing.T
	e    *Engine
	now  time.Time
	sec  int
	used float64
	// filament actually moving (fed) vs commanded (used)
	fed      float64
	feeding  bool
	vel      float64
	rng      *rand.Rand
	flowHist []float64

	// what the printer reports
	cfs        bool    // box.enable 1 and unit T1 wheel present
	wheelScale float64 // wheel units per fed mm
	wheelBurst int     // CFS feeds in bursts every n seconds
	wheel      float64
	heater     bool // extruder.power follows the real flow with a lag
	toolhead   bool // toolhead sensor reports present
	absent     bool // toolhead sensor reports absent
	prep       bool
	state      string
	velFn      func(sec int) float64
	// powerFn replaces the heater model: real flow 10 s ago (mm3/s) and the second
	powerFn func(lagged float64, sec int) float64
	fanFn   func(sec int) float64 // fan0 value, a heater covariate
	onEval  func()                // after every Observe

	// external counter
	ext       bool
	extScale  float64
	extMM     float64
	extSilent bool

	warns, acts   int
	firstWarnSec  int
	firstActSec   int
	results       []Result
	changedStates []string
}

func newSim(t *testing.T, cfg config.FeedwatchConfig, path string) *sim {
	return &sim{t: t, e: New(cfg, path, t.Logf), now: t0, feeding: true, rng: rand.New(rand.NewSource(7)),
		wheelScale: -2.5, wheelBurst: 7, wheel: -106392.34, toolhead: true, state: "printing",
		firstWarnSec: -1, firstActSec: -1, extScale: 1, velFn: func(int) float64 { return 2 }}
}

// run advances n seconds.
func (s *sim) run(n int) {
	for i := 0; i < n; i++ {
		s.sec++
		s.now = s.now.Add(time.Second)
		v := 0.0
		if s.state == "printing" && !s.prep {
			v = s.velFn(s.sec)
		}
		s.vel = v
		s.used += v
		real := 0.0
		if s.feeding {
			real = v
		}
		s.fed += real
		r := 0.875
		s.flowHist = append(s.flowHist, math.Pi*r*r*real)
		if s.wheelBurst > 0 && s.sec%s.wheelBurst == 0 {
			s.wheel = -106392.34 + s.wheelScale*s.fed
		}
		sm := Sample{T: s.now, State: s.state, Prep: s.prep, FilamentUsed: s.used, HasUsed: true,
			Velocity: v, HasVelocity: true, Pres: []float64{0, 0, 0}, HasPres: true}
		if s.cfs {
			sm.BoxEnable = true
			sm.Wheels = map[int]float64{1: s.wheel}
		}
		if s.heater {
			lagged := 0.0
			if k := len(s.flowHist) - 1 - 10; k >= 0 {
				lagged = s.flowHist[k]
			}
			sm.Power, sm.HasPower = 0.2+0.03*lagged+s.rng.NormFloat64()*0.03, true
			if s.powerFn != nil {
				sm.Power = s.powerFn(lagged, s.sec)
			}
		}
		sm.Fans = map[string]float64{"fan0": 0, "fan1": 0, "fan2": 0, "hotend_fan": 1, "chamber_fan": 0}
		sm.FanFeedback = map[string]any{"fan1_speed": 16000.0}
		if s.fanFn != nil {
			sm.Fans["fan0"] = s.fanFn(s.sec)
			if s.heater && s.powerFn == nil {
				sm.Power += 0.4 * sm.Fans["fan0"] // part fan cools the nozzle: more duty
			}
		}
		if s.toolhead || s.absent {
			sm.HasFilament, sm.Filament = true, !s.absent
		}
		if s.ext && !s.extSilent {
			s.extMM = s.extScale * s.fed
			mm := s.extMM
			if err := s.e.Evidence(Evidence{Source: "esp32:a1", Kind: "counter", MM: &mm}, s.now); err != nil {
				s.t.Fatal(err)
			}
		}
		res := s.e.Observe(sm)
		if s.onEval != nil {
			s.onEval()
		}
		s.results = append(s.results, res)
		if res.Changed {
			s.changedStates = append(s.changedStates, res.To)
		}
		if res.Warn {
			s.warns++
			if s.firstWarnSec < 0 {
				s.firstWarnSec = s.sec
			}
		}
		if res.Act {
			s.acts++
			if s.firstActSec < 0 {
				s.firstActSec = s.sec
			}
		}
	}
}

func (s *sim) det(name string) DetectorStatus {
	for _, d := range s.e.Status(s.now).Detectors {
		if d.Name == name {
			return d
		}
	}
	s.t.Fatalf("no detector %s", name)
	return DetectorStatus{}
}

// varying flow: blocks of 8..25 s at 0.8..3.5 mm/s, as a print does.
func varyingFlow(seed int64) func(int) float64 {
	rng := rand.New(rand.NewSource(seed))
	v, left := 2.0, 0
	return func(int) float64 {
		if left <= 0 {
			v, left = 0.8+rng.Float64()*2.7, 8+rng.Intn(18)
		}
		left--
		return v
	}
}

func TestNormalFeedingStaysOK(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.cfs, s.ext, s.heater = true, true, true
	s.velFn = varyingFlow(1)
	s.run(20 * 60)
	if s.warns != 0 || s.acts != 0 {
		t.Fatalf("normal feeding warned %d, acted %d; history %+v", s.warns, s.acts, s.e.Status(s.now).History)
	}
	st := s.e.Status(s.now)
	if st.State != StateOK || st.Score > 0 {
		t.Fatalf("state %s score %.2f", st.State, st.Score)
	}
	for _, name := range []string{DCFSWheel, DExternal} {
		d := s.det(name)
		if !d.Calibrated || d.E >= 0 || d.C == 0 {
			t.Errorf("%s: %+v", name, d)
		}
	}
	if !st.Heater["fitted"].(bool) {
		t.Errorf("heater not fitted: %+v", st.Heater)
	}
	if lag := st.Heater["lag_s"].(int); lag < 8 || lag > 16 {
		t.Errorf("heater lag %d s, want about 10 to 13", lag)
	}
	if len(st.History) == 0 || len(st.History) > 121 {
		t.Errorf("history has %d windows", len(st.History))
	}
}

func TestCFSWheelStopActsAfterCalibration(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.cfs, s.toolhead = true, true
	s.run(4 * 60)
	if d := s.det(DCFSWheel); !d.Calibrated {
		t.Fatalf("wheel not calibrated after 4 min: %+v", d)
	}
	stop := s.sec
	s.feeding = false
	s.run(3 * 60)
	if s.acts != 1 || s.warns != 1 {
		t.Fatalf("warns %d acts %d, want 1 and 1; history %+v", s.warns, s.acts, s.e.Status(s.now).History)
	}
	if s.firstWarnSec > s.firstActSec {
		t.Fatal("acted before warning")
	}
	if d := s.firstActSec - stop; d > 90 {
		t.Errorf("acted %d s after the stop, want under 90", d)
	}
	last := s.e.Status(s.now).LastAlarm
	if last == nil || last.Kind != "act" || !strings.Contains(strings.Join(last.Contributors, ","), DCFSWheel) {
		t.Fatalf("last alarm %+v", last)
	}
	if s.e.Status(s.now).State != StateActed {
		t.Fatal("state not acted")
	}
}

func TestCFSWheelStopBeforeCalibrationNoOpinion(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.cfs, s.toolhead = true, true
	s.feeding = false // never moved: nothing to learn from
	s.run(5 * 60)
	if s.warns != 0 || s.acts != 0 {
		t.Fatalf("uncalibrated wheel gave evidence: warns %d acts %d", s.warns, s.acts)
	}
	if d := s.det(DCFSWheel); d.Calibrated || d.C != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestExternalCounterStopActs(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.ext, s.extScale = true, 0.93 // a slightly slipping wheel: calibration takes it out
	s.run(4 * 60)
	if d := s.det(DExternal); !d.Calibrated || d.E > -0.9 {
		t.Fatalf("external before stop: %+v", d)
	}
	s.feeding = false
	s.run(3 * 60)
	if s.acts != 1 {
		t.Fatalf("acts %d; history %+v", s.acts, s.e.Status(s.now).History)
	}
	st := s.e.Status(s.now)
	if len(st.Sources) != 1 || st.Sources[0].Source != "esp32:a1" || !st.Sources[0].Calibrated {
		t.Fatalf("sources %+v", st.Sources)
	}
}

func TestExternalRunoutActs(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.run(2 * 60)
	yes := true
	for i := 0; i < 60; i++ {
		if err := s.e.Evidence(Evidence{Source: "esp32:b2", Kind: "counter", Runout: &yes}, s.now); err != nil {
			t.Fatal(err)
		}
		s.run(1)
	}
	if s.acts != 1 {
		t.Fatalf("runout from an external sensor did not act: %+v", s.e.Status(s.now).History)
	}
}

func TestHeaterOnlyWarnsNeverActs(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.heater = true
	s.velFn = varyingFlow(2)
	s.run(16 * 60)
	if s.warns != 0 {
		t.Fatalf("warned while feeding: %+v", s.e.Status(s.now).History)
	}
	if d := s.det(DHeater); !d.Calibrated {
		t.Fatalf("heater not fitted: %+v %+v", d, s.e.Status(s.now).Heater)
	}
	s.feeding = false
	s.run(12 * 60)
	if s.warns < 1 {
		t.Fatalf("heater evidence did not warn; history %+v", s.e.Status(s.now).History)
	}
	if s.acts != 0 {
		t.Fatalf("heater alone acted")
	}
	if st := s.e.Status(s.now); st.State != StateWarn {
		t.Fatalf("state %s", st.State)
	}
}

func TestCameraAndHeaterAgreeingActs(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.heater = true
	s.velFn = varyingFlow(3)
	post := func(v string) {
		c := 0.8
		if err := s.e.Evidence(Evidence{Source: "k2eye", Kind: "verdict", Verdict: v, Confidence: &c}, s.now); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 32; i++ {
		post("feeding")
		s.run(30)
	}
	if s.warns != 0 {
		t.Fatal("warned while feeding")
	}
	s.feeding = false
	for i := 0; i < 30 && s.acts == 0; i++ {
		post("not_feeding")
		s.run(30)
	}
	if s.acts != 1 {
		t.Fatalf("camera + heater did not act; history %+v", s.e.Status(s.now).History)
	}
	// Low-weight rule: 2 x act_windows (6) windows of agreement above act, not 3. Here the
	// warning window was already above act, so the act comes 5 windows (25 s) after it; a
	// high-weight detector acts 2 windows (10 s) after.
	if gap := s.firstActSec - s.firstWarnSec; gap < 5*5 {
		t.Errorf("acted %d s after the warning, want at least 25 (low-weight rule)", gap)
	}
}

func TestCameraAloneNeverActs(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.run(2 * 60)
	for i := 0; i < 20; i++ {
		c := 1.0
		s.e.Evidence(Evidence{Source: "k2eye", Kind: "verdict", Verdict: "not_feeding", Confidence: &c}, s.now)
		s.run(30)
	}
	if s.warns != 1 || s.acts != 0 {
		t.Fatalf("camera alone: warns %d acts %d", s.warns, s.acts)
	}
}

func TestStaleSensorNoOpinion(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.ext = true
	s.run(4 * 60)
	s.extSilent = true // sensor fell off Wi-Fi, filament keeps feeding
	s.feeding = false  // even if the filament stopped, a stale sensor says nothing
	s.run(3 * 60)
	if s.warns != 0 || s.acts != 0 {
		t.Fatalf("stale sensor gave evidence: warns %d", s.warns)
	}
	d := s.det(DExternal)
	if d.C != 0 || !strings.Contains(d.Note, "stale") {
		t.Fatalf("%+v", d)
	}
}

func TestCameraVerdictExpires(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.run(2 * 60)
	c := 1.0
	s.e.Evidence(Evidence{Source: "k2eye", Kind: "verdict", Verdict: "feeding", Confidence: &c}, s.now)
	s.run(30)
	if d := s.det(DCamera); d.E != -1 || d.C != 1 {
		t.Fatalf("fresh verdict: %+v", d)
	}
	s.run(121)
	if d := s.det(DCamera); d.C != 0 {
		t.Fatalf("verdict older than 120 s still counts: %+v", d)
	}
}

func TestSkipLowCommanded(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.velFn = func(sec int) float64 {
		if sec < 30 {
			return 1
		}
		return 0.05 // 1.5 mm per 30 s window: slow detail
	}
	s.absent = true
	s.toolhead = false
	s.run(5 * 60)
	if s.warns != 0 {
		t.Fatal("warned on a low-commanded window")
	}
	h := s.e.Status(s.now).History
	if len(h) == 0 || h[len(h)-1].Skipped != "low_commanded" {
		t.Fatalf("history %+v", h)
	}
}

func TestSkipFirstMinute(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.toolhead, s.absent = false, true // definite evidence from the start
	s.run(60)
	if s.warns != 0 {
		t.Fatal("warned in the first 60 s")
	}
	for _, w := range s.e.Status(s.now).History {
		if w.Skipped == "" {
			t.Fatalf("window evaluated in the first 60 s: %+v", w)
		}
	}
	s.run(60)
	if s.warns != 1 {
		t.Fatalf("no warning after the grace: %+v", s.e.Status(s.now).History)
	}
}

func TestSkipPrep(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.toolhead, s.absent = false, true
	s.prep = true
	s.velFn = func(int) float64 { return 2 }
	s.run(3 * 60)
	if s.warns != 0 {
		t.Fatal("warned during prep")
	}
	if h := s.e.Status(s.now).History; len(h) == 0 || h[len(h)-1].Skipped != "prep" {
		t.Fatalf("history %+v", h)
	}
}

func TestSkipNotPrinting(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.toolhead, s.absent = false, true
	s.state = "paused"
	s.run(3 * 60)
	s.state = "standby"
	s.run(60)
	if s.warns != 0 || len(s.e.Status(s.now).History) != 0 {
		t.Fatalf("watched while not printing: %+v", s.e.Status(s.now).History)
	}
	if st := s.e.Status(s.now); st.Phase != "not_printing" {
		t.Fatalf("phase %s", st.Phase)
	}
}

func TestResumeStartsAfresh(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.cfs = true
	s.run(4 * 60)
	s.feeding = false
	s.run(2 * 60)
	if s.acts != 1 {
		t.Fatal("no act")
	}
	s.state = "paused"
	s.run(30)
	s.state, s.feeding = "printing", true
	s.run(3 * 60)
	if st := s.e.Status(s.now); st.State != StateOK || s.acts != 1 {
		t.Fatalf("after resume: state %s, acts %d", st.State, s.acts)
	}
}

func TestDisabled(t *testing.T) {
	cfg := config.DefaultFeedwatch()
	cfg.Enable = false
	s := newSim(t, cfg, "")
	s.toolhead, s.absent = false, true
	s.run(5 * 60)
	if s.warns != 0 {
		t.Fatal("disabled watchdog warned")
	}
}

func TestFalseAlarmLowersWeightAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "feedwatch.json")
	cfg := config.DefaultFeedwatch()
	if _, err := New(cfg, path, t.Logf).Feedback("false_alarm", 0); err == nil {
		t.Fatal("feedback with no alarm accepted")
	}
	trigger := func() *sim {
		s := newSim(t, cfg, path)
		s.heater = true
		s.velFn = varyingFlow(2)
		s.run(16 * 60)
		s.feeding = false
		s.run(8 * 60)
		return s
	}
	s := trigger()
	if s.warns != 1 {
		t.Fatalf("no warning to mark: %+v", s.e.Status(s.now).History)
	}
	base := cfg.Detectors.Heater.Weight
	if w := s.e.LearnedWeight(DHeater); math.Abs(w-base) > 1e-9 {
		t.Fatalf("learned weight with no history %.3f, want the base %.3f", w, base)
	}
	al, err := s.e.Feedback("false_alarm", 0)
	if err != nil || al.Mark != "false_alarm" {
		t.Fatalf("%+v %v", al, err)
	}
	if w := s.e.LearnedWeight(DHeater); math.Abs(w-base*2.0/3) > 1e-9 {
		t.Fatalf("after one false alarm %.4f, want %.4f", w, base*2/3)
	}
	// marking the same alarm again changes nothing; marking it real moves the count over
	s.e.Feedback("false_alarm", 0)
	if d := s.det(DHeater); d.FalseAlarms != 1 || d.Hits != 0 {
		t.Fatalf("%+v", d)
	}
	s.e.Feedback("real", al.ID)
	if d := s.det(DHeater); d.FalseAlarms != 0 || d.Hits != 1 {
		t.Fatalf("%+v", d)
	}
	s.e.Feedback("false_alarm", al.ID)

	// persists: a new engine reads the counts
	e2 := New(cfg, path, t.Logf)
	if w := e2.LearnedWeight(DHeater); math.Abs(w-base*2.0/3) > 1e-9 {
		t.Fatalf("not persisted: %.4f", w)
	}
	// still warns at 2/3 of its weight (S 0.67); a second false alarm brings it to half
	// (S 0.5) and the same evidence alone no longer warns
	s = trigger()
	if s.warns != 1 {
		t.Fatal("no warning at 2/3 weight")
	}
	s.e.Feedback("false_alarm", 0)
	s = trigger()
	if s.warns != 0 {
		t.Fatalf("a detector marked false twice still warns alone: %+v", s.e.Status(s.now).History)
	}
	if w := s.e.LearnedWeight(DHeater); math.Abs(w-base*0.5) > 1e-9 {
		t.Fatalf("after two false alarms %.4f", w)
	}
	// many false alarms: floor at 0.25x; a real one raises it, cap 1.5x
	writeCounts(t, path, `{"detectors":{"heater":{"hits":0,"false_alarms":40},"camera":{"hits":30,"false_alarms":0}}}`)
	e3 := New(cfg, path, t.Logf)
	if w := e3.LearnedWeight(DHeater); math.Abs(w-base*0.25) > 1e-9 {
		t.Fatalf("floor: %.4f, want %.4f", w, base*0.25)
	}
	if w := e3.LearnedWeight(DCamera); math.Abs(w-cfg.Detectors.Camera.Weight*1.5) > 1e-9 {
		t.Fatalf("cap: %.4f", w)
	}
	if w := e3.LearnedWeight(DCFSWheel); w != cfg.Detectors.CFSWheel.Weight {
		t.Fatalf("other detector changed: %.3f", w)
	}
	st := e3.Status(t0)
	if st.Detectors[2].Name != DHeater || st.Detectors[2].LearnedWeight != round(base*0.25, 4) || st.Detectors[2].FalseAlarms != 40 {
		t.Fatalf("status %+v", st.Detectors[2])
	}
}

func writeCounts(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFactorBounds(t *testing.T) {
	for _, c := range []struct {
		h, f int
		want float64
	}{{0, 0, 1}, {1, 0, 4.0 / 3}, {10, 0, 1.5}, {0, 1, 2.0 / 3}, {0, 10, 0.25}, {3, 3, 1}} {
		if got := Factor(c.h, c.f); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Factor(%d,%d) = %.4f, want %.4f", c.h, c.f, got, c.want)
		}
	}
}

func TestEvidenceValidation(t *testing.T) {
	e := New(config.DefaultFeedwatch(), "", nil)
	mm, bad := 10.0, 1.5
	for _, ev := range []Evidence{
		{Kind: "counter", MM: &mm},
		{Source: "x", Kind: "counter"},
		{Source: "x", Kind: "verdict", Verdict: "maybe"},
		{Source: "x", Kind: "verdict", Verdict: "feeding", Confidence: &bad},
		{Source: "x", Kind: "nope"},
	} {
		if err := e.Evidence(ev, t0); err == nil {
			t.Errorf("accepted %+v", ev)
		}
	}
	if err := e.Evidence(Evidence{Source: "esp32:zz", MM: &mm}, t0); err != nil {
		t.Fatal(err)
	}
	if err := e.Evidence(Evidence{Source: "esp32:zz", Kind: "verdict", Verdict: "feeding"}, t0); err == nil {
		t.Error("source changed kind")
	}
	if err := e.Evidence(Evidence{Source: "someone-else", Kind: "verdict", Verdict: "unknown"}, t0); err != nil {
		t.Fatal(err)
	}
	st := e.Status(t0.Add(3 * time.Second))
	if len(st.Sources) != 2 || st.Sources[1].Source != "someone-else" || st.Sources[0].AgeS != 3 {
		t.Fatalf("%+v", st.Sources)
	}
}

// Spec side 2026-10-17, live TPU print: at a constant 0.83 mm/s with every fan constant,
// extruder.power swung 0.0..0.66 in a 5-6 min cycle (the heater loop, not flow). At steady
// flow D3 must have no opinion, whether under heater_min_flow (2 mm3/s here) or above it
// (steady flow gives nothing to fit), and a constant commanded rate is never evidence of
// feeding: the score stays 0 with no other detector.
func TestHeaterCycleAtSteadyFlowNoOpinion(t *testing.T) {
	for _, v := range []float64{0.83, 2.0} {
		s := newSim(t, config.DefaultFeedwatch(), "")
		s.heater = true
		s.velFn = func(int) float64 { return v }
		s.powerFn = func(_ float64, sec int) float64 {
			return math.Max(0, math.Min(0.66, 0.33+0.33*math.Sin(2*math.Pi*float64(sec)/330)+s.rng.NormFloat64()*0.02))
		}
		worst := 0.0
		s.onEval = func() {
			if o := s.e.outs[DHeater]; o.C > worst {
				worst = o.C
			}
		}
		s.run(15 * 60)
		s.feeding = false // a real stall at perfectly steady commanded flow
		s.run(15 * 60)
		if worst != 0 || s.warns != 0 {
			t.Fatalf("v %.2f: heater confidence reached %.2f, warns %d; %+v", v, worst, s.warns, s.e.Status(s.now).Heater)
		}
		for _, w := range s.e.Status(s.now).History {
			if w.Raw != 0 {
				t.Fatalf("v %.2f: steady commanded flow gave a score %+v", v, w)
			}
		}
		if d := s.det(DHeater); !strings.Contains(d.Note, "fitting") && !strings.Contains(d.Note, "no opinion") {
			t.Fatalf("v %.2f: note %q", v, d.Note)
		}
	}
}

// The part fan changes the heater duty a lot; as a covariate it must not read as a stop.
func TestHeaterFanCovariate(t *testing.T) {
	s := newSim(t, config.DefaultFeedwatch(), "")
	s.heater = true
	s.velFn = varyingFlow(4)
	s.fanFn = func(sec int) float64 {
		if (sec/240)%2 == 1 {
			return 1
		}
		return 0
	}
	s.run(25 * 60)
	if s.warns != 0 {
		t.Fatalf("fan steps read as a stop: %+v", s.e.Status(s.now).History)
	}
	fans := s.e.Status(s.now).Heater["fans"].(map[string]float64)
	if c, ok := fans["fan0"]; !ok || math.Abs(c-0.4) > 0.05 {
		t.Fatalf("fan0 coefficient %v (want about 0.4): %+v", fans, s.e.Status(s.now).Heater)
	}
	if _, ok := fans["hotend_fan"]; ok {
		t.Fatal("constant hotend fan fitted")
	}
	if d := s.det(DHeater); !d.Calibrated || d.E >= 0 {
		t.Fatalf("heater while feeding: %+v", d)
	}
	if fb := s.e.Status(s.now).FanFeedback; fb["fan1_speed"] != 16000.0 {
		t.Fatalf("fan_feedback %v", fb)
	}
}

// The heater loop's 5-min cycle on top of a weak real flow effect (as measured: correlation
// about 0.16) must not warn while the filament feeds.
func TestHeaterCycleWithVaryingFlowNoFalseWarn(t *testing.T) {
	for seed := int64(5); seed < 11; seed++ {
		s := newSim(t, config.DefaultFeedwatch(), "")
		s.rng = rand.New(rand.NewSource(seed))
		s.heater = true
		s.velFn = varyingFlow(seed)
		phase := float64(seed) * 40
		s.powerFn = func(lagged float64, sec int) float64 {
			return math.Max(0, math.Min(1, 0.3+0.3*math.Sin(2*math.Pi*(float64(sec)+phase)/330)+0.02*lagged+s.rng.NormFloat64()*0.05))
		}
		s.run(40 * 60)
		if s.warns != 0 {
			t.Fatalf("seed %d: heater cycle warned while feeding: %+v", seed, s.e.Status(s.now).Heater)
		}
	}
}

// On the K2, the CFS measuring_wheel only advances when the ~28 mm spring buffer refills,
// staying completely still in between. During slow first-layer features (0.2..0.5 mm/s, so
// 6..15 mm per 30 s window) bursts are 55..140 s apart; D1 must not false-alarm between
// bursts, including right after a pause/resume, and must still act when feeding really stops.
func TestCFSWheelBufferBurstsSlowPrint(t *testing.T) {
	e := New(config.DefaultFeedwatch(), "", t.Logf)
	now := t0
	used, fed, lastBurstFed := 0.0, 0.0, 0.0
	wheel := -210629.0
	scale := -1.0166
	feeding := true
	step := func(state string, v float64, secs int) (warns, acts int) {
		for i := 0; i < secs; i++ {
			now = now.Add(time.Second)
			if state == "printing" {
				used += v
				if feeding {
					fed += v
				}
				if fed-lastBurstFed >= 28.0 {
					lastBurstFed = fed
					wheel = -210629.0 + math.Round(scale*fed)
				}
			}
			res := e.Observe(Sample{
				T: now, State: state,
				FilamentUsed: used, HasUsed: true,
				Velocity: v, HasVelocity: true,
				BoxEnable: true, Wheels: map[int]float64{1: wheel},
				Filament: true, HasFilament: true,
			})
			if res.Warn {
				warns++
			}
			if res.Act {
				acts++
			}
		}
		return warns, acts
	}
	// Calibrate on initial extrusion, then slow down to 0.25..0.45 mm/s (7.5..13.5 mm / 30 s).
	if w, a := step("printing", 0.9, 5*60); w != 0 || a != 0 {
		t.Fatalf("initial feeding: warns %d acts %d", w, a)
	}
	if w, a := step("printing", 0.28, 10*60); w != 0 || a != 0 {
		t.Fatalf("slow first layer: warns %d acts %d", w, a)
	}
	// Pause and resume into slow extrusion (5.8..8.5 mm / 30 s).
	step("paused", 0, 60)
	if w, a := step("printing", 0.22, 10*60); w != 0 || a != 0 {
		t.Fatalf("slow after resume: warns %d acts %d", w, a)
	}
	// Now truly stop feeding at slow speed: once the buffer slack (>35 mm) is exhausted, act.
	feeding = false
	if _, a := step("printing", 0.4, 5*60); a != 1 {
		t.Fatalf("real stop at slow speed: acts %d, want 1", a)
	}
}
