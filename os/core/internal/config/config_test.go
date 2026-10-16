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
	if !d.DevSock.Enabled || !d.DevSock.LANOnly || !d.DevSock.RequireConfirm || d.DevSock.ExposeIdentity {
		t.Error("device socket: on by default, LAN only, confirms on, identity hidden")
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
