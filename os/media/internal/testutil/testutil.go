// Package testutil feeds the hub from the sample clip for tests.
package testutil

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// SamplePath is the 4 s, 1280x720, 15 fps Main-profile test clip (1 s GOP, like the camera).
func SamplePath() string {
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "testdata", "sample.h264")
}

// SampleAUs returns the clip's access units.
func SampleAUs(t testing.TB) [][][]byte {
	t.Helper()
	b, err := os.ReadFile(SamplePath())
	if err != nil {
		t.Fatal(err)
	}
	return h264x.SplitAUs(b)
}

// Feed publishes the clip into h at fps until ctx ends.
func Feed(ctx context.Context, t testing.TB, h *hub.Hub, fps int) {
	aus := SampleAUs(t)
	go func() {
		tk := time.NewTicker(time.Second / time.Duration(fps))
		defer tk.Stop()
		for i := 0; ; i = (i + 1) % len(aus) {
			select {
			case <-ctx.Done():
				return
			case now := <-tk.C:
				h.Publish(h264x.Clone(aus[i]), now)
			}
		}
	}()
}
