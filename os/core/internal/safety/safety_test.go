package safety

import (
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

func snap(ps string, ext, bed float64) printer.Snapshot {
	return printer.Snapshot{
		"webhooks":    {"state": "ready"},
		"print_stats": {"state": ps, "filename": "a.gcode"},
		"extruder":    {"target": ext},
		"heater_bed":  {"target": bed},
	}
}

func cfg() config.SafetyConfig { return config.Default().Safety }

func kinds(a []Action) []string {
	var out []string
	for _, x := range a {
		out = append(out, x.Kind)
	}
	return out
}

func TestHeatersOffAfterCancel(t *testing.T) {
	m := New(cfg())
	t0 := time.Unix(0, 0)
	m.Tick(t0, snap("printing", 220, 60), false)
	if a := m.Tick(t0.Add(time.Second), snap("cancelled", 220, 60), false); len(a) != 0 {
		t.Fatalf("too early: %v", kinds(a))
	}
	a := m.Tick(t0.Add(62*time.Second), snap("cancelled", 220, 60), false)
	if len(a) != 1 || a[0].Kind != ActHeatersOff {
		t.Fatalf("want heaters off, got %v", kinds(a))
	}
	if a := m.Tick(t0.Add(63*time.Second), snap("cancelled", 220, 60), false); len(a) != 0 {
		t.Fatalf("fired twice: %v", kinds(a))
	}
}

func TestNoCancelActionOnStartup(t *testing.T) {
	c := cfg()
	c.IdleHeaterTimeoutMin = 0
	m := New(c)
	t0 := time.Unix(0, 0)
	m.Tick(t0, snap("cancelled", 200, 0), false)
	if a := m.Tick(t0.Add(5*time.Minute), snap("cancelled", 200, 0), false); len(a) != 0 {
		t.Fatalf("old cancel acted on: %v", kinds(a))
	}
}

func TestIdleTimeout(t *testing.T) {
	m := New(cfg())
	t0 := time.Unix(0, 0)
	m.Tick(t0, snap("standby", 0, 60), false)
	m.Tick(t0.Add(20*time.Minute), snap("standby", 0, 70), false) // target changed, clock restarts
	if a := m.Tick(t0.Add(45*time.Minute), snap("standby", 0, 70), false); len(a) != 0 {
		t.Fatalf("too early: %v", kinds(a))
	}
	a := m.Tick(t0.Add(51*time.Minute), snap("standby", 0, 70), false)
	if len(a) != 1 || a[0].Kind != ActHeatersOff {
		t.Fatalf("got %v", kinds(a))
	}
	// Busy (prep running) never counts as idle.
	m2 := New(cfg())
	m2.Tick(t0, snap("standby", 220, 60), true)
	if a := m2.Tick(t0.Add(2*time.Hour), snap("standby", 220, 60), true); len(a) != 0 {
		t.Fatalf("busy: %v", kinds(a))
	}
}

func TestPausedTimeout(t *testing.T) {
	m := New(cfg())
	t0 := time.Unix(0, 0)
	m.Tick(t0, snap("printing", 220, 60), false)
	m.Tick(t0.Add(time.Second), snap("paused", 220, 60), false)
	if a := m.Tick(t0.Add(59*time.Minute), snap("paused", 220, 60), false); len(a) != 0 {
		t.Fatal("too early")
	}
	a := m.Tick(t0.Add(62*time.Minute), snap("paused", 220, 60), false)
	if len(a) != 1 || a[0].Kind != ActHeatersOff {
		t.Fatalf("got %v", kinds(a))
	}
}

func TestShutdownRunoutPowerLoss(t *testing.T) {
	m := New(cfg())
	t0 := time.Unix(0, 0)
	s := snap("printing", 220, 60)
	s["filament_switch_sensor filament_sensor"] = map[string]any{"filament_detected": true}
	m.Tick(t0, s, false)
	s2 := snap("printing", 220, 60)
	s2["filament_switch_sensor filament_sensor"] = map[string]any{"filament_detected": false}
	if a := m.Tick(t0.Add(time.Second), s2, false); len(a) != 0 {
		t.Fatalf("runout raised before Klipper paused: %v", a)
	}
	s2p := snap("paused", 220, 60)
	s2p["filament_switch_sensor filament_sensor"] = map[string]any{"filament_detected": false}
	a := m.Tick(t0.Add(3*time.Second), s2p, false)
	if len(a) != 1 || a[0].Code != faults.CodeRunout {
		t.Fatalf("runout: %v", a)
	}
	s3 := snap("printing", 220, 60)
	s3["webhooks"] = map[string]any{"state": "shutdown", "state_message": "MCU 'mcu' shutdown"}
	a = m.Tick(t0.Add(2*time.Second), s3, false)
	if len(a) != 1 || a[0].Code != faults.CodeKlippyShutdown || a[0].Reason == "" {
		t.Fatalf("shutdown: %v", a)
	}
	if a = m.Tick(t0.Add(3*time.Second), s3, false); len(a) != 0 {
		t.Fatal("shutdown twice")
	}
	m2 := New(cfg())
	s4 := snap("standby", 0, 0)
	s4["print_stats"]["power_loss"] = 1.0
	a = m2.Tick(t0, s4, false)
	if len(a) != 1 || a[0].Code != faults.CodePowerLoss {
		t.Fatalf("power loss: %v", a)
	}
}

// End of file: END_PRINT cuts and retracts, the sensor goes empty, no runout. Mid-file without
// a pause: no runout either.
func TestNoFalseRunout(t *testing.T) {
	with := func(ps string, det bool, progress float64) printer.Snapshot {
		s := snap(ps, 220, 60)
		s["filament_switch_sensor filament_sensor"] = map[string]any{"filament_detected": det}
		s["virtual_sdcard"] = map[string]any{"progress": progress, "file_position": progress * 1e6, "file_size": 1e6}
		return s
	}
	t0 := time.Unix(0, 0)
	m := New(cfg())
	m.Tick(t0, with("printing", true, 0.998), false)
	for i := 1; i < 120; i++ {
		ps := "printing"
		if i > 60 {
			ps = "complete"
		}
		for _, a := range m.Tick(t0.Add(time.Duration(i)*time.Second), with(ps, false, 0.999), false) {
			if a.Code == faults.CodeRunout {
				t.Fatalf("runout during END_PRINT at %d s", i)
			}
		}
	}
	m2 := New(cfg())
	m2.Tick(t0, with("printing", true, 0.5), false)
	for i := 1; i < 120; i++ {
		for _, a := range m2.Tick(t0.Add(time.Duration(i)*time.Second), with("printing", false, 0.5), false) {
			if a.Code == faults.CodeRunout {
				t.Fatalf("runout without a pause at %d s", i)
			}
		}
	}
	// Busy (k2core unload or cut): ignored even mid-file.
	m3 := New(cfg())
	m3.Tick(t0, with("printing", true, 0.5), true)
	m3.Tick(t0.Add(time.Second), with("printing", false, 0.5), true)
	if a := m3.Tick(t0.Add(2*time.Second), with("paused", false, 0.5), true); len(a) != 0 {
		t.Fatalf("busy: %v", a)
	}
}
