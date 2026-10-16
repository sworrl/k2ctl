// Package light fades the chamber light (`output_pin LED`, software PWM, value 0..1) by sending
// a series of `SET_PIN PIN=LED VALUE=<duty>` commands, about 25 a second, timed here in Go.
// It never puts G4 in the gcode stream, so a fade can't stall a print. Brightness levels are
// perceptual: duty = level^gamma (2.2), with a smoothstep ease-in-out over the ramp. A new request
// cancels the running fade and starts from the pin's current value.
package light

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

type Fader struct {
	// Send runs one gcode command. Current reads the pin's present duty (0..1).
	Send    func(ctx context.Context, gcode string) error
	Current func(ctx context.Context) (float64, error)
	// StepsPerS and Gamma default to 25 and 2.2.
	StepsPerS float64
	Gamma     float64
	// Sleep and Now are the clock; swapped in tests.
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time
	Log   func(format string, a ...any)

	mu  sync.Mutex
	cur *fade

	sentMu   sync.Mutex
	lastSent float64
	sentOK   bool
}

// fade is one running fade. err is written before done is closed.
type fade struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func (f *Fader) gamma() float64 {
	if f.Gamma <= 0 {
		return 2.2
	}
	return f.Gamma
}

// Duty is the PWM duty for a perceptual level.
func (f *Fader) Duty(level float64) float64 { return math.Pow(clamp(level), f.gamma()) }

// Level is the perceptual level for a duty.
func (f *Fader) Level(duty float64) float64 { return math.Pow(clamp(duty), 1/f.gamma()) }

// Ease is smoothstep, t^2 (3 - 2t), the same curve k2ctl uses (verified on the printer).
// A steeper cubic ease, combined with the 2.2 power, put nearly the whole visible change in
// the middle third of the ramp, so fades looked like they ended early.
func Ease(t float64) float64 {
	t = clamp(t)
	return t * t * (3 - 2*t)
}

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// Set starts a fade to level (0..1) over ramp and returns at once. ramp <= 0 sets it in one
// command. Any fade still running is stopped first, so commands never interleave.
func (f *Fader) Set(level float64, ramp time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopLocked()
	ctx, cancel := context.WithCancel(context.Background())
	fd := &fade{cancel: cancel, done: make(chan struct{})}
	f.cur = fd
	go func() {
		defer close(fd.done)
		fd.err = f.run(ctx, clamp(level), ramp)
		if fd.err != nil && ctx.Err() == nil && f.Log != nil {
			f.Log("light: fade stopped: %v", fd.err)
		}
	}()
}

// Wait blocks until the current fade ends (or ctx ends) and returns its error.
func (f *Fader) Wait(ctx context.Context) error {
	f.mu.Lock()
	fd := f.cur
	f.mu.Unlock()
	if fd == nil {
		return nil
	}
	select {
	case <-fd.done:
		return fd.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop cancels a running fade, leaving the light where it is.
func (f *Fader) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopLocked()
}

func (f *Fader) stopLocked() {
	if f.cur != nil {
		f.cur.cancel()
		<-f.cur.done
		f.cur = nil
	}
}

// setPin formats a step with 3 decimals, as k2ctl's measured-smooth fade does.
func setPin(duty float64) string { return fmt.Sprintf("SET_PIN PIN=LED VALUE=%.3f", duty) }

// StepTimeout bounds the wait for one SET_PIN reply.
const StepTimeout = 2 * time.Second

// run fades on a wall-clock schedule. Each step's duty comes from the time elapsed since the
// fade began, so the fade can never get ahead of the clock. One SET_PIN is in flight at a
// time: the next tick starts only after the previous reply, and ticks that passed while
// waiting are skipped, not queued. The last command is always the exact target.
func (f *Fader) run(ctx context.Context, target float64, ramp time.Duration) error {
	targetDuty := f.Duty(target)
	sps := f.StepsPerS
	if sps <= 0 {
		sps = 25
	}
	n := int(math.Round(ramp.Seconds() * sps))
	if n <= 1 {
		if f.Log != nil {
			f.Log("light: set duty %.3f (no ramp)", targetDuty)
		}
		return f.send(ctx, targetDuty)
	}
	// Start from the pin's real value. If it can't be read, use the last duty this fader sent;
	// if that is unknown too, set the target directly rather than fade from a guessed 0.
	startDuty, known := 0.0, false
	if f.Current != nil {
		if d, err := f.Current(ctx); err == nil {
			startDuty, known = clamp(d), true
		} else if f.Log != nil {
			f.Log("light: can't read the pin (%v)", err)
		}
	}
	if !known {
		f.sentMu.Lock()
		startDuty, known = f.lastSent, f.sentOK
		f.sentMu.Unlock()
	}
	if !known {
		if f.Log != nil {
			f.Log("light: start value unknown, set duty %.3f directly", targetDuty)
		}
		return f.send(ctx, targetDuty)
	}
	start := f.Level(startDuty)
	step := ramp / time.Duration(n)
	now := f.Now
	if now == nil {
		now = time.Now
	}
	sleep := f.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	begin := now()
	next := begin.Add(step)
	last := startDuty
	var stamps []string
	skipped := 0
	for {
		if err := sleep(ctx, next.Sub(now())); err != nil {
			return err
		}
		el := now().Sub(begin)
		if el >= ramp {
			break
		}
		duty := f.Duty(start + (target-start)*Ease(el.Seconds()/ramp.Seconds()))
		if setPin(duty) != setPin(last) {
			if err := f.send(ctx, duty); err != nil {
				return err
			}
			last = duty
			stamps = append(stamps, fmt.Sprint(el.Milliseconds()))
		}
		// Next tick strictly in the future; ticks missed while waiting for the reply are skipped.
		next = next.Add(step)
		for t := now(); !next.After(t); next = next.Add(step) {
			skipped++
		}
	}
	err := f.send(ctx, targetDuty)
	if f.Log != nil {
		f.Log("light: fade duty %.3f -> %.3f over %v: %d steps at [%s] ms, %d ticks skipped, done at %d ms",
			startDuty, targetDuty, ramp, len(stamps)+1, strings.Join(stamps, " "), skipped, now().Sub(begin).Milliseconds())
	}
	return err
}

// send runs one SET_PIN and waits for its own reply, at most StepTimeout.
func (f *Fader) send(ctx context.Context, duty float64) error {
	sctx, cancel := context.WithTimeout(ctx, StepTimeout)
	defer cancel()
	err := f.Send(sctx, setPin(duty))
	if err == nil {
		f.sentMu.Lock()
		f.lastSent, f.sentOK = duty, true
		f.sentMu.Unlock()
	}
	return err
}
