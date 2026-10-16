package light

import (
	"math"
	"sync"
	"time"
)

// IdleOff is the chamber light's idle-off timer. It only decides; the caller feeds it one
// observation a second (Update) and fades the light off when Update says so. The light counts
// as idle when no print is running or paused and the pin's value is above 0. The value comes
// from Moonraker's object status, so a light turned on by anyone (k2ctl, the screen, a macro,
// the console) starts the timer, not only k2core's own fades.
type IdleOff struct {
	// After is the idle time before the light goes off. 0 or less disables the timer.
	After time.Duration
	// Settle is how long the idle-off fade may take before the timer starts over (the fade
	// failed or the pin never reported 0). Defaults to 30 s.
	Settle time.Duration

	mu       sync.Mutex
	deadline time.Time // zero: no timer running
	last     float64
	lastOK   bool
	firing   bool
	firedAt  time.Time
}

// dutyEps is below the 3-decimal step of SET_PIN, so a reported change is a real change.
const dutyEps = 0.0005

func (t *IdleOff) settle() time.Duration {
	if t.Settle <= 0 {
		return 30 * time.Second
	}
	return t.Settle
}

// Update takes one observation: idle is true when no print is running or paused (and nothing
// else holds the light), duty is the pin's value and known says whether it was reported. It
// returns true exactly once per timeout, when the light should be faded off now.
//
// The timer starts when the light is on while idle, whichever came first, and restarts when
// the value changes (a new level). It stops when the light goes off, the value becomes
// unknown, or idle ends (a print starts). While the idle-off fade runs, falling values are
// that fade and are ignored; a rising value is someone turning the light on and restarts the
// timer.
func (t *IdleOff) Update(now time.Time, idle bool, duty float64, known bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, prevOK := t.last, t.lastOK
	t.last, t.lastOK = duty, known
	if t.After <= 0 || !idle || !known || duty <= 0 {
		t.deadline, t.firing = time.Time{}, false
		return false
	}
	if t.firing {
		if (prevOK && duty > prev+dutyEps) || now.Sub(t.firedAt) >= t.settle() {
			t.firing = false
			t.deadline = now.Add(t.After)
		}
		return false
	}
	if t.deadline.IsZero() || !prevOK || math.Abs(duty-prev) > dutyEps {
		t.deadline = now.Add(t.After)
		return false
	}
	if now.Before(t.deadline) {
		return false
	}
	t.deadline = time.Time{}
	t.firing, t.firedAt = true, now
	return true
}

// Remaining is the time left on the timer, and false when no timer is running.
func (t *IdleOff) Remaining(now time.Time) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.deadline.IsZero() {
		return 0, false
	}
	return max(0, t.deadline.Sub(now)), true
}
