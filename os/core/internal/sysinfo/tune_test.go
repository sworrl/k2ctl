package sysinfo

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

func TestParseTune(t *testing.T) {
	notes, err := ParseTune("A4:100 C#5:50 Bb3:80 R:60 c7:200")
	if err != nil {
		t.Fatal(err)
	}
	want := []float64{440, 554.37, 233.08, 0, 2093.00}
	for i, w := range want {
		if math.Abs(notes[i].Hz-w) > 0.05 {
			t.Errorf("note %d: %.2f Hz, want %.2f", i, notes[i].Hz, w)
		}
	}
	if notes[3].Ms != 60 {
		t.Errorf("rest length %d", notes[3].Ms)
	}
	for _, bad := range []string{"", "A4", "H4:100", "A9:100", "A4:5", "A4:4000 A4:4000 A4:4000", "A4:abc"} {
		if _, err := ParseTune(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := ParseTune(config.Default().Sound.CompleteTune); err != nil {
		t.Fatalf("default tune: %v", err)
	}
	// every preset parses, fits the limit, and is reachable by name in any case
	if n, _ := ParseTune("random"); len(n) == 0 {
		t.Error("random must pick a tune")
	}
	if len(TuneNames("alert")) == 0 || len(TuneNames("complete")) == 0 {
		t.Error("kinds")
	}
	for _, name := range TuneNames("") {
		if _, err := ParseTune(name); err != nil {
			t.Errorf("preset %s: %v", name, err)
		}
	}
	if n, _ := ParseTune(" AxelF "); len(n) < 10 {
		t.Error("preset lookup by name")
	}
}

// Fit moves a tune by whole octaves into the buzzer's band; Place honours a fixed shift.
func TestFit(t *testing.T) {
	low, _ := ParseTune("F4:100 Ab4:100 C5:100") // around 400 Hz: two octaves up
	fit, oct := Fit(low)
	if oct != 3 && oct != 2 {
		t.Fatalf("octaves %d", oct)
	}
	if fit[0].Hz < BandLowHz/2 || fit[2].Hz > BandHighHz*2 {
		t.Fatalf("fitted: %.0f..%.0f Hz", fit[0].Hz, fit[2].Hz)
	}
	high, _ := ParseTune("E7:100 G7:100") // already up there: no change
	if _, oct := Fit(high); oct != 0 {
		t.Fatalf("high tune moved %d", oct)
	}
	cfg := config.SoundConfig{TuneShift: "12"}
	if out := Place(cfg, low); math.Abs(out[0].Hz-low[0].Hz*2) > 0.01 {
		t.Fatalf("fixed shift: %.1f", out[0].Hz)
	}
	cfg.TuneShift = "0"
	if out := Place(cfg, low); out[0].Hz != low[0].Hz {
		t.Fatal("shift 0 must leave the pitch")
	}
}

// The pin is toggled and left low; a disabled sound config plays nothing.
func TestTuneTogglesPin(t *testing.T) {
	old := GPIOPath
	defer func() { GPIOPath = old }()
	GPIOPath = filepath.Join(t.TempDir(), "value")
	os.WriteFile(GPIOPath, []byte("0"), 0o644)
	notes, _ := ParseTune("A6:40 R:20 A6:40")
	if err := Tune(config.SoundConfig{Enabled: true}, notes); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(GPIOPath)
	if string(b) != "0" {
		t.Fatalf("pin left %q", b)
	}
	GPIOPath = filepath.Join(t.TempDir(), "missing")
	if err := Tune(config.SoundConfig{Enabled: false}, notes); err != nil {
		t.Fatal("disabled sound must not touch the pin")
	}
	if err := Tune(config.SoundConfig{Enabled: true}, notes); err == nil {
		t.Fatal("a missing pin must be an error")
	}
}
