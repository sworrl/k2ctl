package sysinfo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

func TestModelVersion(t *testing.T) {
	dir := t.TempDir()
	old := SystemVersionPath
	defer func() { SystemVersionPath = old }()
	SystemVersionPath = filepath.Join(dir, "system_version.json")
	os.WriteFile(SystemVersionPath, []byte(`{"sys_version":"1.1.7.0","fw_version":"","hw_version":"CR0CN200400C10"}`), 0o644)
	m := New(config.Default(), "test")
	m.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name != "fw_printenv" || len(args) != 1 {
			return "", fmt.Errorf("unexpected %s %v", name, args)
		}
		return map[string]string{"board": "board=CR0CN200400C10\n", "version": "version=1.1.7.0\n"}[args[0]], nil
	}
	want := "printer hw ver:CR0CN200400C10;printer sw ver:1.1.7.0;DWIN hw ver:CR0CN200400C10;DWIN sw ver:1.1.7.0;"
	if got := m.ModelVersion(context.Background()); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Nothing readable: the four fields are still there, so Creality Print's send dialog
	// (which reads the text after the last ":") never sees a missing key.
	SystemVersionPath = filepath.Join(dir, "missing.json")
	m.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		return "", fmt.Errorf("no fw_printenv")
	}
	if got := m.ModelVersion(context.Background()); got != "printer hw ver:;printer sw ver:;DWIN hw ver:;DWIN sw ver:;" {
		t.Fatalf("empty case: %q", got)
	}
}
