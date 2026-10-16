package camera

import (
	"context"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func TestFileSource(t *testing.T) {
	h := hub.New()
	c := New(Config{File: testutil.SamplePath(), FPS: 30, Width: 1280, Height: 720}, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	kctx, kcancel := context.WithTimeout(ctx, 3*time.Second)
	defer kcancel()
	if _, err := h.NextKey(kctx); err != nil {
		t.Fatal("no keyframe from file source")
	}
	if st := c.State(); st.State != "streaming" || st.Device == nil || !st.Device.H264 {
		t.Fatalf("state %+v", st)
	}
}

func TestMissingFileRestarts(t *testing.T) {
	c := New(Config{File: "/nonexistent.h264"}, hub.New())
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	c.Run(ctx)
	st := c.State()
	if st.State != "error" || st.Restarts < 1 || st.LastError == "" {
		t.Fatalf("state %+v", st)
	}
}

func TestCandidates(t *testing.T) {
	c := New(Config{Devices: []string{"/dev/v4l/by-id/main-video0", "/dev/video0", "/dev/video0"}}, hub.New())
	got := c.candidates()
	if len(got) != 2 {
		t.Fatalf("duplicates not removed: %v", got)
	}
}

func TestFourCC(t *testing.T) {
	if FourCC(fmtH264) != "H264" || FourCC(fmtMJPEG) != "MJPG" {
		t.Fatalf("%s %s", FourCC(fmtH264), FourCC(fmtMJPEG))
	}
}

func TestIoctlNumbers(t *testing.T) {
	// values from linux/videodev2.h on 64-bit (sizes differ on 32-bit ARM and are checked
	// at compile time in v4l2types.go)
	if ptrSize != 8 {
		t.Skip("64-bit reference values")
	}
	want := map[string][2]uintptr{
		"QUERYCAP": {vidiocQueryCap, 0x80685600},
		"ENUM_FMT": {vidiocEnumFmt, 0xc0405602},
		"S_FMT":    {vidiocSFmt, 0xc0d05605},
		"REQBUFS":  {vidiocReqBufs, 0xc0145608},
		"QUERYBUF": {vidiocQueryBuf, 0xc0585609},
		"QBUF":     {vidiocQBuf, 0xc058560f},
		"DQBUF":    {vidiocDQBuf, 0xc0585611},
		"STREAMON": {vidiocStreamOn, 0x40045612},
		"S_PARM":   {vidiocSParm, 0xc0cc5616},
	}
	for n, v := range want {
		if v[0] != v[1] {
			t.Errorf("%s = %#x want %#x", n, v[0], v[1])
		}
	}
}
