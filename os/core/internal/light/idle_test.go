package light

import (
	"testing"
	"time"
)

// idleRun drives an IdleOff on a virtual clock, one observation a second.
type idleRun struct {
	t     *testing.T
	io    *IdleOff
	now   time.Time
	fired int
}

func newIdleRun(t *testing.T, after time.Duration) *idleRun {
	return &idleRun{t: t, io: &IdleOff{After: after}, now: time.Unix(0, 0)}
}

// run feeds the same observation once a second for d.
func (r *idleRun) run(d time.Duration, idle bool, duty float64) {
	for end := r.now.Add(d); r.now.Before(end); r.now = r.now.Add(time.Second) {
		if r.io.Update(r.now, idle, duty, true) {
			r.fired++
		}
	}
}

func (r *idleRun) left() (time.Duration, bool) { return r.io.Remaining(r.now) }

func (r *idleRun) wantLeft(want time.Duration) {
	r.t.Helper()
	got, ok := r.left()
	if !ok || got < want-time.Second || got > want+time.Second {
		r.t.Fatalf("timer: %v %v, want about %v", got, ok, want)
	}
}

func (r *idleRun) wantNone() {
	r.t.Helper()
	if got, ok := r.left(); ok {
		r.t.Fatalf("timer running (%v left), want none", got)
	}
}

func TestIdleOffStartsWhenPrintEnds(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(time.Hour, false, 1) // printing with the light on
	r.wantNone()
	r.run(time.Second, true, 1) // print done, light still on
	r.wantLeft(10 * time.Minute)
	r.run(10*time.Minute-2*time.Second, true, 1)
	if r.fired != 0 {
		t.Fatal("fired early")
	}
	r.run(2*time.Second, true, 1)
	if r.fired != 1 {
		t.Fatalf("fired %d times at 10 min, want 1", r.fired)
	}
	r.wantNone()
	// The idle-off fade runs: falling values don't restart the timer, 0 ends it.
	for _, d := range []float64{0.9, 0.5, 0.1, 0} {
		r.run(time.Second, true, d)
		r.wantNone()
	}
	r.run(time.Hour, true, 0)
	if r.fired != 1 {
		t.Fatalf("fired %d times", r.fired)
	}
}

func TestIdleOffStartsWhenTurnedOnExternally(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(time.Hour, true, 0)
	r.wantNone()
	// Someone sets the pin (k2ctl, a macro); only the reported value tells k2core.
	r.run(time.Second, true, 0.3)
	r.wantLeft(10 * time.Minute)
	r.run(10*time.Minute, true, 0.3)
	if r.fired != 1 {
		t.Fatalf("fired %d", r.fired)
	}
}

func TestIdleOffRestartsOnLevelChange(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(5*time.Minute, true, 1)
	r.wantLeft(5 * time.Minute)
	r.run(time.Second, true, 0.4) // dimmed, still on
	r.wantLeft(10 * time.Minute)
	r.run(9*time.Minute, true, 0.4)
	if r.fired != 0 {
		t.Fatal("fired on the old deadline")
	}
	r.run(2*time.Minute, true, 0.4)
	if r.fired != 1 {
		t.Fatalf("fired %d", r.fired)
	}
}

func TestIdleOffCancelledOnPrintStart(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(9*time.Minute, true, 1)
	r.wantLeft(time.Minute)
	r.run(time.Second, false, 1) // print starts
	r.wantNone()
	r.run(2*time.Hour, false, 1)
	if r.fired != 0 {
		t.Fatal("fired while printing")
	}
	// Print over: a fresh full timer, not the minute that was left.
	r.run(time.Second, true, 1)
	r.wantLeft(10 * time.Minute)
}

func TestIdleOffNeverWhilePrintingOrPaused(t *testing.T) {
	r := newIdleRun(t, time.Minute)
	r.run(3*time.Hour, false, 1)   // printing
	r.run(3*time.Hour, false, 0.5) // paused, level changed
	if r.fired != 0 {
		t.Fatalf("fired %d times during a print", r.fired)
	}
	r.wantNone()
}

func TestIdleOffZeroDisables(t *testing.T) {
	r := newIdleRun(t, 0)
	r.run(24*time.Hour, true, 1)
	if r.fired != 0 {
		t.Fatal("fired with idle_off 0")
	}
	r.wantNone()
}

func TestIdleOffUnknownValue(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(5*time.Minute, true, 1)
	// Klipper restarts: the pin value is gone, so no timer (and no fade from a guess).
	r.io.Update(r.now, true, 0, false)
	r.wantNone()
	r.run(time.Second, true, 1)
	r.wantLeft(10 * time.Minute)
}

func TestIdleOffTurnedOnDuringFadeOff(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(10*time.Minute+time.Second, true, 1)
	if r.fired != 1 {
		t.Fatalf("fired %d", r.fired)
	}
	r.run(time.Second, true, 0.6) // the fade-off
	r.wantNone()
	r.run(time.Second, true, 1) // someone turned it back on
	r.wantLeft(10 * time.Minute)
}

func TestIdleOffRetriesAfterFailedFade(t *testing.T) {
	r := newIdleRun(t, 10*time.Minute)
	r.run(10*time.Minute+time.Second, true, 1)
	// The fade never reaches the pin: after Settle the timer starts over, it doesn't spin.
	r.run(30*time.Second, true, 1)
	if r.fired != 1 {
		t.Fatalf("fired %d", r.fired)
	}
	r.wantLeft(10 * time.Minute)
}
