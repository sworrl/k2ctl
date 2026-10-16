package snapshot

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func TestNoEncoder(t *testing.T) {
	s := New(hub.New(), "off")
	if ok, why := s.JPEGAvailable(); ok || why == "" {
		t.Fatal("off must report unavailable with a reason")
	}
	if _, _, err := s.JPEG(context.Background()); err != ErrNoJPEG {
		t.Fatalf("got %v", err)
	}
}

func TestHasCodec(t *testing.T) {
	list := []byte(" VFS..D h264                 H.264 / AVC\n V..... mjpeg  MJPEG\n V..... h264_v4l2m2m  x\n")
	if !hasCodec(list, "h264") || !hasCodec(list, "mjpeg") || hasCodec(list, "hevc") {
		t.Fatal("codec list parsing")
	}
}

// Runs where ffmpeg is installed (dev machines); on the printer this is the on-device check.
func TestJPEGWithFFmpeg(t *testing.T) {
	p, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testutil.Feed(ctx, t, h, 15)
	s := New(h, p)
	if ok, why := s.JPEGAvailable(); !ok {
		t.Skip(why)
	}
	t0 := time.Now()
	jpg, f, err := s.JPEG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jpg) < 1000 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatal("not a JPEG")
	}
	if time.Since(t0) > 2*time.Second || time.Since(f.Time) > 2*time.Second {
		t.Fatalf("too slow or too old: %v, frame age %v", time.Since(t0), time.Since(f.Time))
	}
	again, f2, _ := s.JPEG(ctx)
	if f2.Seq == f.Seq && &again[0] != &jpg[0] {
		t.Fatal("same keyframe decoded twice")
	}
}
