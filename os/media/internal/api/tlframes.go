package api

// The timelapse "so far": the keyframes stored for the print in progress, served one at a
// time as JPEG so a UI can show the print growing before the MP4 exists.
//
// Each stored frame is a self-contained keyframe (SPS + PPS + IDR), so it goes to the
// printer's ffmpeg exactly as /snapshot.jpg does. A keyframe decode costs about 100 ms of
// the K2's two Cortex-A7 cores, so this file is mostly about not doing it: the last
// frameCacheSize decoded JPEGs are kept (by job, index and width), decodes run one at a
// time, and more than decodeBudget decode requests in a second get 429. Video is never
// re-encoded.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/snapshot"
	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
)

const (
	frameCacheSize = 8  // decoded JPEGs kept
	decodeBudget   = 2  // decodes started per second before 429
	frameMinWidth  = 16 // smallest ?w=
	frameMaxWidth  = 1280
)

// frameDecoder turns one stored keyframe into a JPEG. The Snapshotter is the real one.
type frameDecoder interface {
	JPEGAvailable() (bool, string)
	DecodeJPEG(ctx context.Context, annexB []byte, maxW int) ([]byte, error)
}

// Test seams: the decoder (so tests need no ffmpeg) and the clock for the budget.
var (
	newFrameDecoder = func(s *snapshot.Snapshotter) frameDecoder {
		if s == nil {
			return nil
		}
		return s
	}
	frameNow = time.Now
)

type frameKey struct {
	name string
	n, w int
}

type frameEntry struct {
	key frameKey
	jpg []byte
}

// frameCache: the JPEG cache, the decode budget and the one decode worker.
type frameCache struct {
	mu      sync.Mutex
	entries []frameEntry // least recently used first
	starts  []time.Time  // decode starts within the last second

	work sync.Mutex // one decode at a time
}

func newFrameCache() *frameCache { return &frameCache{} }

func (c *frameCache) get(k frameKey) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.entries {
		if e.key == k {
			// move to the end (most recent)
			c.entries = append(append(c.entries[:i:i], c.entries[i+1:]...), e)
			return e.jpg
		}
	}
	return nil
}

func (c *frameCache) put(k frameKey, jpg []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.entries {
		if e.key == k {
			c.entries = append(c.entries[:i:i], c.entries[i+1:]...)
			break
		}
	}
	c.entries = append(c.entries, frameEntry{k, jpg})
	if len(c.entries) > frameCacheSize {
		c.entries = c.entries[len(c.entries)-frameCacheSize:]
	}
}

// admit records one decode request against the budget and reports whether it may run.
func (c *frameCache) admit() bool {
	now := frameNow()
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := c.starts[:0]
	for _, t := range c.starts {
		if now.Sub(t) < time.Second {
			keep = append(keep, t)
		}
	}
	c.starts = keep
	if len(c.starts) >= decodeBudget {
		return false
	}
	c.starts = append(c.starts, now)
	return true
}

func rfc3339OrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// tlFrames: GET /timelapse/frames, what is recorded so far.
func (a *apiServer) tlFrames(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		jsonErr(w, http.StatusMethodNotAllowed, "GET only", nil)
		return
	}
	p := a.d.Timelapse.Progress()
	writeJSON(w, http.StatusOK, map[string]any{
		"active":     p.Active,
		"name":       p.Name,
		"frames":     p.Frames,
		"missed":     p.Missed,
		"started":    rfc3339OrEmpty(p.Started),
		"last_frame": rfc3339OrEmpty(p.LastFrame),
		"width":      p.Width,
		"height":     p.Height,
	})
}

// tlFrame: GET /timelapse/frame/<n>.jpg?w=, stored keyframe n (0-based, or "latest") as a
// JPEG.
func (a *apiServer) tlFrame(w http.ResponseWriter, r *http.Request, rest string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		jsonErr(w, http.StatusMethodNotAllowed, "GET only", nil)
		return
	}
	if strings.HasSuffix(rest, ".bgra") {
		jsonErr(w, http.StatusNotFound, "no BGRA for stored frames; fetch the .jpg and decode it", nil)
		return
	}
	stem, ok := strings.CutSuffix(rest, ".jpg")
	if !ok {
		http.NotFound(w, r)
		return
	}
	latest := stem == "latest"
	n := -1
	if !latest {
		v, err := strconv.Atoi(stem)
		if err != nil || v < 0 || strconv.Itoa(v) != stem {
			jsonErr(w, http.StatusBadRequest, "frame must be a number or \"latest\"", nil)
			return
		}
		n = v
	}
	maxW := 0
	if s := r.URL.Query().Get("w"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < frameMinWidth || v > frameMaxWidth {
			jsonErr(w, http.StatusBadRequest, fmt.Sprintf("w must be %d to %d", frameMinWidth, frameMaxWidth), nil)
			return
		}
		maxW = v
	}

	tl := a.d.Timelapse
	cur := tl.Current()
	if maxW >= cur.Width {
		maxW = 0 // never upscale; the full frame is the same picture
	}
	if n < 0 {
		n = cur.Frames - 1
	}
	if cur.Name == "" || n < 0 || n >= cur.Frames {
		jsonErr(w, http.StatusNotFound, "no such frame", map[string]any{"name": cur.Name, "frames": cur.Frames})
		return
	}
	key := frameKey{cur.Name, n, maxW}
	etag := fmt.Sprintf(`"%s/%d/%d"`, cur.Name, n, maxW)

	h := w.Header()
	h.Set("X-Frame-Index", strconv.Itoa(n))
	h.Set("X-Frame-Count", strconv.Itoa(cur.Frames))
	h.Set("X-Frame-Job", cur.Name)
	if latest {
		h.Set("Cache-Control", "no-store")
	} else {
		// a numbered frame never changes within a job; the ETag carries the job name
		h.Set("Cache-Control", "max-age=86400")
		h.Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	jpg := a.frames.get(key)
	if jpg == nil {
		dec := newFrameDecoder(a.d.Snap)
		if dec == nil {
			jsonErr(w, http.StatusNotImplemented, snapshot.ErrNoJPEG.Error(), map[string]any{"reason": "no snapshotter"})
			return
		}
		if ok, why := dec.JPEGAvailable(); !ok {
			jsonErr(w, http.StatusNotImplemented, snapshot.ErrNoJPEG.Error(), map[string]any{"reason": why})
			return
		}
		if !a.frames.admit() {
			h.Set("Retry-After", "1")
			jsonErr(w, http.StatusTooManyRequests, fmt.Sprintf("at most %d frame decodes a second", decodeBudget), nil)
			return
		}
		var err error
		jpg, err = a.decodeFrame(r.Context(), dec, key)
		if errors.Is(err, timelapse.ErrNoSuchFrame) {
			jsonErr(w, http.StatusNotFound, err.Error(), nil)
			return
		}
		if errors.Is(err, snapshot.ErrNoJPEG) {
			jsonErr(w, http.StatusNotImplemented, err.Error(), nil)
			return
		}
		if err != nil {
			jsonErr(w, http.StatusServiceUnavailable, err.Error(), nil)
			return
		}
	}
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.Itoa(len(jpg)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(jpg)
	}
}

// decodeFrame reads and decodes one frame under the single worker lock, filling the cache.
func (a *apiServer) decodeFrame(ctx context.Context, dec frameDecoder, key frameKey) ([]byte, error) {
	a.frames.work.Lock()
	defer a.frames.work.Unlock()
	if jpg := a.frames.get(key); jpg != nil {
		return jpg, nil // decoded by the request ahead of us
	}
	sf, err := a.d.Timelapse.ReadFrame(key.name, key.n)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	jpg, err := dec.DecodeJPEG(ctx, sf.Data, key.w)
	if err != nil {
		return nil, err
	}
	a.frames.put(key, jpg)
	return jpg, nil
}
