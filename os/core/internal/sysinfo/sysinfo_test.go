package sysinfo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

func TestCheckUpdatePath(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.System.UpdateDirs = []string{dir}
	m := New(cfg, "t")
	img := filepath.Join(dir, "x.img")
	os.WriteFile(img, []byte("x"), 0o644)
	if _, err := m.CheckUpdatePath(img); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{filepath.Join(dir, "..", "x.img"), "/etc/passwd", filepath.Join(dir, "none.img"), "x.img"} {
		if _, err := m.CheckUpdatePath(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestApplyNTP(t *testing.T) {
	cfg := config.Default()
	cfg.NTP.Manage = true
	var calls []string
	m := New(cfg, "t")
	m.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return "", nil
	}
	changed, err := m.ApplyNTP(context.Background())
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	all := strings.Join(calls, "\n")
	for _, w := range []string{"uci add_list system.ntp.server=0.openwrt.pool.ntp.org", "uci set system.ntp.use_dhcp=0", "uci commit system"} {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q", w)
		}
	}
	// Already set: nothing to do.
	calls = nil
	m.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if strings.HasSuffix(args[len(args)-1], "server") {
			return "0.openwrt.pool.ntp.org 1.openwrt.pool.ntp.org\n", nil
		}
		return "0\n", nil
	}
	if changed, _ := m.ApplyNTP(context.Background()); changed || len(calls) != 2 {
		t.Fatalf("changed=%v calls=%v", changed, calls)
	}
}

func TestCollectLogs(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Paths.LogDir = filepath.Join(dir, "logs")
	cfg.Paths.PrinterLogs = dir
	cfg.Log.File = filepath.Join(dir, "k2core.log")
	cfg.System.LogArchivesKeep = 2
	os.WriteFile(cfg.Log.File, []byte("hello\n"), 0o644)
	m := New(cfg, "t")
	m.Run = func(ctx context.Context, name string, args ...string) (string, error) { return "out", nil }
	for i := 0; i < 3; i++ {
		p, n, err := m.CollectLogs(context.Background(), time.Unix(int64(1000+i), 0))
		if err != nil || n == 0 || !strings.HasPrefix(p, cfg.Paths.LogDir) {
			t.Fatal(p, n, err)
		}
	}
	if g, _ := filepath.Glob(filepath.Join(cfg.Paths.LogDir, "*.tar.gz")); len(g) != 2 {
		t.Fatalf("keep 2, have %d", len(g))
	}
}
