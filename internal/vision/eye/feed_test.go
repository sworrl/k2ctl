package eye

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/internal/vision/llm"
)

func testJPEG(t *testing.T, shade uint8) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{shade, shade, shade, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// fakes: k2ctl (status, capture, and a pause route that must never be hit), an
// OpenAI-compatible model, and Moonraker's extension request endpoint.
type fakes struct {
	k2ctl, model, moon *httptest.Server
	mu                 sync.Mutex
	shots              int
	layer              float64
	reply              string
	prompts            []string
	imgWidths          []int
	posts              []map[string]any
	moonStatus         int
	moonBody           string
	paused             bool
}

func newFakes(t *testing.T) *fakes {
	f := &fakes{layer: 40, moonStatus: 200, moonBody: `{"result":{"accepted":true}}`,
		reply: "```json\n{\"verdict\":\"not_feeding\",\"confidence\":0.9,\"summary\":\"nozzle moving, nothing new\"}\n```"}
	f.k2ctl = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/api/status":
			json.NewEncoder(w).Encode(map[string]any{"job": map[string]any{"state": "printing", "file": "tpu.gcode",
				"layer": f.layer, "total_layers": 300.0, "elapsed_s": 900.0}})
		case "/api/camera/capture.jpg":
			f.shots++
			w.Header().Set("X-Capture-Age", "0")
			w.Write(testJPEG(t, uint8(40*f.shots)))
		case "/api/print/pause":
			f.paused = true
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	}))
	f.model = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		for _, part := range req.Messages[len(req.Messages)-1].Content.([]any) {
			p := part.(map[string]any)
			switch p["type"] {
			case "text":
				f.prompts = append(f.prompts, p["text"].(string))
			case "image_url":
				u := p["image_url"].(map[string]any)["url"].(string)
				raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "data:image/jpeg;base64,"))
				if c, err := jpeg.DecodeConfig(bytes.NewReader(raw)); err == nil {
					f.imgWidths = append(f.imgWidths, c.Width)
				}
			}
		}
		reply := f.reply
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	f.moon = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/server/extensions/request" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.posts = append(f.posts, body)
		st, b := f.moonStatus, f.moonBody
		f.mu.Unlock()
		w.WriteHeader(st)
		io.WriteString(w, b)
	}))
	t.Cleanup(func() { f.k2ctl.Close(); f.model.Close(); f.moon.Close() })
	return f
}

func (f *fakes) eye(t *testing.T) *Eye {
	cfg := Defaults()
	cfg.Printer = "127.0.0.1"
	cfg.K2ctl = f.k2ctl.URL
	cfg.FFmpeg = "off"
	cfg.SnapshotURL = "off"
	cfg.Provider = map[string]llm.Config{"fake": {Kind: "openai", BaseURL: f.model.URL + "/v1", Model: "m"}}
	cfg.Feed.Providers = []string{"fake"}
	cfg.Feed.K2core = f.moon.URL
	cfg.Feed.PairGapS = 1
	cfg.SetDir(t.TempDir())
	return New(&cfg, &Tokens{}, log.New(io.Discard, "", 0))
}

func TestFeedOncePostsPairVerdict(t *testing.T) {
	f := newFakes(t)
	e := f.eye(t)
	st, err := e.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.FeedOnce(context.Background(), st, e.Cfg.Feed)
	if err != nil {
		t.Fatal(err)
	}
	if v.Verdict != "not_feeding" || v.Confidence != 0.9 {
		t.Fatalf("verdict %+v", v)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.shots != 2 || len(f.imgWidths) != 1 || f.imgWidths[0] != 2*960+8 {
		t.Fatalf("want two frames side by side, got %d shots, widths %v", f.shots, f.imgWidths)
	}
	if !strings.Contains(f.prompts[0], "LEFT was taken about 1 s before RIGHT") {
		t.Fatalf("prompt: %s", f.prompts[0])
	}
	if len(f.posts) != 1 {
		t.Fatalf("posts: %v", f.posts)
	}
	p := f.posts[0]
	args, _ := p["arguments"].(map[string]any)
	if p["agent"] != "k2core" || p["method"] != "k2core_feed_evidence" || args["source"] != "k2eye" ||
		args["kind"] != "verdict" || args["verdict"] != "not_feeding" || args["confidence"] != 0.9 || args["ts"] == nil {
		t.Fatalf("post body: %v", p)
	}
	if f.paused {
		t.Fatal("the feed check must never pause")
	}
	if fv := e.feedView()["state"].(feedState); fv.Posted != 1 || fv.Frames != 2 {
		t.Fatalf("state: %+v", fv)
	}
}

func TestFeedOnceEarlyLayerIsLowConfidence(t *testing.T) {
	f := newFakes(t)
	f.layer = 1
	e := f.eye(t)
	st, _ := e.Status(context.Background())
	v, err := e.FeedOnce(context.Background(), st, e.Cfg.Feed)
	if err != nil {
		t.Fatal(err)
	}
	if v.Confidence > 0.1+1e-9 {
		t.Fatalf("layer 1 confidence %v, want at most 0.1", v.Confidence)
	}
	if c := f.posts[0]["arguments"].(map[string]any)["confidence"].(float64); c > 0.1 {
		t.Fatalf("posted confidence %v", c)
	}
}

func TestFeedOnceUnknownAndGarbage(t *testing.T) {
	f := newFakes(t)
	f.reply = "I can't really tell from here."
	e := f.eye(t)
	st, _ := e.Status(context.Background())
	v, _ := e.FeedOnce(context.Background(), st, e.Cfg.Feed)
	if v.Verdict != "unknown" || v.Confidence != 0 {
		t.Fatalf("unparseable reply: %+v", v)
	}
	if args := f.posts[0]["arguments"].(map[string]any); args["verdict"] != "unknown" || args["confidence"] != 0.0 {
		t.Fatalf("posted %v", args)
	}
	cfg := e.Cfg.Feed
	cfg.PostUnknown = false
	cfg.PairGapS = 0
	if _, err := e.FeedOnce(context.Background(), st, cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.posts) != 1 {
		t.Fatalf("unknown must not be posted with post_unknown off: %d posts", len(f.posts))
	}
}

func TestFeedOncePrinterUnreachable(t *testing.T) {
	f := newFakes(t)
	e := f.eye(t)
	st, _ := e.Status(context.Background())
	f.moon.Close()
	if _, err := e.FeedOnce(context.Background(), st, e.Cfg.Feed); err == nil {
		t.Fatal("want an error when k2core is unreachable")
	}
	if fv := e.feedView()["state"].(feedState); fv.PostFails != 1 || fv.LastError == "" {
		t.Fatalf("state: %+v", fv)
	}
}

func TestPostFeedEvidenceErrors(t *testing.T) {
	f := newFakes(t)
	ev := FeedEvidence{Source: "k2eye", Kind: "verdict", Verdict: "feeding", Confidence: .5}
	hc := &http.Client{}
	ctx := context.Background()
	if err := PostFeedEvidence(ctx, hc, f.moon.URL, "k2core", "k2core_feed_evidence", "", ev); err != nil {
		t.Fatal(err)
	}
	f.moonStatus, f.moonBody = 404, `{"error":{"code":404,"message":"Agent k2core not connected"}}`
	if err := PostFeedEvidence(ctx, hc, f.moon.URL, "k2core", "k2core_feed_evidence", "", ev); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("HTTP 404: %v", err)
	}
	f.moonStatus, f.moonBody = 200, `{"error":{"code":-32601,"message":"Method not found"}}`
	if err := PostFeedEvidence(ctx, hc, f.moon.URL, "k2core", "k2core_feed_evidence", "", ev); err == nil || !strings.Contains(err.Error(), "Method not found") {
		t.Fatalf("JSON-RPC error: %v", err)
	}
}

func TestPostFeedEvidenceAPIKey(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Api-Key")
		io.WriteString(w, `{"result":"ok"}`)
	}))
	defer srv.Close()
	if err := PostFeedEvidence(context.Background(), srv.Client(), srv.URL+"/", "k2core", "m", "secret", FeedEvidence{}); err != nil {
		t.Fatal(err)
	}
	if got != "secret" {
		t.Fatalf("api key header %q", got)
	}
}

func TestFrameTriesHTTPSnapshotFirst(t *testing.T) {
	f := newFakes(t)
	var hits int
	snap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write(testJPEG(t, 200))
	}))
	defer snap.Close()
	e := f.eye(t)
	e.Cfg.SnapshotURL = snap.URL + "/snapshot.jpg"
	fr, err := e.Frame(context.Background(), "auto", 0)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Source != "http" || hits != 1 || f.shots != 0 || fr.Width != 320 {
		t.Fatalf("source %s, snapshot hits %d, printer captures %d, width %d", fr.Source, hits, f.shots, fr.Width)
	}

	// snapshot down: falls through to the printer capture (ffmpeg is off in the test)
	snap.Close()
	fr, err = e.Frame(context.Background(), "auto", 0)
	if err != nil || fr.Source != "printer-ai" {
		t.Fatalf("fallback: %+v %v", fr, err)
	}
	if _, err := e.Frame(context.Background(), "http", 0); err == nil {
		t.Fatal("source http with the snapshot down must fail")
	}
}

func TestHTTPSnapshotTimesOut(t *testing.T) {
	f := newFakes(t)
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(block)
	e := f.eye(t)
	e.Cfg.SnapshotURL = slow.URL
	t0 := time.Now()
	if _, err := e.httpFrame(context.Background()); err == nil {
		t.Fatal("want timeout")
	}
	if d := time.Since(t0); d > 4*time.Second {
		t.Fatalf("snapshot waited %s", d)
	}
}
