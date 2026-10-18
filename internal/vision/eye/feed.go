package eye

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/vision/camera"
	"github.com/sworrl/k2ctl/internal/vision/checks"
	"github.com/sworrl/k2ctl/internal/vision/llm"
)

// The feed check is k2eye's part of k2core's feed watchdog (detector D5). While a print
// runs it compares two frames a few seconds apart and asks the models whether new plastic
// is appearing at the nozzle, then posts the answer to k2core as evidence. It never pauses:
// k2core weighs this against the other detectors and decides.

type feedState struct {
	Running   bool                 `json:"running"`
	Job       string               `json:"job"`
	LastCheck time.Time            `json:"last_check"`
	Last      *checks.FeedVerdict  `json:"last,omitempty"`
	Each      []checks.FeedVerdict `json:"each,omitempty"`
	Cap       float64              `json:"confidence_cap"`
	Frames    int                  `json:"frames"` // 2 = pair compared, 1 = single frame
	Posted    int                  `json:"posted"`
	PostFails int                  `json:"post_fails"`
	LastPost  time.Time            `json:"last_post"`
	LastError string               `json:"last_error,omitempty"`
	prev      *camera.Frame
}

// FeedEvidence is the arguments object of k2core's evidence method.
type FeedEvidence struct {
	Source     string  `json:"source"`
	Kind       string  `json:"kind"`
	Verdict    string  `json:"verdict"`
	Confidence float64 `json:"confidence"`
	Ts         float64 `json:"ts,omitempty"`
}

// PostFeedEvidence sends one evidence object to k2core through Moonraker's
// /server/extensions/request. A Moonraker or k2core error comes back as an error.
func PostFeedEvidence(ctx context.Context, hc *http.Client, base, agent, method, apiKey string, ev FeedEvidence) error {
	body, err := json.Marshal(map[string]any{"agent": agent, "method": method, "arguments": ev})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/server/extensions/request", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("X-Api-Key", apiKey)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("k2core evidence: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != 200 {
		return fmt.Errorf("k2core evidence: HTTP %d: %s", resp.StatusCode, clip(string(bytes.TrimSpace(b)), 200))
	}
	var r struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(b, &r) == nil && r.Error != nil {
		eb, _ := json.Marshal(r.Error)
		return fmt.Errorf("k2core evidence: %s", clip(string(eb), 200))
	}
	return nil
}

func (e *Eye) feedView() map[string]any {
	e.watchMu.Lock()
	cfg := e.Cfg.Feed
	e.watchMu.Unlock()
	e.feedMu.Lock()
	defer e.feedMu.Unlock()
	return map[string]any{"config": cfg, "state": e.feed}
}

func (e *Eye) setFeed(fn func(*feedState)) {
	e.feedMu.Lock()
	fn(&e.feed)
	e.feedMu.Unlock()
}

// RunFeed loops until ctx ends. It wakes every 5 s and only spends model calls while a
// print is running and feed.enabled is set.
func (e *Eye) RunFeed(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		e.feedTick(ctx)
	}
}

func (e *Eye) feedTick(ctx context.Context) {
	e.watchMu.Lock()
	cfg := e.Cfg.Feed
	e.watchMu.Unlock()
	if !cfg.Enabled {
		e.setFeed(func(s *feedState) { s.Running = false; s.prev = nil })
		return
	}
	st, err := e.Status(ctx)
	if err != nil {
		e.setFeed(func(s *feedState) { s.LastError = err.Error() })
		return
	}
	state, _ := st.Job["state"].(string)
	file, _ := st.Job["file"].(string)
	if state != "printing" {
		e.setFeed(func(s *feedState) { s.Running = false; s.prev = nil })
		return
	}
	var last time.Time
	e.setFeed(func(s *feedState) {
		if s.Job != file {
			*s = feedState{Job: file}
		}
		s.Running = true
		last = s.LastCheck
	})
	if time.Since(last) < time.Duration(cfg.IntervalS)*time.Second {
		return
	}
	e.FeedOnce(ctx, st, cfg)
}

// FeedOnce runs one extrusion check and posts the result. It is exported for tests and for
// running a check by hand; it does not look at feed.enabled.
func (e *Eye) FeedOnce(ctx context.Context, st Status, cfg FeedConfig) (checks.FeedVerdict, error) {
	cctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	now := time.Now()
	e.setFeed(func(s *feedState) { s.LastCheck = now })
	fail := func(err error) (checks.FeedVerdict, error) {
		e.Log.Printf("feed: %v", err)
		e.setFeed(func(s *feedState) { s.LastError = err.Error() })
		return checks.FeedVerdict{Verdict: "unknown"}, err
	}

	// two frames pair_gap_s apart; when the second is not newer (the printer's own capture
	// only refreshes every ~20 s) fall back to the frame from the previous check
	f1, err := e.Frame(cctx, "auto", 0)
	if err != nil {
		return fail(err)
	}
	var earlier, later *camera.Frame = nil, f1
	gap := 0
	if cfg.PairGapS > 0 {
		select {
		case <-cctx.Done():
			return fail(cctx.Err())
		case <-time.After(time.Duration(cfg.PairGapS) * time.Second):
		}
		if f2, err := e.Frame(cctx, "auto", 0); err == nil && f2.At.After(f1.At) && !bytes.Equal(f2.JPEG, f1.JPEG) {
			earlier, later = f1, f2
			gap = int(f2.At.Sub(f1.At).Round(time.Second) / time.Second)
		}
	}
	if earlier == nil {
		e.feedMu.Lock()
		p := e.feed.prev
		e.feedMu.Unlock()
		if p != nil && f1.At.After(p.At) && f1.At.Sub(p.At) < time.Duration(cfg.IntervalS+60)*time.Second {
			earlier = p
			gap = int(f1.At.Sub(p.At).Round(time.Second) / time.Second)
		}
	}
	e.setFeed(func(s *feedState) { s.prev = later })

	img, frames := later.JPEG, 1
	if earlier != nil {
		if b, err := sideBySide(earlier.JPEG, later.JPEG, 960); err == nil {
			img, frames = b, 2
		} else {
			gap = 0
		}
	} else {
		gap = 0
	}
	if gap < 1 && frames == 2 {
		gap = 1
	}

	req := llm.Request{System: checks.ExtrusionSystem, Prompt: checks.ExtrusionPrompt(st.promptContext(), gap), JPEG: img}
	each := e.askFeed(cctx, cfg.Providers, req)
	v := checks.CombineFeed(each)
	layer, _ := st.Job["layer"].(float64)
	elapsed, _ := st.Job["elapsed_s"].(float64)
	capc := checks.EarlyCap(layer, elapsed, cfg.FullLayer)
	if frames == 1 {
		capc *= 0.6 // one frame rarely proves anything
	}
	if v.Confidence > capc {
		v.Confidence = capc
	}
	if v.Verdict == "unknown" {
		v.Confidence = 0
	}
	file, _ := st.Job["file"].(string)
	e.Log.Printf("feed: %s on %s: %s (%.2f, cap %.2f, %d frame(s)) %s", "extrusion", file, v.Verdict, v.Confidence, capc, frames, clip(v.Summary, 160))
	e.setFeed(func(s *feedState) {
		vv := v
		s.Last, s.Each, s.Cap, s.Frames, s.LastError = &vv, each, capc, frames, ""
	})

	if v.Verdict == "unknown" && !cfg.PostUnknown {
		return v, nil
	}
	key := ""
	if cfg.APIKeyEnv != "" {
		key = strings.TrimSpace(os.Getenv(cfg.APIKeyEnv))
	}
	ev := FeedEvidence{Source: "k2eye", Kind: "verdict", Verdict: v.Verdict, Confidence: round2(v.Confidence),
		Ts: float64(later.At.Unix())}
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	defer pcancel()
	if err := PostFeedEvidence(pctx, e.http, cfg.K2core, cfg.Agent, cfg.Method, key, ev); err != nil {
		e.setFeed(func(s *feedState) { s.PostFails++; s.LastError = err.Error() })
		e.Log.Printf("feed: %v", err)
		return v, err
	}
	e.setFeed(func(s *feedState) { s.Posted++; s.LastPost = time.Now() })
	return v, nil
}

func (e *Eye) askFeed(ctx context.Context, providers []string, req llm.Request) []checks.FeedVerdict {
	each := make([]checks.FeedVerdict, len(providers))
	var wg sync.WaitGroup
	for i, name := range providers {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			t0 := time.Now()
			v := checks.FeedVerdict{Verdict: "unknown"}
			var err error
			pc, ok := e.Cfg.Provider[name]
			if !ok {
				err = fmt.Errorf("no provider %q in config", name)
			}
			var p llm.Provider
			if err == nil {
				p, err = llm.New(pc)
			}
			var text string
			if err == nil {
				text, err = p.Ask(ctx, req)
			}
			if err == nil {
				if v, err = checks.ParseFeed(text); err != nil {
					v = checks.FeedVerdict{Verdict: "unknown", Raw: clip(text, 500)}
				}
			}
			if err != nil {
				v.Error = err.Error()
			}
			v.Provider = name
			v.Seconds = time.Since(t0).Round(100 * time.Millisecond).Seconds()
			each[i] = v
		}(i, name)
	}
	wg.Wait()
	return each
}

// sideBySide puts two JPEG frames next to each other, each scaled to width w, with a thin
// white bar between them.
func sideBySide(a, b []byte, w int) ([]byte, error) {
	ia, err := jpeg.Decode(bytes.NewReader(a))
	if err != nil {
		return nil, err
	}
	ib, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if w <= 0 {
		return nil, errors.New("bad width")
	}
	ha := ia.Bounds().Dy() * w / ia.Bounds().Dx()
	hb := ib.Bounds().Dy() * w / ib.Bounds().Dx()
	h := max(ha, hb)
	const bar = 8
	dst := image.NewRGBA(image.Rect(0, 0, 2*w+bar, h))
	for y := 0; y < h; y++ {
		for x := w; x < w+bar; x++ {
			dst.Set(x, y, color.White)
		}
	}
	blit := func(src image.Image, x0, hh int) {
		sb := src.Bounds()
		for y := 0; y < hh; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x0+x, y, src.At(sb.Min.X+x*sb.Dx()/w, sb.Min.Y+y*sb.Dy()/hh))
			}
		}
	}
	blit(ia, 0, ha)
	blit(ib, w+bar, hb)
	var out bytes.Buffer
	err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85})
	return out.Bytes(), err
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }
