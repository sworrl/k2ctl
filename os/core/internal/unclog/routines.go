package unclog

import (
	"context"
	"fmt"
	"math"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// Stock macros the routines use (STATUS.md facts, 2026-10-17). All need the printer homed.
const (
	GcodePurgePos = "BOX_GO_TO_EXTRUDE_POS"
	GcodeCut      = "BOX_MOVE_TO_CUT"
	GcodeWipe     = "BOX_NOZZLE_CLEAN"
	// GcodeUnlock releases every motor (Klipper M84); the axes are unhomed after it.
	GcodeUnlock = "M84"
)

// Params are a routine's arguments.
type Params struct {
	Material config.UnclogMaterial
	MM       float64 // purge length; 0: the configured default
	Speed    float64 // pull-out retract speed; 0: the configured default
}

// Spec describes a routine before it starts.
type Spec struct {
	Name  string
	Steps []string
	// NeedsHomed: the routine moves the head with stock macros.
	NeedsHomed bool
	// NeedsPull: the material must have a cold-pull temperature.
	NeedsPull bool
	Body      func(ctx context.Context, r *Run) error
}

// Build returns the routine's steps and body.
func (e *Engine) Build(name string, p Params) (Spec, error) {
	c := e.Cfg
	m := p.Material
	switch name {
	case PullOut:
		speed := p.Speed
		if speed <= 0 {
			speed = c.PullSpeedMMS
		}
		return Spec{Name: name, Steps: []string{"heat", "push", "pull", "check"}, Body: func(ctx context.Context, r *Run) error {
			return pullOut(r, c, m, speed)
		}}, nil
	case Purge:
		mm := p.MM
		if mm <= 0 {
			mm = c.PurgeMM
		}
		if mm < 1 || mm > 150 {
			return Spec{}, fmt.Errorf("purge length must be 1..150 mm")
		}
		return Spec{Name: name, Steps: []string{"chute", "heat", "purge", "wipe"}, NeedsHomed: true, Body: func(ctx context.Context, r *Run) error {
			return purge(r, m, mm)
		}}, nil
	case ColdPull:
		if m.PullC <= 0 {
			return Spec{}, fmt.Errorf("%s has no cold pull (it stretches): use pull out", m.Name)
		}
		return Spec{Name: name, Steps: []string{"heat", "push", "cool", "pull", "check"}, NeedsPull: true, Body: func(ctx context.Context, r *Run) error {
			return coldPull(r, c, m)
		}}, nil
	case Cut:
		return Spec{Name: name, Steps: []string{"confirm", "cut"}, NeedsHomed: true, Body: func(ctx context.Context, r *Run) error {
			r.Step("confirm", "")
			a, err := r.Ask("Move the head to the cutter and cut the filament?", AnsCut, AnsCancel)
			if err != nil {
				return err
			}
			if a != AnsCut {
				return nil
			}
			r.Step("cut", "moving to the cutter")
			if err := r.Script(GcodeCut); err != nil {
				return err
			}
			r.Progress(1, "cut")
			return nil
		}}, nil
	case CoolDown:
		return Spec{Name: name, Steps: []string{"fan", "cool", "fan_off"}, Body: func(ctx context.Context, r *Run) error {
			r.Step("fan", "nozzle off, part fan 100 %")
			if err := r.Heat(0); err != nil {
				return err
			}
			if err := r.Fan(true); err != nil {
				return err
			}
			r.Step("cool", fmt.Sprintf("until under %.0f C", c.CoolDownC))
			if err := r.CoolTo(c.CoolDownC - 0.01); err != nil {
				return err
			}
			r.Step("fan_off", "")
			return r.Fan(false)
		}}, nil
	}
	return Spec{}, fmt.Errorf("unknown routine %q (pull_out, purge, cold_pull, cut, cool_down)", name)
}

// heatFor heats to c unless the nozzle already holds a target at least that high and is there.
func heatFor(r *Run, c float64) error {
	r.Step("heat", fmt.Sprintf("to %.0f C", c))
	return r.HeatAndWait(c)
}

func pullOut(r *Run, c config.UnclogConfig, m config.UnclogMaterial, speed float64) error {
	if err := heatFor(r, m.HotC); err != nil {
		return err
	}
	r.Step("push", fmt.Sprintf("%.0f mm", c.PullPushMM))
	if c.PullPushMM > 0 {
		if _, err := r.Move(c.PullPushMM, speed, nil); err != nil {
			return err
		}
	}
	for {
		r.Step("pull", "")
		if err := pullPass(r, c, speed); err != nil {
			return err
		}
		r.Step("check", "")
		a, err := r.Ask("Is the filament out of the toolhead?", AnsDone, AnsAgain, AnsCancel)
		if err != nil {
			return err
		}
		if a != AnsAgain {
			return nil
		}
	}
}

// pullPass retracts until pull_after_clear_mm past the point where the toolhead sensor
// cleared, or pull_max_mm, or the user says done.
func pullPass(r *Run, c config.UnclogConfig, speed float64) error {
	r.Show("Pull the filament gently from the top while it backs out.", false, AnsDone, AnsCancel)
	defer r.Clear()
	clearedAt := -1.0
	if det, known := r.e.M.Sensor(); known && !det {
		clearedAt = 0
	}
	slipped := false
	moved, err := r.Move(-c.PullMaxMM, speed, func(moved float64) (bool, float64) {
		if a := r.Answered(); a == AnsDone {
			return true, 0
		}
		if clearedAt < 0 {
			det, known := r.e.M.Sensor()
			if known && !det {
				clearedAt = moved
				r.e.logf("toolhead sensor cleared at %.1f mm", moved)
			} else if known && c.SlipMM > 0 && moved >= c.SlipMM-1e-6 {
				// the gears turned this far and the filament never left the sensor: it is
				// not moving (wound on the gears, chewed, or stuck in the hotend)
				slipped = true
				return true, 0
			}
		}
		limit := c.PullMaxMM
		detail := fmt.Sprintf("%.0f of %.0f mm", moved, c.PullMaxMM)
		if clearedAt >= 0 {
			limit = math.Min(limit, clearedAt+c.PullAfterClearMM)
			detail = fmt.Sprintf("%.0f mm, sensor clear at %.0f mm", moved, clearedAt)
		}
		r.Progress(0.2+0.7*moved/limit, detail)
		return false, limit
	})
	r.e.logf("pull out: retracted %.1f mm (sensor cleared at %.1f)", moved, clearedAt)
	if err == nil && slipped {
		r.e.logf("pull out: extruder slipping, the sensor still sees filament after %.0f mm", moved)
		return fmt.Errorf("%w: the toolhead sensor still sees filament after %.0f mm of retract; the gears turn but "+
			"the filament does not move. Unlock the head and clear it by hand", ErrSlipping, moved)
	}
	return err
}

func purge(r *Run, m config.UnclogMaterial, mm float64) error {
	r.Step("chute", "moving to the purge chute")
	if err := r.Script(GcodePurgePos); err != nil {
		return err
	}
	if err := heatFor(r, m.HotC); err != nil {
		return err
	}
	r.Step("purge", fmt.Sprintf("%.0f mm at %.1f mm/s", mm, m.SlowMMS))
	if _, err := r.Move(mm, m.SlowMMS, func(moved float64) (bool, float64) {
		r.Progress(0.2+0.7*moved/mm, fmt.Sprintf("%.0f of %.0f mm", moved, mm))
		return false, 0
	}); err != nil {
		return err
	}
	r.Step("wipe", "")
	return r.Script(GcodeWipe)
}

func coldPull(r *Run, c config.UnclogConfig, m config.UnclogMaterial) error {
	for {
		if err := heatFor(r, m.HotC); err != nil {
			return err
		}
		r.Step("push", fmt.Sprintf("%.0f mm", c.ColdPushMM))
		if _, err := r.Move(c.ColdPushMM, m.SlowMMS, nil); err != nil {
			return err
		}
		r.Step("cool", fmt.Sprintf("to %.0f C, part fan on", m.PullC))
		if err := r.Heat(m.PullC); err != nil {
			return err
		}
		if err := r.Fan(true); err != nil {
			return err
		}
		if err := r.CoolTo(m.PullC); err != nil {
			return err
		}
		if err := r.Fan(false); err != nil {
			return err
		}
		r.Step("pull", fmt.Sprintf("%.0f mm", c.ColdPullMM))
		if err := coldRetract(r, c); err != nil {
			return err
		}
		r.Step("check", "")
		a, err := r.Ask("Did the filament come out with a clean tip?", AnsDone, AnsAgain, AnsCancel)
		if err != nil {
			return err
		}
		if a != AnsAgain {
			// nothing more to do at the pull temperature: nozzle off
			return r.Heat(0)
		}
	}
}

// coldRetract backs the filament out below min_extrude_temp. Klipper refuses G1 E moves
// there, so FORCE_MOVE is used; without it the extruder motor is released and the user pulls.
func coldRetract(r *Run, c config.UnclogConfig) error {
	r.Show("Pull firmly now.", false, AnsCancel)
	defer r.Clear()
	if c.ColdPullMove == "force_move" {
		moved := 0.0
		seg := Segments(-c.ColdPullMM, c.ColdPullSpeedMMS, c.SegmentS)
		var ferr error
		for _, d := range seg {
			if err := r.Err(); err != nil {
				return err
			}
			ferr = r.Script(fmt.Sprintf("FORCE_MOVE STEPPER=extruder DISTANCE=%.3f VELOCITY=%.1f", d, c.ColdPullSpeedMMS))
			if ferr != nil {
				break
			}
			moved += -d
			r.e.mu.Lock()
			r.e.st.MovedMM += d
			r.e.mu.Unlock()
			r.Progress(0.6+0.3*moved/c.ColdPullMM, fmt.Sprintf("%.0f of %.0f mm", moved, c.ColdPullMM))
		}
		if ferr == nil {
			return nil
		}
		r.e.logf("FORCE_MOVE refused (%v): releasing the extruder motor instead", ferr)
	}
	if err := r.Script("SET_STEPPER_ENABLE STEPPER=extruder ENABLE=0"); err != nil {
		return err
	}
	a, err := r.Ask("The extruder motor is free: pull the filament out firmly by hand, then press Done.", AnsDone, AnsCancel)
	if err != nil {
		return err
	}
	_ = a
	return nil
}
