package screen

import (
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func newFeed(t *testing.T) *Feed {
	t.Helper()
	p, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	testutil.Feed(ctx, t, h, 15)
	f := New(Config{FFmpeg: p, Linger: 300 * time.Millisecond}, h)
	t.Cleanup(f.Close)
	return f
}

func TestFrameSizeAndLetterbox(t *testing.T) {
	f := newFeed(t)
	d, err := f.Acquire(440, 330, ModeSmooth)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Release(d)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t0 := time.Now()
	fr, err := d.Next(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first frame after %v", time.Since(t0))
	if len(fr.Pix) != 440*330*4 || fr.W != 440 || fr.H != 330 {
		t.Fatalf("frame %dx%d, %d bytes", fr.W, fr.H, len(fr.Pix))
	}
	px := func(x, y int) []byte { i := (y*440 + x) * 4; return fr.Pix[i : i+4] }
	// 16:9 into 4:3: picture 440x247 centred, black bars of ~41 rows top and bottom
	if p := px(220, 5); p[0]|p[1]|p[2] != 0 || p[3] != 255 {
		t.Fatalf("top bar not opaque black: %v", p)
	}
	lit := 0
	for x := 0; x < 440; x += 10 {
		if p := px(x, 165); p[0]|p[1]|p[2] != 0 {
			lit++
		}
	}
	if lit < 10 {
		t.Fatal("middle row is black: no picture")
	}
}

func TestSmoothModeRate(t *testing.T) {
	f := newFeed(t)
	d, err := f.Acquire(440, 330, ModeSmooth)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Release(d)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	fr, err := d.Next(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	start, seq := time.Now(), fr.Seq
	for time.Since(start) < 2*time.Second {
		if fr, err = d.Next(ctx, seq); err != nil {
			t.Fatal(err)
		}
		seq = fr.Seq
	}
	rate := float64(seq-1) / time.Since(start).Seconds()
	if rate < 12 {
		t.Fatalf("smooth mode gave %.1f fps from a 15 fps camera", rate)
	}
	t.Logf("smooth mode %.1f fps", rate)
}

func TestKeyModeAndStop(t *testing.T) {
	f := newFeed(t)
	d, err := f.Acquire(220, 124, ModeKey)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	fr, err := d.Next(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	seq := fr.Seq
	for time.Since(start) < 2500*time.Millisecond {
		if fr, err = d.Next(ctx, seq); err != nil {
			t.Fatal(err)
		}
		seq = fr.Seq
	}
	if n := seq - 1; n > 4 {
		t.Fatalf("key mode decoded %d frames in 2.5 s, want about 1 a second", n)
	}
	if info := f.Decoders(); len(info) != 1 || info[0].Mode != ModeKey || info[0].Clients != 1 {
		t.Fatalf("info %+v", info)
	}
	f.Release(d)
	deadline := time.Now().Add(3 * time.Second)
	for len(f.Decoders()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("decoder kept running with no clients")
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-d.done:
	case <-time.After(3 * time.Second):
		t.Fatal("ffmpeg did not exit")
	}
}

func TestSharedAndLimits(t *testing.T) {
	f := newFeed(t)
	a, err := f.Acquire(440, 330, ModeKey)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := f.Acquire(440, 330, ModeKey)
	if a != b {
		t.Fatal("same size should share one decoder")
	}
	c, err := f.Acquire(320, 240, ModeKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Acquire(100, 100, ModeKey); err != ErrBusy {
		t.Fatalf("third size: %v", err)
	}
	f.Release(a)
	f.Release(b)
	f.Release(c)
	if _, _, _, err := f.Validate(5000, 10, ""); err == nil {
		t.Fatal("oversize accepted")
	}
	if w, h, m, _ := f.Validate(0, 0, ""); w != 440 || h != 330 || m != ModeKey {
		t.Fatal("defaults: key mode at 440x330")
	}
	if _, _, m, _ := f.Validate(0, 0, "full"); m != ModeSmooth {
		t.Fatal("full is an alias of smooth")
	}
	if _, _, _, err := f.Validate(0, 0, "bogus"); err == nil {
		t.Fatal("bad mode accepted")
	}
}

// Smooth mode drops to keyframes as soon as the measured decoder CPU is over the cap.
func TestSmoothCappedFallsBackToKey(t *testing.T) {
	var fake atomic.Int64
	oldEvery, oldFn := watchEvery, cpuTimeFn
	watchEvery = 50 * time.Millisecond
	cpuTimeFn = func(int) (time.Duration, bool) {
		// 90 % of a core: 45 ms CPU per 50 ms tick (above the 85 % default cap)
		return time.Duration(fake.Add(int64(45 * time.Millisecond))), true
	}
	defer func() { watchEvery, cpuTimeFn = oldEvery, oldFn }()
	f := newFeed(t)
	d, err := f.Acquire(440, 330, ModeSmooth)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Release(d)
	deadline := time.Now().Add(3 * time.Second)
	for {
		info := f.Decoders()[0]
		if info.Mode == ModeKey && info.Note != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still %+v", info)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNoFFmpeg(t *testing.T) {
	f := New(Config{}, hub.New())
	if _, err := f.Acquire(440, 330, ModeKey); err != ErrNoDecoder {
		t.Fatalf("got %v", err)
	}
}
