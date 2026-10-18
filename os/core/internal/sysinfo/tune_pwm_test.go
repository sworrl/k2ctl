package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// A fake sysfs: a pwm chip with the channel already exported, and the GPIO exported the way
// beep.sh leaves it. The player must unexport the GPIO, write duty 0 / period / duty /
// enable per note, and put the GPIO back.
func TestTunePWM(t *testing.T) {
	dir := t.TempDir()
	oldChip, oldClass := PWMChip, GPIOClass
	defer func() { PWMChip, GPIOClass = oldChip, oldClass }()
	PWMChip = filepath.Join(dir, "pwmchip0")
	GPIOClass = filepath.Join(dir, "gpio")
	pwm := filepath.Join(PWMChip, "pwm"+PWMChannel)
	gpio := filepath.Join(GPIOClass, "gpio"+GPIONum)
	for _, d := range []string{pwm, gpio} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// sysfs attributes must exist to be written
	for _, f := range []string{"enable", "period", "duty_cycle", "polarity"} {
		os.WriteFile(filepath.Join(pwm, f), []byte("0"), 0o644)
	}
	for _, f := range []string{"export", "unexport"} {
		os.WriteFile(filepath.Join(GPIOClass, f), nil, 0o644)
	}
	for _, f := range []string{"direction", "value"} {
		os.WriteFile(filepath.Join(gpio, f), []byte("0"), 0o644)
	}
	cfg := config.SoundConfig{Enabled: true, TuneVolume: 25}
	notes := []Note{{Hz: 1000, Ms: 30}, {Hz: 0, Ms: 20}, {Hz: 2000, Ms: 30}}
	if err := Tune(cfg, notes); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		return strings.TrimSpace(string(b))
	}
	if got := read(filepath.Join(pwm, "period")); got != "500000" {
		t.Errorf("last period %q, want 500000 ns (2 kHz)", got)
	}
	if got := read(filepath.Join(pwm, "duty_cycle")); got != "125000" {
		t.Errorf("last duty %q, want 125000 (25 %%)", got)
	}
	if got := read(filepath.Join(pwm, "enable")); got != "0" {
		t.Errorf("pwm left enabled")
	}
	if got := read(filepath.Join(GPIOClass, "unexport")); got != GPIONum {
		t.Errorf("gpio not unexported: %q", got)
	}
	if got := read(filepath.Join(GPIOClass, "export")); got != GPIONum {
		t.Errorf("gpio not re-exported: %q", got)
	}
	if read(filepath.Join(gpio, "direction")) != "out" || read(filepath.Join(gpio, "value")) != "0" {
		t.Errorf("gpio not restored to out/low")
	}
}

// Without a pwm chip the bit-bang path plays (the older test covers it); here only that
// the fallback is chosen rather than an error.
func TestTunePWMFallback(t *testing.T) {
	oldChip, oldPath := PWMChip, GPIOPath
	defer func() { PWMChip, GPIOPath = oldChip, oldPath }()
	PWMChip = filepath.Join(t.TempDir(), "missing")
	GPIOPath = filepath.Join(t.TempDir(), "value")
	os.WriteFile(GPIOPath, []byte("0"), 0o644)
	if err := Tune(config.SoundConfig{Enabled: true}, []Note{{Hz: 3000, Ms: 20}}); err != nil {
		t.Fatal(err)
	}
}
