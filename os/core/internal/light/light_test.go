package light

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type rec struct {
	mu   sync.Mutex
	sent []string
}

func (r *rec) send(ctx context.Context, g string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, g)
	return nil
}

func (r *rec) duties(t *testing.T) []float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []float64
	for _, g := range r.sent {
		if !strings.HasPrefix(g, "SET_PIN PIN=LED VALUE=") {
			t.Fatalf("unexpected gcode %q", g)
		}
		v, _ := strconv.ParseFloat(strings.TrimPrefix(g, "SET_PIN PIN=LED VALUE="), 64)
		out = append(out, v)
	}
	return out
}

// vclock is a virtual clock: Sleep advances Now.
type vclock struct {
	mu sync.Mutex
	t  time.Time
}

func newVClock() *vclock { return &vclock{t: time.Unix(0, 0)} }

func (c *vclock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *vclock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d > 0 {
		c.t = c.t.Add(d)
	}
	return ctx.Err()
}

func TestFadeUp(t *testing.T) {
	r := &rec{}
	vc := newVClock()
	f := &Fader{Send: r.send, Sleep: vc.Sleep, Now: vc.Now, Current: func(context.Context) (float64, error) { return 0, nil }}
	f.Set(1, 800*time.Millisecond)
	if err := f.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	d := r.duties(t)
	if len(d) < 15 || len(d) > 20 {
		t.Fatalf("want about 20 steps for 800 ms at 25/s, got %d", len(d))
	}
	if d[len(d)-1] != 1 {
		t.Fatalf("last %v", d[len(d)-1])
	}
	for i := 1; i < len(d); i++ {
		if d[i] < d[i-1] {
			t.Fatalf("not monotonic at %d: %v", i, d)
		}
	}
	// Perceptual curve plus ease-in: the first step is a tiny duty.
	if d[0] > 0.01 {
		t.Errorf("first step too bright: %v", d[0])
	}
	// Halfway in time is halfway in level, so duty = 0.5^2.2.
	// Somewhere on the way the duty passes the half level (0.5^2.2); TestFadeCurve checks it
	// against time.
	near := false
	for _, v := range d {
		near = near || math.Abs(v-math.Pow(0.5, 2.2)) < 0.05
	}
	if !near {
		t.Errorf("no step near the half level: %v", d)
	}
	for _, g := range r.sent {
		if strings.Contains(g, "G4") {
			t.Fatal("G4 in the stream")
		}
	}
}

func TestFadeFromCurrentAndInstant(t *testing.T) {
	r := &rec{}
	vc := newVClock()
	f := &Fader{Send: r.send, Sleep: vc.Sleep, Now: vc.Now, Current: func(context.Context) (float64, error) { return 1, nil }}
	f.Set(0, 400*time.Millisecond)
	f.Wait(context.Background())
	d := r.duties(t)
	if d[0] < 0.9 || d[len(d)-1] != 0 {
		t.Fatalf("fade down from current: %v", d)
	}
	r2 := &rec{}
	f2 := &Fader{Send: r2.send}
	f2.Set(0.5, 0)
	f2.Wait(context.Background())
	if d := r2.duties(t); len(d) != 1 || math.Abs(d[0]-math.Pow(0.5, 2.2)) > 0.001 {
		t.Fatalf("instant: %v", d)
	}
}

func TestNewRequestCancels(t *testing.T) {
	r := &rec{}
	f := &Fader{Send: r.send, Current: func(context.Context) (float64, error) { return 0, nil }}
	f.Set(1, 5*time.Second) // real sleeps: about 125 steps over 5 s
	time.Sleep(150 * time.Millisecond)
	f.Set(0, 0)
	if err := f.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	d := r.duties(t)
	if d[len(d)-1] != 0 || len(d) > 20 {
		t.Fatalf("old fade kept running: %d steps, last %v", len(d), d[len(d)-1])
	}
}

// Real clock: the SET_PIN lines must be spread across the whole ramp, not bunched at the start.
// Bounds are loose because tests run in parallel under -race.
func TestFadeTiming(t *testing.T) {
	var mu sync.Mutex
	var at []time.Duration
	start := time.Now()
	f := &Fader{
		Current: func(context.Context) (float64, error) { return 1, nil },
		Send: func(ctx context.Context, g string) error {
			mu.Lock()
			at = append(at, time.Since(start))
			mu.Unlock()
			time.Sleep(5 * time.Millisecond) // a gcode round trip
			return nil
		},
	}
	f.Set(0, time.Second)
	f.Wait(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if len(at) < 20 {
		t.Fatalf("only %d steps", len(at))
	}
	if first := at[0]; first > 200*time.Millisecond {
		t.Fatalf("first step late: %v", first)
	}
	if last := at[len(at)-1]; last < 900*time.Millisecond || last > 2*time.Second {
		t.Fatalf("last step at %v, want about 1 s", last)
	}
	// At least a third of the steps go out in the second half of the ramp.
	late := 0
	for _, a := range at {
		if a >= 500*time.Millisecond {
			late++
		}
	}
	if late < len(at)/3 {
		t.Fatalf("steps bunched early: %d of %d after 0.5 s (%v)", late, len(at), at)
	}
}

// Virtual clock: duty against time must follow smoothstep then gamma 2.2. For a 1 s fade from
// full to off that is about 0.39 at 0.4 s and 0.10 at 0.6 s. The old cubic ease gave 0.05 at
// 0.6 s, which looked on the printer like the fade ended early; this catches it.
func TestFadeCurve(t *testing.T) {
	vc := newVClock()
	duty := map[time.Duration]float64{}
	f := &Fader{
		Current: func(context.Context) (float64, error) { return 1, nil },
		Sleep:   vc.Sleep, Now: vc.Now,
		Send: func(ctx context.Context, g string) error {
			v, _ := strconv.ParseFloat(strings.TrimPrefix(g, "SET_PIN PIN=LED VALUE="), 64)
			duty[vc.Now().Sub(time.Unix(0, 0))] = v
			return nil
		},
	}
	f.Set(0, time.Second)
	f.Wait(context.Background())
	at := func(ms int) float64 { return duty[time.Duration(ms)*time.Millisecond] }
	if d := at(400); d < 0.30 || d > 0.48 {
		t.Fatalf("duty %v at 0.4 s, want about 0.39 (%v)", d, duty)
	}
	if d := at(600); d < 0.07 || d > 0.14 {
		t.Fatalf("duty %v at 0.6 s, want about 0.10", d)
	}
	if d := at(1000); d != 0 {
		t.Fatalf("duty %v at the end", d)
	}
}

// A slow reply (3 ticks long) must make the fade skip ticks, not queue them: the duty stays on
// the wall-clock curve and the fade still ends at the ramp.
func TestSlowRepliesSkipAhead(t *testing.T) {
	vc := newVClock()
	var at []time.Duration
	f := &Fader{
		Current: func(context.Context) (float64, error) { return 0, nil },
		Sleep:   vc.Sleep, Now: vc.Now,
		Send: func(ctx context.Context, g string) error {
			at = append(at, vc.Now().Sub(time.Unix(0, 0)))
			vc.Sleep(ctx, 120*time.Millisecond) // reply takes 120 ms
			return nil
		},
	}
	f.Set(1, time.Second)
	f.Wait(context.Background())
	if len(at) > 9 {
		t.Fatalf("%d steps for a 1 s fade with 120 ms replies: ticks were queued (%v)", len(at), at)
	}
	if end := at[len(at)-1]; end < time.Second || end > 1200*time.Millisecond {
		t.Fatalf("final step at %v", end)
	}
}

// Unknown start value: no fade from a guessed 0. First a direct set, then later fades start
// from the last duty sent.
func TestUnknownStart(t *testing.T) {
	r := &rec{}
	vc := newVClock()
	f := &Fader{Send: r.send, Sleep: vc.Sleep, Now: vc.Now,
		Current: func(context.Context) (float64, error) { return 0, errors.New("no reading") }}
	f.Set(1, time.Second)
	f.Wait(context.Background())
	if d := r.duties(t); len(d) != 1 || d[0] != 1 {
		t.Fatalf("want one direct set to 1, got %v", d)
	}
	f.Set(0, time.Second)
	f.Wait(context.Background())
	d := r.duties(t)
	if len(d) < 10 || d[1] < 0.9 || d[len(d)-1] != 0 {
		t.Fatalf("second fade should start from the last sent 1.0: %v", d)
	}
}
