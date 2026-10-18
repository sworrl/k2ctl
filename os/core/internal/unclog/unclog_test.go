package unclog

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// fakeMachine records gcode and simulates the heater and the toolhead sensor.
type fakeMachine struct {
	mu      sync.Mutex
	scripts []string
	temp    float64
	target  float64
	sensor  bool
	// heatInstant: M104 above the current temperature reaches it at once; coolInstant the
	// same for a lower target.
	heatInstant, coolInstant bool
	// extruded: the sum of G1 E moves (retract negative).
	extruded float64
	// clearAfter: the sensor goes empty once this many mm have been retracted (0: never).
	clearAfter float64
	// delay per script (to give a stop something to interrupt).
	delay   time.Duration
	failOn  string
	onCalls func(g string)
}

func (f *fakeMachine) Script(ctx context.Context, g string) error {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	f.scripts = append(f.scripts, g)
	if strings.HasPrefix(g, "M104 S") {
		t, _ := strconv.ParseFloat(strings.TrimPrefix(g, "M104 S"), 64)
		f.target = t
		if (t > f.temp && f.heatInstant) || (t < f.temp && f.coolInstant) {
			f.temp = t
		}
		if t == 0 && f.coolInstant {
			f.temp = 25
		}
	}
	if strings.HasPrefix(g, "G1 E") {
		var d, feed float64
		fmt.Sscanf(g, "G1 E%f F%f", &d, &feed)
		f.extruded += d
		if f.clearAfter > 0 && -f.extruded >= f.clearAfter {
			f.sensor = false
		}
	}
	fail := f.failOn != "" && strings.HasPrefix(g, f.failOn)
	cb := f.onCalls
	f.mu.Unlock()
	if cb != nil {
		cb(g)
	}
	if fail {
		return fmt.Errorf("Unknown command:\"%s\"", strings.Fields(g)[0])
	}
	return nil
}

func (f *fakeMachine) Nozzle() (float64, float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.temp, f.target, true
}

func (f *fakeMachine) Sensor() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sensor, true
}

func (f *fakeMachine) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.scripts...)
}

func (f *fakeMachine) setTemp(t float64) {
	f.mu.Lock()
	f.temp = t
	f.mu.Unlock()
}

func (f *fakeMachine) moved() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.extruded
}

func newEngine(m *fakeMachine) *Engine {
	return &Engine{Cfg: config.Default().Unclog, M: m, Poll: 5 * time.Millisecond}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func finished(t *testing.T, e *Engine) Status {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Wait(ctx); err != nil {
		t.Fatalf("operation did not finish: %v", err)
	}
	return e.Status()
}

func pla() config.UnclogMaterial { m, _ := config.Default().Unclog.Material("PLA"); return m }

func TestSegments(t *testing.T) {
	// 150 mm at 8 mm/s, 5 s cap: 40 mm pieces.
	got := Segments(150, 8, 5)
	if len(got) != 4 || got[0] != 40 || math.Abs(got[3]-30) > 1e-9 {
		t.Fatalf("150 @ 8: %v", got)
	}
	got = Segments(-7, 0.5, 5)
	if len(got) != 3 || got[0] != -2.5 || math.Abs(got[2]+2) > 1e-9 {
		t.Fatalf("-7 @ 0.5: %v", got)
	}
	for _, sp := range []float64{0.5, 1, 3, 6, 8} {
		sum := 0.0
		for _, d := range Segments(100, sp, 5) {
			if math.Abs(d)/sp > 5+1e-9 {
				t.Fatalf("segment %.2f mm at %.1f mm/s is over 5 s", d, sp)
			}
			sum += d
		}
		if math.Abs(sum-100) > 1e-9 {
			t.Fatalf("sum %v", sum)
		}
	}
	if g := ExtrudeGcode(-2.5, 2); g != "G1 E-2.500 F120\nM400" {
		t.Fatal(g)
	}
}

// A jog runs as segments inside a saved gcode state; a stop ends it after the segment that
// runs and the heater is left alone.
func TestJogSegmentsAndStop(t *testing.T) {
	m := &fakeMachine{temp: 220, target: 220, delay: 20 * time.Millisecond}
	e := newEngine(m)
	e.Begin(context.Background(), "jog", "extrude", "", nil, func(ctx context.Context, r *Run) error {
		_, err := r.Move(100, 1, nil) // 20 segments of 5 mm
		return err
	})
	waitFor(t, "two segments", func() bool { return m.moved() >= 10 })
	e.Stop("test")
	st := finished(t, e)
	if st.State != "cancelled" {
		t.Fatalf("state %s", st.State)
	}
	s := m.list()
	if s[0] != SaveState || s[len(s)-1] != RestoreState {
		t.Fatalf("no save/restore around the jog: %q", s)
	}
	segs := 0
	for _, g := range s {
		if strings.HasPrefix(g, "G1 E") {
			segs++
			if g != "G1 E5.000 F60\nM400" {
				t.Fatalf("segment %q", g)
			}
		}
		if strings.HasPrefix(g, "M104") {
			t.Fatalf("stop touched the heater: %q", g)
		}
	}
	if segs < 2 || segs > 4 {
		t.Fatalf("%d segments after a stop at 2 (want at most one more in flight)", segs)
	}
	if st.MovedMM != float64(segs)*5 {
		t.Fatalf("moved %.1f for %d segments", st.MovedMM, segs)
	}
}

// Pull out ends 30 mm after the toolhead sensor clears.
func TestPullOutEndsAfterSensorClears(t *testing.T) {
	m := &fakeMachine{temp: 25, sensor: true, heatInstant: true, clearAfter: 42}
	e := newEngine(m)
	spec, err := e.Build(PullOut, Params{Material: pla()})
	if err != nil {
		t.Fatal(err)
	}
	e.Begin(context.Background(), "routine", PullOut, "PLA", spec.Steps, spec.Body)
	waitFor(t, "check prompt", func() bool { p := e.Status().Prompt; return p != nil && p.Waiting })
	if err := e.Answer("", AnsDone); err != nil {
		t.Fatal(err)
	}
	st := finished(t, e)
	if st.State != "done" {
		t.Fatalf("%+v", st)
	}
	s := m.list()
	if s[0] != "M104 S210" {
		t.Fatalf("first %q", s[0])
	}
	// +5 push, then retract: sensor clears after the segment that reaches 47 (5 pushed back
	// first), then 30 more mm.
	retracted := 0.0
	for _, g := range s {
		var d, f float64
		if n, _ := fmt.Sscanf(g, "G1 E%f F%f", &d, &f); n == 2 {
			if d < 0 {
				retracted -= d
				if f != 120 {
					t.Fatalf("retract at F%v, want 2 mm/s", f)
				}
			}
		}
	}
	// net retract when the sensor cleared: 42 => retracted 47 including the push; the clear is
	// seen after the 10 mm segment ending at 50, so the end is 50+30 = 80
	if retracted != 80 {
		t.Fatalf("retracted %.1f mm, want 80 (cleared at 50 + 30)", retracted)
	}
}

// Pull out stops at 150 mm when the sensor never clears and the slip check is off.
func TestPullOutStopsAt150(t *testing.T) {
	m := &fakeMachine{temp: 25, sensor: true, heatInstant: true}
	e := newEngine(m)
	e.Cfg.SlipMM = 0
	spec, _ := e.Build(PullOut, Params{Material: pla()})
	e.Begin(context.Background(), "routine", PullOut, "PLA", spec.Steps, spec.Body)
	waitFor(t, "check prompt", func() bool { p := e.Status().Prompt; return p != nil && p.Waiting })
	if got := m.moved(); got != 5-150 {
		t.Fatalf("net %.1f, want -145 (5 pushed, 150 pulled)", got)
	}
	e.Answer("", AnsCancel)
	if st := finished(t, e); st.State != "cancelled" {
		t.Fatal(st.State)
	}
}

// Cold pull waits for the pull temperature with the part fan on, then pulls, and the fan is
// off afterwards.
func TestColdPullWaitsForPullTemp(t *testing.T) {
	m := &fakeMachine{temp: 25, sensor: true, heatInstant: true}
	e := newEngine(m)
	spec, _ := e.Build(ColdPull, Params{Material: pla()})
	e.Begin(context.Background(), "routine", ColdPull, "PLA", spec.Steps, spec.Body)
	waitFor(t, "cooling", func() bool { return e.Status().Step == "cool" && e.Status().FanOn })
	time.Sleep(50 * time.Millisecond)
	for _, g := range m.list() {
		if strings.HasPrefix(g, "FORCE_MOVE") {
			t.Fatal("pulled before the nozzle cooled")
		}
	}
	if !strings.Contains(strings.Join(m.list(), "|"), "M104 S90|"+FanOn) {
		t.Fatalf("pull temperature and fan: %q", m.list())
	}
	m.setTemp(95)
	time.Sleep(30 * time.Millisecond)
	if e.Status().Step != "cool" {
		t.Fatal("95 C is not the pull temperature")
	}
	m.setTemp(90)
	waitFor(t, "check prompt", func() bool { p := e.Status().Prompt; return p != nil && p.Waiting })
	all := strings.Join(m.list(), "|")
	if !strings.Contains(all, FanOff+"|FORCE_MOVE STEPPER=extruder DISTANCE=-25.000 VELOCITY=5.0|FORCE_MOVE STEPPER=extruder DISTANCE=-25.000") {
		t.Fatalf("fan off then a 50 mm force-move pull: %s", all)
	}
	e.Answer("", AnsDone)
	if st := finished(t, e); st.State != "done" || st.FanOn {
		t.Fatalf("%+v", st)
	}
	if s := m.list(); s[len(s)-2] != "M104 S0" {
		t.Fatalf("nozzle not off at the end: %q", s)
	}
}

// Without FORCE_MOVE the extruder motor is released and the user pulls by hand.
func TestColdPullFallback(t *testing.T) {
	m := &fakeMachine{temp: 25, heatInstant: true, coolInstant: true, failOn: "FORCE_MOVE"}
	e := newEngine(m)
	spec, _ := e.Build(ColdPull, Params{Material: pla()})
	e.Begin(context.Background(), "routine", ColdPull, "PLA", spec.Steps, spec.Body)
	waitFor(t, "hand prompt", func() bool {
		p := e.Status().Prompt
		return p != nil && strings.Contains(p.Text, "motor is free")
	})
	if !strings.Contains(strings.Join(m.list(), "|"), "SET_STEPPER_ENABLE STEPPER=extruder ENABLE=0") {
		t.Fatal(m.list())
	}
	e.Answer("", AnsCancel)
	finished(t, e)
}

func TestColdPullRefusedForTPU(t *testing.T) {
	e := newEngine(&fakeMachine{})
	tpu, _ := config.Default().Unclog.Material("tpu")
	if _, err := e.Build(ColdPull, Params{Material: tpu}); err == nil || !strings.Contains(err.Error(), "pull out") {
		t.Fatalf("want a refusal pointing at pull out: %v", err)
	}
}

// Cancel at a prompt ends the routine, and a fan it turned on goes off.
func TestCancelAtPrompt(t *testing.T) {
	m := &fakeMachine{}
	e := newEngine(m)
	spec, _ := e.Build(Cut, Params{Material: pla()})
	e.Begin(context.Background(), "routine", Cut, "PLA", spec.Steps, spec.Body)
	waitFor(t, "confirm", func() bool { return e.Status().Prompt != nil })
	p := e.Status().Prompt
	if err := e.Answer(p.ID, "again"); err == nil {
		t.Fatal("again is not a button here")
	}
	if err := e.Answer("p-999", AnsCancel); err == nil {
		t.Fatal("stale prompt id accepted")
	}
	if err := e.Answer(p.ID, AnsCancel); err != nil {
		t.Fatal(err)
	}
	st := finished(t, e)
	if st.State != "cancelled" || st.Prompt != nil {
		t.Fatalf("%+v", st)
	}
	for _, g := range m.list() {
		if g == GcodeCut {
			t.Fatal("cut after cancel")
		}
	}

	// Cool down cancelled while waiting: the fan goes off.
	m2 := &fakeMachine{temp: 200}
	e2 := newEngine(m2)
	spec, _ = e2.Build(CoolDown, Params{Material: pla()})
	e2.Begin(context.Background(), "routine", CoolDown, "PLA", spec.Steps, spec.Body)
	waitFor(t, "cooling", func() bool { return e2.Status().Step == "cool" })
	e2.Stop("test")
	st = finished(t, e2)
	if s := m2.list(); s[len(s)-1] != FanOff || st.FanOn {
		t.Fatalf("fan left on after cancel: %q", s)
	}
}

func TestCoolDownEnds(t *testing.T) {
	m := &fakeMachine{temp: 200}
	e := newEngine(m)
	spec, _ := e.Build(CoolDown, Params{})
	e.Begin(context.Background(), "routine", CoolDown, "", spec.Steps, spec.Body)
	waitFor(t, "cooling", func() bool { return e.Status().Step == "cool" })
	m.setTemp(60)
	time.Sleep(30 * time.Millisecond)
	if e.Status().Step != "cool" {
		t.Fatal("60 C is not under 60")
	}
	m.setTemp(59)
	st := finished(t, e)
	if got := strings.Join(m.list(), "|"); got != "M104 S0|"+FanOn+"|"+FanOff || st.State != "done" {
		t.Fatalf("%s %s", got, st.State)
	}
}

// The watchdog runs only while nothing moves, and disarms when the target goes to 0.
func TestWatchdog(t *testing.T) {
	now := time.Unix(1000, 0)
	e := newEngine(&fakeMachine{})
	e.Now = func() time.Time { return now }
	if e.CheckWatchdog(now, 200) {
		t.Fatal("not armed yet")
	}
	e.Arm(true)
	now = now.Add(14 * time.Minute)
	if e.CheckWatchdog(now, 200) {
		t.Fatal("fired early")
	}
	e.Touch()
	now = now.Add(14 * time.Minute)
	if e.CheckWatchdog(now, 200) {
		t.Fatal("touch must restart it")
	}
	now = now.Add(time.Minute + time.Second)
	if !e.CheckWatchdog(now, 200) {
		t.Fatal("did not fire after 15 min")
	}
	if e.CheckWatchdog(now.Add(time.Hour), 200) {
		t.Fatal("fires once")
	}
	e.Arm(true)
	e.CheckWatchdog(now, 0)
	if _, armed := e.Watchdog(now); armed {
		t.Fatal("target 0 must disarm")
	}
}

// Pull out stops after unclog.slip_mm (60) when the toolhead sensor never clears: the gears
// turn, the filament does not move. The run fails with "extruder slipping" and offers Unlock
// head and the hand guide; the heater stays on and no check prompt is asked.
func TestPullOutSlipping(t *testing.T) {
	m := &fakeMachine{temp: 25, sensor: true, heatInstant: true}
	e := newEngine(m)
	spec, _ := e.Build(PullOut, Params{Material: pla()})
	e.Begin(context.Background(), "routine", PullOut, "PLA", spec.Steps, spec.Body)
	st := finished(t, e)
	if st.State != "failed" || !st.Slipping || !strings.Contains(st.Error, "extruder slipping") {
		t.Fatalf("%+v", st)
	}
	if strings.Join(st.Offer, ",") != OfferUnlock+","+OfferGuide {
		t.Fatalf("offer %v", st.Offer)
	}
	if got := m.moved(); got != 5-60 {
		t.Fatalf("net %.1f, want -55 (5 pushed, 60 pulled)", got)
	}
	for _, g := range m.list() {
		if g == "M104 S0" {
			t.Fatal("slipping must leave the heater on for the hand guide")
		}
	}
	// a new operation clears the offer
	e.Begin(context.Background(), "jog", "extrude", "", []string{"extrude"}, func(ctx context.Context, r *Run) error { return nil })
	if st := finished(t, e); st.Slipping || len(st.Offer) != 0 {
		t.Fatalf("offer kept: %+v", st)
	}
}

// A sensor that clears before slip_mm is not slipping, even when it clears late.
func TestPullOutClearsBeforeSlip(t *testing.T) {
	m := &fakeMachine{temp: 25, sensor: true, heatInstant: true, clearAfter: 52}
	e := newEngine(m)
	spec, _ := e.Build(PullOut, Params{Material: pla()})
	e.Begin(context.Background(), "routine", PullOut, "PLA", spec.Steps, spec.Body)
	waitFor(t, "check prompt", func() bool { p := e.Status().Prompt; return p != nil && p.Waiting })
	e.Answer("", AnsDone)
	if st := finished(t, e); st.State != "done" || st.Slipping {
		t.Fatalf("%+v", st)
	}
}
