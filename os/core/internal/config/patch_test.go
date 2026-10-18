package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Patch keeps what the owner wrote and changes only the keys given; a missing file is made.
func TestPatch(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "core.json")
	os.WriteFile(p, []byte(`{"print": {"mode": "stock"}, "sound": {"on_fault": false}}`), 0o644)
	if err := Patch(p, "sound", map[string]any{"complete_tune": "axelf"}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(mustRead(t, p), &m)
	snd := m["sound"].(map[string]any)
	if snd["complete_tune"] != "axelf" || snd["on_fault"] != false || m["print"].(map[string]any)["mode"] != "stock" {
		t.Fatalf("patched file: %v", m)
	}
	c, err := Load(p)
	if err != nil || c.Sound.CompleteTune != "axelf" || c.Sound.OnFault || c.Path != p {
		t.Fatalf("reload: %+v %v", c.Sound, err)
	}
	// no file yet
	p2 := filepath.Join(dir, "sub", "core.json")
	if err := Patch(p2, "sound", map[string]any{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(p2); err != nil || c.Sound.Enabled {
		t.Fatalf("new file: %+v %v", c.Sound, err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
