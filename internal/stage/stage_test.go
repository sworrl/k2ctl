package stage

import (
	"strings"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/internal/state"
)

var t0 = time.Date(2026, 10, 17, 23, 30, 0, 0, time.UTC)

// base is an idle, reachable printer.
func base() state.Status {
	return state.Status{
		UpdatedAt: t0,
		Sources:   map[string]bool{"moonraker": true, "cxws": true},
		Temps:     map[string]state.Temp{"nozzle": {Actual: 26}, "bed": {Actual: 24}},
		Job:       state.Job{State: "standby"},
		Probe:     state.Probe{Klippy: "ready", HomedAxes: "", FirstLayer: -1, IdleState: "Idle"},
	}
}

// printing is a job in its start gcode: file position before the first layer.
func printing(mod func(*state.Status)) state.Status {
	st := base()
	st.Job = state.Job{State: "printing", File: "gasket_TPU_6h33m43s.gcode", Progress: 0.6}
	st.Probe.SDActive = true
	st.Probe.GcodeStart = 11669
	st.Probe.FirstLayer = 12009
	st.Probe.FilePos = 11810
	st.Probe.HomedAxes = "xyz"
	st.Probe.IdleState = "Printing"
	if mod != nil {
		mod(&st)
	}
	return st
}

func run(t *testing.T, st state.Status, hint string) state.Stage {
	t.Helper()
	if hint != "" {
		st.Probe.Hint, st.Probe.HintAt = hint, t0.Add(-5*time.Second)
	}
	tr := New()
	tr.Stage(st, t0.Add(-time.Minute)) // the job was seen starting a minute ago
	return tr.Stage(st, t0)
}

func TestStages(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name  string
		st    state.Status
		hint  string
		key   string
		group string
		text  string // substring
	}{
		{"connecting", state.Status{}, "", "connecting", Offline, "Connecting"},
		{"unreachable", func() state.Status { s := base(); s.Sources = map[string]bool{}; return s }(), "", "unreachable", Offline, "not answering"},
		{"klipper shutdown, moonraker up", func() state.Status {
			s := base()
			s.Sources = map[string]bool{"moonraker": false}
			s.Probe.Klippy, s.Probe.KlippyMsg = "shutdown", "MCU 'nozzle_mcu' shutdown: Timer too close\nOnce the underlying issue..."
			return s
		}(), "", "klipper_shutdown", Klipper, "Klipper shut down"},
		{"klipper startup in webhooks", func() state.Status { s := base(); s.Probe.Klippy = "startup"; return s }(), "", "klipper_startup", Klipper, "starting"},
		{"idle", base(), "", "idle", Idle, "Idle"},
		{"idle hot", func() state.Status { s := base(); s.Temps["nozzle"] = state.Temp{Actual: 182}; return s }(), "", "idle_hot", Idle, "nozzle hot 182 C"},
		{"manual nozzle heat", func() state.Status { s := base(); s.Temps["nozzle"] = state.Temp{Actual: 120, Target: 200}; return s }(), "", "heating_nozzle", Heating, "Heating nozzle 120/200 C"},
		{"heaters held", func() state.Status { s := base(); s.Temps["bed"] = state.Temp{Actual: 60, Target: 60}; return s }(), "", "holding", Heating, "bed 60 C"},
		{"cooling wait", func() state.Status { s := base(); s.Temps["nozzle"] = state.Temp{Actual: 82}; return s }(), "cooling_wait", "cooling_wait", Cooling, "82 C"},
		{"fault idle", func() state.Status {
			s := base()
			s.Probe.K2 = state.K2Core{Present: true, Faults: []state.K2Fault{{Message: "Check the extruder filament sensor and the CFS sensors."}}}
			return s
		}(), "", "fault", Fault, "Fault: Check the extruder"},
		{"macro running idle", func() state.Status { s := base(); s.Probe.IdleState = "Printing"; return s }(), "cfs_change", "macro_cfs_change", Busy, "Changing filament"},
		{"k2core prep", func() state.Status {
			s := base()
			s.Probe.K2 = state.K2Core{Present: true, Prep: state.K2Prep{Running: true, Filename: "cube.gcode", Stage: "cfs_map",
				Steps: []state.K2PrepStep{{Name: "cfs_enable", State: "done"}, {Name: "cfs_map", State: "running"}, {Name: "light", State: "pending"}, {Name: "start", State: "pending"}}}}
			return s
		}(), "", "prep", Setup, "Preparing print: mapping CFS slots (2/4)"},
		{"k2core cfs load", func() state.Status {
			s := base()
			s.Temps["nozzle"] = state.Temp{Actual: 150, Target: 240}
			s.Probe.K2 = state.K2Core{Present: true, CFSOp: state.K2CFSOp{Running: true, Action: "load", Slot: "T1A", Step: "BOX_LOAD_MATERIAL_HEATING",
				Steps: []string{"BOX_LOAD_MATERIAL_HEATING", "BOX_LOAD_MATERIAL_CUT_MATERIAL", "BOX_LOAD_MATERIAL_RETRUDE_MATERIAL", "BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL", "BOX_LOAD_MATERIAL_MATERIAL_FLUSH", "BOX_LOAD_MATERIAL_END"}}}
			return s
		}(), "", "cfs_load", Busy, "Loading filament T1A: heating (1/6)"},
		{"k2core cfs unload", func() state.Status {
			s := base()
			s.Probe.K2 = state.K2Core{Present: true, CFSOp: state.K2CFSOp{Running: true, Action: "unload", Step: "BOX_QUIT_MATERIAL", Steps: []string{"BOX_QUIT_MATERIAL"}}}
			return s
		}(), "", "cfs_unload", Busy, "Unloading filament: cutting and pulling back"},
		{"unclog routine prompt", func() state.Status {
			s := base()
			u := &state.K2Unclog{}
			u.Op.State, u.Op.Kind, u.Op.Name, u.Op.Step, u.Op.Steps, u.Op.Progress = "running", "routine", "cold_pull", "pull", []string{"heat", "push", "cool", "pull"}, 0.8
			u.Op.Prompt = &struct {
				Text    string   `json:"text"`
				Buttons []string `json:"buttons"`
				Waiting bool     `json:"waiting"`
			}{Text: "Pull firmly now", Waiting: true}
			s.Probe.K2 = state.K2Core{Present: true, Unclog: u}
			return s
		}(), "", "unclog_prompt", Busy, "Heat & unclog: Cold pull: pull"},
		{"start: homing hint", printing(nil), "homing", "homing", Setup, "Homing"},
		{"start: not homed", printing(func(s *state.Status) { s.Probe.HomedAxes = "" }), "", "homing", Setup, "Homing"},
		{"start: preheat bed", printing(func(s *state.Status) {
			s.Temps["bed"] = state.Temp{Actual: 41, Target: 50}
			s.Temps["nozzle"] = state.Temp{Actual: 140, Target: 140}
		}), "", "preheating_bed", Setup, "Preheating bed 41/50 C"},
		{"start: preheat nozzle", printing(func(s *state.Status) {
			s.Temps["bed"] = state.Temp{Actual: 50, Target: 50}
			s.Temps["nozzle"] = state.Temp{Actual: 182, Target: 230}
		}), "", "preheating_nozzle", Setup, "Preheating nozzle 182/230 C"},
		{"start: z calibration with heat in detail", printing(func(s *state.Status) {
			s.Temps["bed"] = state.Temp{Actual: 45, Target: 50}
		}), "z_calibration", "z_calibration", Setup, "Calibrating Z"},
		{"start: nozzle clean", printing(func(s *state.Status) { s.Temps["nozzle"] = state.Temp{Actual: 175, Target: 180} }), "nozzle_clean", "nozzle_clean", Setup, "Cleaning the nozzle"},
		{"start: wipe", printing(nil), "nozzle_wipe", "nozzle_wipe", Setup, "Wiping the nozzle"},
		{"start: bed mesh flag", printing(func(s *state.Status) { s.Probe.BedMeshing = true }), "", "probing_bed", Setup, "Probing bed"},
		{"start: bed mesh hint", printing(nil), "bed_mesh", "probing_bed", Setup, "Probing bed"},
		{"start: at chute", printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{115, 291, 5} }), "", "purge", Setup, "Purging at the chute"},
		{"start: purge hint, head at chute", printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{115, 291, 5} }), "purge", "purge", Setup, "Purging"},
		{"start: purge line", printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{30, -1, 0.3} }), "", "prime", Setup, "Priming"},
		{"start: generic", printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{130, 130, 5} }), "", "preparing", Setup, "Preparing to print"},
		{"start: stale hint ignored", printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{130, 130, 5} }), "", "preparing", Setup, "Preparing"},
		{"printing with layers", printing(func(s *state.Status) {
			s.Probe.FilePos = 36971
			s.Job.Layer, s.Job.TotalLayers, s.Job.Progress = 3, 22, 14.2
		}), "", "printing", Printing, "Printing layer 3/22, 14 %"},
		{"printing, layers from virtual_sdcard", printing(func(s *state.Status) {
			s.Probe.FilePos = 36971
			s.Probe.SDLayer, s.Probe.SDLayers = 1, 22
			s.Job.Progress = 1.9
		}), "", "printing", Printing, "Printing layer 1/22, 2 %"},
		{"setup by layer counter without marker", printing(func(s *state.Status) {
			s.Probe.FirstLayer = -1
			s.Probe.SDLayer, s.Probe.SDLayers = 0, 22
		}), "", "preparing", Setup, "Preparing"},
		{"paused", printing(func(s *state.Status) {
			s.Job.State = "paused"
			s.Probe.FilePos = 36971
			s.Job.Layer, s.Job.TotalLayers, s.Job.Progress = 3, 22, 14
			s.Probe.K2 = state.K2Core{Present: true, Faults: []state.K2Fault{{Message: "Filament ran out."}}}
		}), "", "paused", Paused, "Paused at layer 3/22"},
		{"cancelling by hint", printing(func(s *state.Status) { s.Probe.FilePos = 36971 }), "cancelling", "cancelling", Cancelling, "Cancelling"},
		{"complete", func() state.Status {
			s := base()
			s.Job = state.Job{State: "complete", File: "a/tray_PLA.gcode"}
			return s
		}(), "", "complete", Complete, "Print complete"},
		{"cancelled", func() state.Status { s := base(); s.Job = state.Job{State: "cancelled"}; return s }(), "", "cancelled", Cancelled, "cancelled"},
		{"error", func() state.Status {
			s := base()
			s.Job = state.Job{State: "error"}
			s.Probe.PrintMessage = "Move out of range"
			return s
		}(), "", "error", Error, "error"},
		{"light overlay", func() state.Status { s := base(); s.Probe.K2 = state.K2Core{Present: true, Light: f(1)}; return s }(), "", "idle", Idle, "Idle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := run(t, c.st, c.hint)
			if got.Key != c.key || got.Group != c.group || !strings.Contains(got.Text, c.text) {
				t.Fatalf("got key=%q group=%q text=%q detail=%q, want key=%q group=%q text~%q", got.Key, got.Group, got.Text, got.Detail, c.key, c.group, c.text)
			}
		})
	}
}

func TestShortCommandIsNotBusy(t *testing.T) {
	st := base()
	st.Probe.IdleState = "Printing"
	tr := New()
	if k := tr.Stage(st, t0).Key; k != "idle" {
		t.Fatalf("first second: %s", k)
	}
	if k := tr.Stage(st, t0.Add(5*time.Second)).Key; k != "macro" {
		t.Fatalf("after 5 s: %s", k)
	}
	st.Probe.IdleState = "Ready"
	if k := tr.Stage(st, t0.Add(6*time.Second)).Key; k != "idle" {
		t.Fatalf("done: %s", k)
	}
}

func TestOverlays(t *testing.T) {
	st := base()
	one := 1.0
	left := 300
	st.Probe.K2 = state.K2Core{Present: true, Light: &one, LightS: &left, Faults: []state.K2Fault{{Message: "x"}, {Message: "y"}}}
	st.Temps["nozzle"] = state.Temp{Actual: 120}
	got := run(t, st, "")
	if !got.Light || got.LightOffS != 300 || got.Faults != 2 || got.Fault != "x" || !got.Hot || got.NozzleC != 120 {
		t.Fatalf("overlays wrong: %+v", got)
	}
}

func TestPreheatDetailAndProgress(t *testing.T) {
	st := printing(func(s *state.Status) { s.Temps["nozzle"] = state.Temp{Actual: 115, Target: 230} })
	got := run(t, st, "")
	if got.Progress < 0.49 || got.Progress > 0.51 || !got.Setup {
		t.Fatalf("progress %v setup %v", got.Progress, got.Setup)
	}
	got = run(t, st, "z_calibration")
	if got.Key != "z_calibration" || got.Detail != "heating nozzle 115/230 C" {
		t.Fatalf("detail %q key %q", got.Detail, got.Key)
	}
}

func TestTransitions(t *testing.T) {
	tr := New()
	st := printing(func(s *state.Status) { s.Probe.FilePos = 36971; s.Job.Progress = 20 })
	now := t0
	if g := tr.Stage(st, now).Group; g != Printing {
		t.Fatalf("start: %s", g)
	}
	tr.Asked("pause")
	now = now.Add(time.Second)
	if g := tr.Stage(st, now).Group; g != Pausing {
		t.Fatalf("after pause asked: %s", g)
	}
	st.Job.State = "paused"
	now = now.Add(5 * time.Second)
	if g := tr.Stage(st, now).Group; g != Paused {
		t.Fatalf("paused: %s", g)
	}
	st.Job.State = "printing"
	now = now.Add(5 * time.Second)
	s := tr.Stage(st, now)
	if s.Group != Resuming {
		t.Fatalf("resumed: %s", s.Group)
	}
	now = now.Add(30 * time.Second)
	s = tr.Stage(st, now)
	if s.Group != Printing {
		t.Fatalf("after resume window: %s", s.Group)
	}
	if !s.Since.Equal(now) {
		t.Fatalf("since %v, want %v", s.Since, now)
	}
	tr.Asked("cancel")
	now = now.Add(time.Second)
	if g := tr.Stage(st, now).Group; g != Cancelling {
		t.Fatalf("cancel asked: %s", g)
	}
	st.Job.State = "cancelled"
	now = now.Add(5 * time.Second)
	if g := tr.Stage(st, now).Group; g != Cancelled {
		t.Fatalf("cancelled: %s", g)
	}
}

// A hint from before this job started does not leak into it.
func TestOldHintIgnored(t *testing.T) {
	st := printing(func(s *state.Status) { s.Probe.HavePos, s.Probe.Pos = true, [3]float64{130, 130, 5} })
	st.Probe.Hint, st.Probe.HintAt = "nozzle_clean", t0.Add(-10*time.Minute)
	tr := New()
	tr.Stage(st, t0.Add(-time.Minute))
	if k := tr.Stage(st, t0).Key; k != "preparing" {
		t.Fatalf("key %s", k)
	}
}
