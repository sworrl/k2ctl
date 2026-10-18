package eye

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/vision/camera"
	"github.com/sworrl/k2ctl/internal/vision/checks"
	"github.com/sworrl/k2ctl/internal/vision/llm"
)

// Eye is the running k2eye service.
type Eye struct {
	Cfg    *Config
	Tokens *Tokens
	Log    *log.Logger

	grabMu     sync.Mutex
	grab       *camera.Grabber
	grabCancel context.CancelFunc
	grabUsed   time.Time

	evMu   sync.Mutex
	events []Event

	watchMu sync.Mutex
	watch   watchState

	feedMu sync.Mutex
	feed   feedState

	http *http.Client
}

// Event is one finished analysis.
type Event struct {
	ID       string           `json:"id"`
	At       time.Time        `json:"at"`
	Check    string           `json:"check"`
	By       string           `json:"by"` // token name, or "watch"
	Verdict  checks.Verdict   `json:"verdict"`
	Each     []checks.Verdict `json:"each"`
	Frame    *camera.Frame    `json:"frame,omitempty"`
	Job      map[string]any   `json:"job,omitempty"`
	Action   string           `json:"action,omitempty"` // "paused" when the watcher stopped the print
	FrameURL string           `json:"frame_url,omitempty"`
}

func New(cfg *Config, tok *Tokens, logger *log.Logger) *Eye {
	e := &Eye{Cfg: cfg, Tokens: tok, Log: logger, http: &http.Client{Timeout: 10 * time.Second}}
	e.loadEvents()
	return e
}

// ---- frames

func (e *Eye) ffmpeg() string {
	if e.Cfg.FFmpeg == "off" {
		return ""
	}
	if e.Cfg.FFmpeg != "" {
		return e.Cfg.FFmpeg
	}
	p, _ := exec.LookPath("ffmpeg")
	return p
}

// Frame returns a still. source: "auto" (the camera service's HTTP snapshot, then live
// WebRTC when ffmpeg is available, then the printer AI's capture), "http", "live", or
// "printer". width 0 means the configured width.
func (e *Eye) Frame(ctx context.Context, source string, width int) (*camera.Frame, error) {
	if width <= 0 || width > e.Cfg.Width {
		width = e.Cfg.Width
	}
	var f *camera.Frame
	var err error
	switch source {
	case "", "auto":
		if e.Cfg.SnapshotURL != "off" {
			if f, err = e.httpFrame(ctx); err == nil {
				break
			}
			e.Log.Printf("http snapshot failed, trying the next source: %v", err)
		}
		if e.ffmpeg() != "" {
			if f, err = e.liveFrame(ctx); err == nil {
				break
			}
			e.Log.Printf("live frame failed, using printer capture: %v", err)
		}
		f, err = e.printerFrame(ctx, width)
	case "http":
		f, err = e.httpFrame(ctx)
	case "live":
		f, err = e.liveFrame(ctx)
	case "printer":
		f, err = e.printerFrame(ctx, width)
	default:
		return nil, fmt.Errorf("source must be auto, http, live or printer")
	}
	if err != nil {
		return nil, err
	}
	if f.Width > width {
		if g, err := shrinkJPEG(f.JPEG, width); err == nil {
			c := *f
			c.JPEG, c.Bytes = g, len(g)
			c.Width, c.Height = width, f.Height*width/f.Width
			f = &c
		}
	}
	return f, nil
}

// httpFrame GETs a JPEG from the printer's camera service (snapshot_url, default
// http://<printer>:8000/snapshot.jpg). It answers in well under a second when it is up, so
// the timeout is short and the WebRTC path is the fallback.
func (e *Eye) httpFrame(ctx context.Context) (*camera.Frame, error) {
	u := e.Cfg.SnapshotURL
	if u == "off" {
		return nil, errors.New("snapshot_url is off")
	}
	if u == "" {
		u = "http://" + e.Cfg.Printer + ":8000/snapshot.jpg"
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http snapshot: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("http snapshot: %w", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("http snapshot: HTTP %d", resp.StatusCode)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("http snapshot: not a JPEG: %w", err)
	}
	return &camera.Frame{JPEG: b, At: time.Now(), Bytes: len(b), Width: cfg.Width, Height: cfg.Height, Source: "http"}, nil
}

// liveFrame keeps a WebRTC session open while frames are being asked for and drops it
// after 90 s without use, so the printer is not streaming to us all day.
func (e *Eye) liveFrame(ctx context.Context) (*camera.Frame, error) {
	bin := e.ffmpeg()
	if bin == "" {
		return nil, errors.New("live frames need ffmpeg (set \"ffmpeg\" in config.json)")
	}
	e.grabMu.Lock()
	if e.grab == nil {
		gctx, cancel := context.WithCancel(context.Background())
		e.grab = &camera.Grabber{SignalURL: "http://" + e.Cfg.Printer + ":8000/call/webrtc_local", FFmpeg: bin, Log: e.Log}
		e.grabCancel = cancel
		go e.grab.Run(gctx)
		go e.reapGrabber()
	}
	g := e.grab
	e.grabUsed = time.Now()
	e.grabMu.Unlock()

	// never wait more than liveWait for a keyframe: Snapshot can block behind another
	// decode, so it runs in its own goroutine and is abandoned when the time is up
	lctx, cancel := context.WithTimeout(ctx, liveWait)
	defer cancel()
	type res struct {
		f   *camera.Frame
		err error
	}
	var stale *camera.Frame
	for {
		ch := make(chan res, 1)
		go func() {
			f, err := g.Snapshot(lctx, 1500*time.Millisecond)
			ch <- res{f, err}
		}()
		var r res
		select {
		case r = <-ch:
		case <-lctx.Done():
			if stale != nil {
				return stale, nil // stale but better than nothing; Frame.Stale says so
			}
			return nil, fmt.Errorf("camera: no live frame within %s", liveWait)
		}
		if r.err == nil && !r.f.Stale {
			return r.f, nil
		}
		if r.err == nil {
			stale = r.f
		}
		select {
		case <-lctx.Done():
			if stale != nil {
				return stale, nil
			}
			if r.err != nil {
				return nil, r.err
			}
			return nil, fmt.Errorf("camera: no live frame within %s", liveWait)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// liveWait caps how long a WebRTC frame may take, keyframe included.
const liveWait = 10 * time.Second

func (e *Eye) reapGrabber() {
	for {
		time.Sleep(15 * time.Second)
		e.grabMu.Lock()
		if e.grab != nil && time.Since(e.grabUsed) > 90*time.Second {
			e.grabCancel()
			e.grab, e.grabCancel = nil, nil
			e.grabMu.Unlock()
			return
		}
		e.grabMu.Unlock()
	}
}

// printerFrame asks k2ctl for the frame the printer's own AI last captured.
func (e *Eye) printerFrame(ctx context.Context, width int) (*camera.Frame, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", e.Cfg.K2ctl+"/api/camera/capture.jpg?w="+strconv.Itoa(width), nil)
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("printer capture: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("printer capture: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	age, _ := strconv.Atoi(resp.Header.Get("X-Capture-Age"))
	f := &camera.Frame{JPEG: b, At: time.Now().Add(-time.Duration(age) * time.Second), Bytes: len(b),
		Stale: age > 60, Source: "printer-ai"}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(b)); err == nil {
		f.Width, f.Height = cfg.Width, cfg.Height
	}
	return f, nil
}

func shrinkJPEG(b []byte, w int) ([]byte, error) {
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	sb := img.Bounds()
	h := sb.Dy() * w / sb.Dx()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(x, y, img.At(sb.Min.X+x*sb.Dx()/w, sb.Min.Y+y*sb.Dy()/h))
		}
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85})
	return out.Bytes(), err
}

// ---- printer status (through k2ctl)

// Status is the part of k2ctl's status a model or agent needs.
type Status struct {
	Online  bool           `json:"online"`
	Job     map[string]any `json:"job"`
	Temps   map[string]any `json:"temps"`
	StockAI map[string]any `json:"stock_ai"` // the printer's own AI switches, as it reports them
	Errors  []any          `json:"errors"`
	Camera  map[string]any `json:"camera"`
	Watch   any            `json:"watch"`
}

func (e *Eye) Status(ctx context.Context) (Status, error) {
	st := Status{Job: map[string]any{}, Temps: map[string]any{}, StockAI: map[string]any{}, Errors: []any{}}
	req, _ := http.NewRequestWithContext(ctx, "GET", e.Cfg.K2ctl+"/api/status", nil)
	resp, err := e.http.Do(req)
	if err != nil {
		return st, fmt.Errorf("k2ctl: %w", err)
	}
	defer resp.Body.Close()
	var raw struct {
		Job    map[string]any `json:"job"`
		Temps  map[string]any `json:"temps"`
		Device map[string]any `json:"device"`
		Errors []any          `json:"errors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return st, fmt.Errorf("k2ctl status: %w", err)
	}
	st.Online = true
	// Progress, layers and times only mean something while a job runs: after one ends the
	// device socket keeps reporting leftovers (seen: "complete" at 10 %, layer 360 of 10000),
	// which misleads a model.
	keys := []string{"state", "file"}
	if s, _ := raw.Job["state"].(string); s == "printing" || s == "paused" {
		keys = append(keys, "progress", "layer", "total_layers", "time_left_s", "elapsed_s")
	}
	for _, k := range keys {
		if v, ok := raw.Job[k]; ok {
			st.Job[k] = v
		}
	}
	st.Temps = raw.Temps
	for _, k := range []string{"aiSw", "aiDetection", "aiPausePrint", "aiFirstFloor", "materialDetect"} {
		if v, ok := raw.Device[k]; ok {
			st.StockAI[k] = v
		}
	}
	if raw.Errors != nil {
		st.Errors = raw.Errors
	}
	e.grabMu.Lock()
	st.Camera = map[string]any{"live_session": e.grab != nil, "live_capable": e.ffmpeg() != ""}
	if e.grab != nil {
		st.Camera["streaming"] = e.grab.Live()
	}
	e.grabMu.Unlock()
	st.Watch = e.watchView()
	return st, nil
}

// promptContext turns status into the few lines a model needs.
func (s Status) promptContext() string {
	if !s.Online {
		return ""
	}
	var b strings.Builder
	j := s.Job
	fmt.Fprintf(&b, "job state: %v\n", j["state"])
	if f, ok := j["file"].(string); ok && f != "" {
		fmt.Fprintf(&b, "file: %s\n", f)
	}
	if p, ok := j["progress"].(float64); ok {
		fmt.Fprintf(&b, "progress: %.0f%%\n", p)
	}
	if l, ok := j["layer"].(float64); ok && l > 0 {
		fmt.Fprintf(&b, "layer: %.0f of %v\n", l, j["total_layers"])
	}
	for _, k := range []string{"nozzle", "bed", "chamber"} {
		if t, ok := s.Temps[k].(map[string]any); ok {
			fmt.Fprintf(&b, "%s: %v C (target %v)\n", k, t["actual"], t["target"])
		}
	}
	return strings.TrimSpace(b.String())
}

// Pause asks k2ctl to pause the print.
func (e *Eye) Pause(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, "POST", e.Cfg.K2ctl+"/api/print/pause", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("k2ctl pause: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	return nil
}

// ---- analysis

// Analyze grabs a frame and runs one check on the given providers.
func (e *Eye) Analyze(ctx context.Context, by, checkID string, providers []string, policy, source string) (*Event, error) {
	chk, err := checks.Get(checkID)
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		providers = e.Cfg.Default
	}
	if policy == "" {
		policy = e.Cfg.Policy
	}
	if policy != "any" && policy != "all" {
		return nil, errors.New("policy must be any or all")
	}
	provs := map[string]llm.Provider{}
	for _, name := range providers {
		pc, ok := e.Cfg.Provider[name]
		if !ok {
			return nil, fmt.Errorf("no provider %q in config", name)
		}
		p, err := llm.New(pc)
		if err != nil {
			return nil, err
		}
		provs[name] = p
	}
	st, _ := e.Status(ctx)
	f, err := e.Frame(ctx, source, 0)
	if err != nil {
		return nil, err
	}
	req := llm.Request{System: checks.System, Prompt: chk.Prompt(st.promptContext()), JPEG: f.JPEG}

	each := make([]checks.Verdict, len(providers))
	var wg sync.WaitGroup
	for i, name := range providers {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			t0 := time.Now()
			text, err := provs[name].Ask(ctx, req)
			v := checks.Verdict{Verdict: "unknown", Issues: []checks.Issue{}}
			if err == nil {
				v, err = checks.Parse(text)
				if err != nil {
					v = checks.Verdict{Verdict: "unknown", Issues: []checks.Issue{}, Raw: clip(text, 500)}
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

	ev := &Event{ID: newID(), At: time.Now().UTC(), Check: chk.ID, By: by,
		Verdict: checks.Combine(each, policy), Each: each, Frame: f, Job: st.Job}
	if ev.Verdict.Verdict == "warn" || ev.Verdict.Verdict == "fail" {
		if err := e.keepFrame(ev.ID, f.JPEG); err == nil {
			ev.FrameURL = "/v1/events/" + ev.ID + "/frame.jpg"
		}
	}
	e.record(ev)
	return ev, nil
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// ---- events: last 500 in memory, all of them in events.jsonl

const keepEvents = 500

func (e *Eye) eventsPath() string { return filepath.Join(e.Cfg.dir, "events.jsonl") }

func (e *Eye) loadEvents() {
	f, err := os.Open(e.eventsPath())
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			e.events = append(e.events, ev)
		}
	}
	if len(e.events) > keepEvents {
		e.events = e.events[len(e.events)-keepEvents:]
	}
}

func (e *Eye) record(ev *Event) {
	e.evMu.Lock()
	defer e.evMu.Unlock()
	e.events = append(e.events, *ev)
	if len(e.events) > keepEvents {
		e.events = e.events[len(e.events)-keepEvents:]
	}
	if b, err := json.Marshal(ev); err == nil {
		if f, err := os.OpenFile(e.eventsPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(b, '\n'))
			f.Close()
		}
	}
}

// Events returns the newest n events, newest first.
func (e *Eye) Events(n int) []Event {
	e.evMu.Lock()
	defer e.evMu.Unlock()
	if n <= 0 || n > len(e.events) {
		n = len(e.events)
	}
	out := make([]Event, 0, n)
	for i := len(e.events) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, e.events[i])
	}
	return out
}

func (e *Eye) framesDir() string { return filepath.Join(e.Cfg.dir, "frames") }

// keepFrame stores a warn/fail frame and prunes the oldest beyond keep_frames.
func (e *Eye) keepFrame(id string, jpg []byte) error {
	dir := e.framesDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jpg"), jpg, 0o600); err != nil {
		return err
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, x := range ents {
		if strings.HasSuffix(x.Name(), ".jpg") {
			names = append(names, x.Name())
		}
	}
	sort.Strings(names) // ids start with the UTC time
	for len(names) > e.Cfg.Watch.KeepFrames {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
	return nil
}

// EventFrame reads a kept frame. ids are checked so the path cannot escape the folder.
func (e *Eye) EventFrame(id string) ([]byte, error) {
	for _, r := range id {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return nil, errors.New("bad id")
		}
	}
	return os.ReadFile(filepath.Join(e.framesDir(), id+".jpg"))
}
