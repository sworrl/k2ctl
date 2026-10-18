package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatal(err)
	}
	d := Default()
	if !d.DevSock.Enabled || !d.DevSock.LANOnly || !d.DevSock.RequireConfirm || !d.DevSock.ExposeIdentity {
		t.Error("device socket: on by default, LAN only, confirms on, identity exposed on the LAN")
	}
	if !d.CFS.LoadUnloadEnabled || d.CFS.StepTimeoutS != 300 {
		t.Error("cfs load/unload defaults")
	}
	if d.Safety.PowerLossResume || d.System.AllowLocalUpdate {
		t.Error("power-loss resume and local update must be off by default")
	}
}

func TestLoadMissingAndPartial(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(filepath.Join(dir, "none.json"))
	if err != nil || c.Print.Mode != "macro" {
		t.Fatalf("missing file: %v %v", c, err)
	}
	p := filepath.Join(dir, "core.json")
	os.WriteFile(p, []byte(`{"print":{"mode":"stock"},"devsock":{"enabled":true}}`), 0o644)
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Print.Mode != "stock" || !c.DevSock.Enabled || c.Print.MaxHeightMM != 270 || c.DevSock.WSPort != 9999 {
		t.Fatalf("partial load wrong: %+v", c.Print)
	}
}

func TestLoadRejects(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{`{"print":{"mod":"stock"}}`, `{"print":{"mode":"fast"}}`, `{"print":{"on_problem":"ignore"}}`} {
		p := filepath.Join(dir, "c.json")
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := Load(p); err == nil {
			t.Errorf("%s: want error", body)
		}
	}
}

// light.idle_off_min: 10 by default, kept when an older config has a light block without it,
// 0 allowed (disabled), negative refused.
func TestLightIdleOff(t *testing.T) {
	if d := Default(); d.Light.IdleOffMin != 10 {
		t.Fatalf("default %d, want 10", d.Light.IdleOffMin)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "core.json")
	os.WriteFile(p, []byte(`{"light":{"ramp_ms":1200}}`), 0o644)
	if c, err := Load(p); err != nil || c.Light.IdleOffMin != 10 || c.Light.RampMS != 1200 {
		t.Fatalf("old light block: %+v %v", c, err)
	}
	os.WriteFile(p, []byte(`{"light":{"idle_off_min":0}}`), 0o644)
	if c, err := Load(p); err != nil || c.Light.IdleOffMin != 0 {
		t.Fatalf("0 must load: %v", err)
	}
	os.WriteFile(p, []byte(`{"light":{"idle_off_min":-1}}`), 0o644)
	if _, err := Load(p); err == nil {
		t.Fatal("-1 must be refused")
	}
}
