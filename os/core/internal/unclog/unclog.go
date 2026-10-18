// Package unclog runs the heat-and-unclog mode (STATUS.md change request 2026-10-17): extruder
// jogs cut into short segments, toolhead positions, and the routines (pull out, purge, cold
// pull, cut, cool down) as steps with progress and prompts that wait for the user. One
// operation runs at a time. The engine only sends gcode through Machine and reads the nozzle
// and the toolhead filament sensor from it; the agent methods, the print-state guards and the
// heater watchdog's action live in the service (internal/core/unclog.go).
package unclog

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// Machine is what the engine drives.
type Machine interface {
	// Script runs gcode and returns when Klipper has run it (segments end in M400).
	Script(ctx context.Context, gcode string) error
	// Nozzle is the extruder's temperature and target; ok false when not reported.
	Nozzle() (temp, target float64, ok bool)
	// Sensor is the toolhead filament switch; known false when not reported.
	Sensor() (detected, known bool)
}

// Prompt is a question the running routine waits on (or shows while it moves).
type Prompt struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Buttons []string `json:"buttons"`
	// Waiting is true when the routine is stopped until an answer comes; false when the
	// prompt only guides the user while the routine keeps moving (pull out's "pull gently").
	Waiting bool `json:"waiting"`
}

// Status is k2core_status.unclog's operation part.
type Status struct {
	// State: idle, running, done, failed, cancelled.
	State    string     `json:"state"`
	Kind     string     `json:"kind"` // jog, move, home, heat, routine; "" before the first
	Name     string     `json:"name"` // jog: extrude/retract; move: purge/access; routine name
	Material string     `json:"material"`
	Step     string     `json:"step"`
	Steps    []string   `json:"steps"`
	Progress float64    `json:"progress"` // 0..1 of the whole operation
	Detail   string     `json:"detail"`
	Prompt   *Prompt    `json:"prompt"`
	Error    string     `json:"error"`
	MovedMM  float64    `json:"moved_mm"` // filament moved by this operation, + extrude
	FanOn    bool       `json:"fan_on"`
	Started  *time.Time `json:"started,omitempty"`
	// Slipping: pull out stopped because the toolhead sensor never cleared (ErrSlipping).
	Slipping bool `json:"slipping"`
	// Offer lists what the screen should offer after the operation ended: "unlock_head"
	// (k2core_unclog_unlock) and "hand_guide" (the hand-clearing guide). Empty otherwise.
	Offer []string `json:"offer"`
}

// Routine names.
const (
	PullOut  = "pull_out"
	Purge    = "purge"
	ColdPull = "cold_pull"
	Cut      = "cut"
	CoolDown = "cool_down"
)

// Routines lists the routine names in screen order.
var Routines = []string{PullOut, Purge, ColdPull, Cut, CoolDown}

// What Status.Offer can hold.
const (
	OfferUnlock = "unlock_head"
	OfferGuide  = "hand_guide"
)

// Answers a prompt can offer.
const (
	AnsDone   = "done"
	AnsAgain  = "again"
	AnsCancel = "cancel"
	AnsCut    = "cut"
)

var (
	ErrBusy = errors.New("another heat-and-unclog operation is running: stop it first")
	// ErrSlipping: pull out retracted unclog.slip_mm and the toolhead sensor still saw filament.
	ErrSlipping  = errors.New("extruder slipping")
	errStopped   = errors.New("stopped")
	errCancelled = errors.New("cancelled")
)

// Engine runs one operation at a time.
type Engine struct {
	Cfg      config.UnclogConfig
	M        Machine
	Log      func(format string, a ...any)
	OnChange func()
	Now      func() time.Time
	// Poll is the temperature-wait poll interval (250 ms when 0).
	Poll time.Duration

	mu        sync.Mutex
	st        Status
	cancel    context.CancelCauseFunc
	answers   chan string
	promptSeq int
	running   bool
	done      chan struct{}

	// watchdog
	armed    bool
	lastSeen time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logf(format string, a ...any) {
	if e.Log != nil {
		e.Log("unclog: "+format, a...)
	}
}

func (e *Engine) changed() {
	if e.OnChange != nil {
		e.OnChange()
	}
}

// Status copies the operation state.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.st
	if st.State == "" {
		st.State = "idle"
	}
	st.Steps = append([]string{}, e.st.Steps...)
	st.Offer = append([]string{}, e.st.Offer...)
	if e.st.Prompt != nil {
		p := *e.st.Prompt
		p.Buttons = append([]string{}, p.Buttons...)
		st.Prompt = &p
	}
	return st
}

// Busy reports a running operation.
func (e *Engine) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Running returns the kind and name of the running operation, "" when none.
func (e *Engine) Running() (kind, name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return "", ""
	}
	return e.st.Kind, e.st.Name
}

// Touch records user activity for the heater watchdog (a command or a prompt answer).
func (e *Engine) Touch() {
	e.mu.Lock()
	e.lastSeen = e.now()
	e.mu.Unlock()
}

// Arm marks the nozzle as heated through this mode (target > 0) or not.
func (e *Engine) Arm(on bool) {
	e.mu.Lock()
	e.armed = on
	e.lastSeen = e.now()
	e.mu.Unlock()
}

// Watchdog returns the time left before the idle heater-off, and whether it is armed. The
// clock only runs while nothing moves: no operation, or one waiting at a prompt.
func (e *Engine) Watchdog(now time.Time) (time.Duration, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.armed || e.Cfg.IdleOffMin <= 0 {
		return 0, false
	}
	if e.running && (e.st.Prompt == nil || !e.st.Prompt.Waiting) {
		// moving or heating on its own: that is activity
		e.lastSeen = now
	}
	left := time.Duration(e.Cfg.IdleOffMin)*time.Minute - now.Sub(e.lastSeen)
	if left < 0 {
		left = 0
	}
	return left, true
}

// CheckWatchdog runs once a second with the nozzle target. It disarms when the target is 0
// (turned off by anyone) and returns true once when the heater must go off.
func (e *Engine) CheckWatchdog(now time.Time, target float64) bool {
	if target <= 0 {
		e.mu.Lock()
		e.armed = false
		e.mu.Unlock()
		return false
	}
	left, armed := e.Watchdog(now)
	if !armed || left > 0 {
		return false
	}
	e.mu.Lock()
	e.armed = false
	e.mu.Unlock()
	return true
}

// Begin starts an operation in the background on root. steps are the step names shown.
func (e *Engine) Begin(root context.Context, kind, name, material string, steps []string, run func(ctx context.Context, r *Run) error) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return ErrBusy
	}
	if root == nil {
		root = context.Background()
	}
	ctx, cancel := context.WithCancelCause(root)
	now := e.now().UTC()
	e.running = true
	e.cancel = cancel
	e.answers = make(chan string, 1)
	e.done = make(chan struct{})
	e.lastSeen = e.now()
	e.st = Status{State: "running", Kind: kind, Name: name, Material: material, Steps: append([]string{}, steps...), Started: &now}
	done := e.done
	e.mu.Unlock()
	e.logf("%s %s started (%s) steps %v", kind, name, material, steps)
	e.changed()
	go func() {
		defer close(done)
		r := &Run{e: e, ctx: ctx}
		err := run(ctx, r)
		r.cleanup()
		e.finish(ctx, err)
	}()
	return nil
}

func (e *Engine) finish(ctx context.Context, err error) {
	e.mu.Lock()
	e.running = false
	e.cancel = nil
	e.st.Prompt = nil
	switch {
	case err == nil:
		e.st.State, e.st.Step, e.st.Progress = "done", "", 1
	case ctx.Err() != nil:
		e.st.State = "cancelled"
		e.st.Error = context.Cause(ctx).Error()
	default:
		e.st.State = "failed"
		e.st.Error = err.Error()
		if errors.Is(err, ErrSlipping) {
			e.st.Slipping = true
			e.st.Offer = []string{OfferUnlock, OfferGuide}
		}
	}
	st := e.st
	e.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		e.logf("%s %s failed at %s: %v", st.Kind, st.Name, st.Step, err)
	} else {
		e.logf("%s %s %s (moved %.1f mm)", st.Kind, st.Name, st.State, st.MovedMM)
	}
	e.changed()
}

// Stop ends the running operation after the segment that runs now; why is logged.
// Returns false when nothing runs.
func (e *Engine) Stop(why string) bool {
	e.mu.Lock()
	cancel := e.cancel
	e.mu.Unlock()
	if cancel == nil {
		return false
	}
	e.logf("stop: %s", why)
	cancel(fmt.Errorf("%w: %s", errStopped, why))
	return true
}

// Wait blocks until the running operation (if any) has finished, or ctx ends.
func (e *Engine) Wait(ctx context.Context) error {
	e.mu.Lock()
	done := e.done
	e.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Answer answers the shown prompt. "cancel" cancels the routine. id may be "" (the current
// prompt).
func (e *Engine) Answer(id, answer string) error {
	answer = strings.ToLower(strings.TrimSpace(answer))
	e.mu.Lock()
	p := e.st.Prompt
	if !e.running || p == nil {
		e.mu.Unlock()
		return errors.New("no prompt is shown")
	}
	if id != "" && id != p.ID {
		e.mu.Unlock()
		return fmt.Errorf("prompt %s is no longer shown (now %s)", id, p.ID)
	}
	ok := false
	for _, b := range p.Buttons {
		ok = ok || b == answer
	}
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("answer must be one of %v", p.Buttons)
	}
	e.lastSeen = e.now()
	cancel := e.cancel
	ch := e.answers
	e.mu.Unlock()
	e.logf("prompt %s answered %s", p.ID, answer)
	if answer == AnsCancel {
		cancel(fmt.Errorf("%w at the prompt", errCancelled))
		return nil
	}
	select {
	case ch <- answer:
	default:
	}
	return nil
}

// Segments cuts a move of mm (sign kept) at speed mm/s into pieces of at most maxS seconds.
func Segments(mm, speed, maxS float64) []float64 {
	if mm == 0 || speed <= 0 {
		return nil
	}
	sign := 1.0
	if mm < 0 {
		sign, mm = -1, -mm
	}
	step := speed * maxS
	if step <= 0 {
		step = mm
	}
	var out []float64
	for left := mm; left > 1e-6; {
		d := math.Min(step, left)
		out = append(out, sign*d)
		left -= d
	}
	return out
}

// ExtrudeGcode is one segment: a relative E move that Klipper has finished when the script
// returns.
func ExtrudeGcode(mm, speed float64) string {
	return fmt.Sprintf("G1 E%.3f F%.0f\nM400", mm, speed*60)
}

const (
	SaveState    = "SAVE_GCODE_STATE NAME=k2core_unclog\nM83"
	RestoreState = "RESTORE_GCODE_STATE NAME=k2core_unclog"
	FanOn        = "SET_PIN PIN=fan0 VALUE=255"
	FanOff       = "SET_PIN PIN=fan0 VALUE=0"
)

// HeatGcode sets the nozzle target without waiting.
func HeatGcode(c float64) string { return fmt.Sprintf("M104 S%.0f", c) }

// ---- Run: what an operation's body uses ----

// Run is handed to an operation's body.
type Run struct {
	e     *Engine
	ctx   context.Context
	saved bool
	fan   bool
}

// scriptTimeout bounds one gcode (a segment is at most segment_s, homing and the stock
// position macros take longer).
const scriptTimeout = 5 * time.Minute

// Script runs one command. It is never cut off by a stop: Klipper runs what it was sent, so
// the operation stops after it instead.
func (r *Run) Script(g string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), scriptTimeout)
	defer cancel()
	r.e.logf("gcode %s", strings.ReplaceAll(g, "\n", " | "))
	return r.e.M.Script(ctx, g)
}

// Step names the current step and logs it.
func (r *Run) Step(name, detail string) {
	r.e.mu.Lock()
	r.e.st.Step = name
	r.e.st.Detail = detail
	r.e.mu.Unlock()
	r.e.logf("step %s %s", name, detail)
	r.e.changed()
}

// Progress sets the 0..1 progress and a detail line.
func (r *Run) Progress(p float64, detail string) {
	if p < 0 {
		p = 0
	}
	if p > 1 {
		p = 1
	}
	r.e.mu.Lock()
	r.e.st.Progress = p
	if detail != "" {
		r.e.st.Detail = detail
	}
	r.e.mu.Unlock()
	r.e.changed()
}

// Err is the stop/cancel cause, nil while the operation may go on.
func (r *Run) Err() error {
	if r.ctx.Err() != nil {
		return context.Cause(r.ctx)
	}
	return nil
}

// Heat sets the nozzle target and arms the watchdog.
func (r *Run) Heat(c float64) error {
	if err := r.Script(HeatGcode(c)); err != nil {
		return err
	}
	r.e.Arm(c > 0)
	return nil
}

// Fan turns the part fan on or off; cleanup always turns it off when the run turned it on.
func (r *Run) Fan(on bool) error {
	g := FanOff
	if on {
		g = FanOn
	}
	err := r.Script(g)
	if err == nil {
		r.fan = on
		r.e.mu.Lock()
		r.e.st.FanOn = on
		r.e.mu.Unlock()
	}
	return err
}

// Move moves filament mm (+ extrude, - retract) at speed in segments. until, when set, is
// asked after every segment with the mm moved so far in this call and may end the move early
// (return true) or shorten the next segment (limit > 0: total mm for this call). Returns the
// mm moved.
func (r *Run) Move(mm, speed float64, until func(moved float64) (stop bool, limit float64)) (float64, error) {
	if !r.saved {
		if err := r.Script(SaveState); err != nil {
			return 0, err
		}
		r.saved = true
	}
	total := math.Abs(mm)
	sign := 1.0
	if mm < 0 {
		sign = -1
	}
	moved := 0.0
	step := speed * r.e.Cfg.SegmentS
	for moved < total-1e-6 {
		if err := r.Err(); err != nil {
			return moved, err
		}
		limit := total
		if until != nil {
			stop, l := until(moved)
			if stop {
				return moved, nil
			}
			if l > 0 && l < limit {
				limit = l
			}
		}
		if moved >= limit-1e-6 {
			return moved, nil
		}
		d := math.Min(step, limit-moved)
		if err := r.Script(ExtrudeGcode(sign*d, speed)); err != nil {
			return moved, err
		}
		moved += d
		r.e.mu.Lock()
		r.e.st.MovedMM += sign * d
		r.e.mu.Unlock()
		r.e.changed()
	}
	if until != nil {
		until(moved)
	}
	return moved, nil
}

// waitTemp polls the nozzle until ok(temp) or the timeout.
func (r *Run) waitTemp(what string, timeout time.Duration, ok func(t float64) bool) error {
	poll := r.e.Poll
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	last := time.Time{}
	for {
		t, _, known := r.e.M.Nozzle()
		if known && ok(t) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: nozzle still %.0f C after %s", what, t, timeout)
		}
		if time.Since(last) > time.Second {
			last = time.Now()
			r.Progress(-1, fmt.Sprintf("%s: nozzle %.0f C", what, t))
		}
		select {
		case <-r.ctx.Done():
			return context.Cause(r.ctx)
		case <-time.After(poll):
		}
	}
}

// HeatAndWait sets c and waits until the nozzle is within 3 C below it.
func (r *Run) HeatAndWait(c float64) error {
	if err := r.Heat(c); err != nil {
		return err
	}
	return r.waitTemp(fmt.Sprintf("heating to %.0f C", c), time.Duration(r.e.Cfg.HeatTimeoutS)*time.Second,
		func(t float64) bool { return t >= c-3 })
}

// CoolTo waits until the nozzle is at or below c.
func (r *Run) CoolTo(c float64) error {
	return r.waitTemp(fmt.Sprintf("cooling to %.0f C", c), time.Duration(r.e.Cfg.CoolTimeoutS)*time.Second,
		func(t float64) bool { return t <= c })
}

// Show puts up a prompt; waiting says whether the routine stops for it. Returns its id.
func (r *Run) Show(text string, waiting bool, buttons ...string) string {
	r.e.mu.Lock()
	r.e.promptSeq++
	id := fmt.Sprintf("p-%d", r.e.promptSeq)
	r.e.st.Prompt = &Prompt{ID: id, Text: text, Buttons: buttons, Waiting: waiting}
	// drain an answer left from an earlier prompt
	select {
	case <-r.e.answers:
	default:
	}
	r.e.mu.Unlock()
	r.e.logf("prompt %s: %s %v", id, text, buttons)
	r.e.changed()
	return id
}

// Clear removes the prompt.
func (r *Run) Clear() {
	r.e.mu.Lock()
	r.e.st.Prompt = nil
	r.e.mu.Unlock()
	r.e.changed()
}

// Ask shows a waiting prompt and blocks for the answer (cancel ends the run).
func (r *Run) Ask(text string, buttons ...string) (string, error) {
	r.Show(text, true, buttons...)
	defer r.Clear()
	select {
	case a := <-r.e.answers:
		return a, nil
	case <-r.ctx.Done():
		return "", context.Cause(r.ctx)
	}
}

// Answered returns an answer to a non-waiting prompt, "" when none came yet.
func (r *Run) Answered() string {
	select {
	case a := <-r.e.answers:
		return a
	default:
		return ""
	}
}

func (r *Run) cleanup() {
	if r.saved {
		if err := r.Script(RestoreState); err != nil {
			r.e.logf("restore gcode state: %v", err)
		}
	}
	if r.fan {
		// a routine never leaves the part fan on: try twice
		for i := 0; i < 2; i++ {
			if err := r.Fan(false); err == nil {
				break
			} else {
				r.e.logf("part fan off: %v", err)
			}
		}
	}
}
