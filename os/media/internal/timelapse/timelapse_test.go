package timelapse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func feed(t *testing.T) *hub.Hub {
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// 60 fps playback of a 1 s GOP clip: a keyframe every 250 ms keeps the test quick
	testutil.Feed(ctx, t, h, 60)
	return h
}

func newMgr(t *testing.T, dir string, h *hub.Hub) *Manager {
	m, err := New(Config{Dir: dir, FPS: 30, MinFreeMB: 1}, h)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readMP4(t *testing.T, path string) *pmp4.Presentation {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() }) // samples are read lazily
	var p pmp4.Presentation
	if err := p.Unmarshal(f); err != nil {
		t.Fatalf("mp4 does not parse: %v", err)
	}
	return &p
}

func TestJobToMP4(t *testing.T) {
	dir := t.TempDir()
	h := feed(t)
	m := newMgr(t, dir, h)
	ctx := context.Background()
	if err := m.Start(ctx, "benchy.gcode test"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if err := m.Frame(ctx, "macro"); err != nil {
			t.Fatal(err)
		}
	}
	st := m.Status()
	if !st.Active || st.Frames != 6 || st.Trigger != "macro" {
		t.Fatalf("status %+v", st)
	}
	res, err := m.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Frames != 6 || !strings.HasSuffix(res.File, "benchy.gcode_test.mp4") {
		t.Fatalf("result %+v", res)
	}
	p := readMP4(t, res.File)
	if len(p.Tracks) != 1 || len(p.Tracks[0].Samples) != 6 {
		t.Fatalf("tracks %d", len(p.Tracks))
	}
	tr := p.Tracks[0]
	c, ok := tr.Codec.(*mp4.CodecH264)
	if !ok || len(c.SPS) == 0 {
		t.Fatal("no H264 sample description")
	}
	for i, s := range tr.Samples {
		if s.IsNonSyncSample {
			t.Fatalf("sample %d is not a keyframe", i)
		}
		if s.Duration != 3000 {
			t.Fatalf("duration %d", s.Duration)
		}
		b, err := s.GetPayload()
		if err != nil {
			t.Fatal(err)
		}
		// AVCC: walk length prefixes, must contain an IDR and only whole units
		idr := false
		for len(b) > 4 {
			n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
			if n+4 > len(b) {
				t.Fatalf("sample %d: bad length prefix", i)
			}
			if h264x.Type(b[4:4+n]) == h264x.NALIDR {
				idr = true
			}
			b = b[4+n:]
		}
		if !idr {
			t.Fatalf("sample %d has no IDR", i)
		}
	}
	if m.Status().Active {
		t.Fatal("job still active")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".k2cam", "*"))
	if len(left) != 0 {
		t.Fatalf("work files left: %v", left)
	}
	if fs := m.Files(); len(fs) != 1 {
		t.Fatalf("files %v", fs)
	}
}

func TestResumeAfterCrash(t *testing.T) {
	dir := t.TempDir()
	h := feed(t)
	ctx := context.Background()
	m := newMgr(t, dir, h)
	if err := m.Start(ctx, "job1"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := m.Frame(ctx, "layer"); err != nil {
			t.Fatal(err)
		}
	}
	// simulate a crash in the middle of a write: half a frame appended, no index entry
	raw := filepath.Join(dir, ".k2cam", "job1.h264")
	f, _ := os.OpenFile(raw, os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte{0, 0, 0, 1, 0x65, 0x88, 0x84})
	f.Close()

	m2 := newMgr(t, dir, h) // new process
	st := m2.Status()
	if !st.Active || st.Name != "job1" || st.Frames != 3 {
		t.Fatalf("not resumed: %+v", st)
	}
	if err := m2.Frame(ctx, "layer"); err != nil {
		t.Fatal(err)
	}
	res, err := m2.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := readMP4(t, res.File); len(p.Tracks[0].Samples) != 4 {
		t.Fatalf("samples %d", len(p.Tracks[0].Samples))
	}
}

func TestFrameAutoStartsAndCancel(t *testing.T) {
	dir := t.TempDir()
	m := newMgr(t, dir, feed(t))
	if err := m.Frame(context.Background(), "macro"); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); !st.Active || !strings.HasPrefix(st.Name, "print_") {
		t.Fatalf("bare frame should start a job: %+v", st)
	}
	if err := m.Cancel(); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".k2cam", "*"))
	if len(left) != 0 {
		t.Fatalf("cancel left %v", left)
	}
}

func TestNoCamera(t *testing.T) {
	m, err := New(Config{Dir: t.TempDir(), FrameTimeout: 100 * time.Millisecond, MinFreeMB: 1}, hub.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Frame(context.Background(), "macro"); err != ErrNoFrame {
		t.Fatalf("got %v", err)
	}
	if st := m.Status(); st.Missed != 1 || st.Frames != 0 {
		t.Fatalf("status %+v", st)
	}
	res, err := m.Finish(context.Background())
	if err == nil || res.Error == "" {
		t.Fatal("finish with no frames must report it")
	}
}

func TestJobName(t *testing.T) {
	tm := time.Date(2026, 10, 16, 1, 2, 3, 0, time.UTC)
	cases := map[string]string{
		"Benchy PLA.gcode":       "Benchy_PLA_20261016-010203",
		"sub/dir/../x.3mf":       "x_20261016-010203",
		"":                       "print_20261016-010203",
		"../../etc/passwd.gcode": "passwd_20261016-010203",
		"weird;$(rm -rf).gcode":  "weird_rm_-rf_20261016-010203",
	}
	for in, want := range cases {
		if got := JobName(in, tm); got != want {
			t.Errorf("JobName(%q) = %q want %q", in, got, want)
		}
	}
}
