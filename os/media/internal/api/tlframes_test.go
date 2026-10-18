package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/snapshot"
)

// fakeDecoder stands in for ffmpeg: it records what it was given and returns a JPEG
// header followed by the input, so tests can check the exact bytes handed over.
type fakeDecoder struct {
	mu    sync.Mutex
	calls int
	lastW int
	last  []byte
	fail  error
}

func (f *fakeDecoder) JPEGAvailable() (bool, string) { return true, "" }

func (f *fakeDecoder) DecodeJPEG(_ context.Context, annexB []byte, maxW int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastW = maxW
	f.last = append([]byte(nil), annexB...)
	if f.fail != nil {
		return nil, f.fail
	}
	return append([]byte{0xff, 0xd8, byte(maxW >> 8), byte(maxW)}, annexB...), nil
}

func (f *fakeDecoder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func useFakeDecoder(t *testing.T) *fakeDecoder {
	t.Helper()
	fd := &fakeDecoder{}
	prev, prevNow := newFrameDecoder, frameNow
	newFrameDecoder = func(*snapshot.Snapshotter) frameDecoder { return fd }
	t.Cleanup(func() { newFrameDecoder, frameNow = prev, prevNow })
	return fd
}

// writeFakeJob writes <name>.h264 and <name>.idx the way the recorder does.
func writeFakeJob(t *testing.T, workDir, name string, frames [][]byte) {
	t.Helper()
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var raw, idx []byte
	for _, f := range frames {
		var rec [12]byte
		binary.LittleEndian.PutUint64(rec[0:8], uint64(len(raw)))
		binary.LittleEndian.PutUint32(rec[8:12], uint32(len(f)))
		raw = append(raw, f...)
		idx = append(idx, rec[:]...)
	}
	if err := os.WriteFile(filepath.Join(workDir, name+".h264"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, name+".idx"), idx, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTimelapseFramesJSON(t *testing.T) {
	h, d := setup(t, Options{})
	get := func() map[string]any {
		t.Helper()
		w := do(h, "GET", "/timelapse/frames", "10.0.0.2:1", nil)
		if w.Code != 200 {
			t.Fatalf("frames: %d %s", w.Code, w.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"active", "name", "frames", "missed", "started", "last_frame", "width", "height"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("frames JSON lacks %s: %s", k, w.Body.String())
			}
		}
		return m
	}
	// nothing recorded
	if m := get(); m["active"] != false || m["frames"] != 0.0 || m["name"] != "" || m["started"] != "" || m["width"] != 1280.0 {
		t.Fatalf("empty: %v", m)
	}
	// a finished job's files left on disk
	writeFakeJob(t, d.Timelapse.WorkDir(), "old_job", [][]byte{[]byte("a"), []byte("bb")})
	if m := get(); m["active"] != false || m["frames"] != 2.0 || m["name"] != "old_job" || m["last_frame"] == "" {
		t.Fatalf("old files: %v", m)
	}
	// a live job
	if w := do(h, "POST", "/timelapse/start?name=live", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("start: %d", w.Code)
	}
	if w := do(h, "POST", "/timelapse/frame", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("frame: %d %s", w.Code, w.Body.String())
	}
	m := get()
	if m["active"] != true || m["name"] != "live" || m["frames"] != 1.0 || m["missed"] != 0.0 || m["started"] == "" || m["last_frame"] == "" {
		t.Fatalf("live: %v", m)
	}
	if _, err := time.Parse(time.RFC3339, m["started"].(string)); err != nil {
		t.Fatalf("started not RFC3339: %v", m["started"])
	}
	if m["width"] != 1280.0 || m["height"] != 720.0 {
		t.Fatalf("size: %v", m)
	}
	if w := do(h, "POST", "/timelapse/cancel", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("cancel: %d", w.Code)
	}
}

func TestTimelapseFrameJPEG(t *testing.T) {
	fd := useFakeDecoder(t)
	// a second passes between requests: the budget is TestTimelapseFrameCacheAndBudget's job
	clock := time.Unix(1_700_000_000, 0)
	frameNow = func() time.Time { clock = clock.Add(time.Second); return clock }
	h, d := setup(t, Options{})
	frames := [][]byte{[]byte("frame-0"), []byte("frame-1"), bytes.Repeat([]byte{7}, 3000)}
	writeFakeJob(t, d.Timelapse.WorkDir(), "job_a", frames)

	w := do(h, "GET", "/timelapse/frame/1.jpg", "10.0.0.2:1", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("frame 1: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Frame-Index") != "1" || w.Header().Get("X-Frame-Count") != "3" || w.Header().Get("Cache-Control") != "max-age=86400" || w.Header().Get("ETag") == "" {
		t.Fatalf("headers: %v", w.Header())
	}
	if !bytes.Equal(fd.last, frames[1]) || fd.lastW != 0 {
		t.Fatalf("decoder got %q w=%d", fd.last, fd.lastW)
	}
	if !bytes.Equal(w.Body.Bytes()[4:], frames[1]) {
		t.Fatal("body is not the decoder's output")
	}
	// cached: same frame again costs no decode; conditional request gets 304
	do(h, "GET", "/timelapse/frame/1.jpg", "10.0.0.2:1", nil)
	if fd.count() != 1 {
		t.Fatalf("decoded %d times", fd.count())
	}
	if w := do(h, "GET", "/timelapse/frame/1.jpg", "10.0.0.2:1", map[string]string{"If-None-Match": w.Header().Get("ETag")}); w.Code != 304 {
		t.Fatalf("etag: %d", w.Code)
	}
	// latest
	w = do(h, "GET", "/timelapse/frame/latest.jpg", "10.0.0.2:1", nil)
	if w.Code != 200 || w.Header().Get("X-Frame-Index") != "2" || w.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(fd.last, frames[2]) {
		t.Fatalf("latest: %d %v", w.Code, w.Header())
	}
	// latest and its number share a cache entry
	do(h, "GET", "/timelapse/frame/2.jpg", "10.0.0.2:1", nil)
	if fd.count() != 2 {
		t.Fatalf("latest not shared with its index: %d decodes", fd.count())
	}
	// scaled: a different cache entry, width passed through
	w = do(h, "GET", "/timelapse/frame/1.jpg?w=320", "10.0.0.2:1", nil)
	if w.Code != 200 || fd.lastW != 320 || fd.count() != 3 {
		t.Fatalf("scaled: %d w=%d decodes=%d", w.Code, fd.lastW, fd.count())
	}
	// w at or above the picture width means the full frame (never upscaled): cache hit
	if w := do(h, "GET", "/timelapse/frame/1.jpg?w=1280", "10.0.0.2:1", nil); w.Code != 200 || fd.count() != 3 {
		t.Fatalf("w=1280: %d decodes=%d", w.Code, fd.count())
	}
	for _, p := range []string{"/timelapse/frame/1.jpg?w=5", "/timelapse/frame/1.jpg?w=9999", "/timelapse/frame/1.jpg?w=abc", "/timelapse/frame/-1.jpg", "/timelapse/frame/01.jpg", "/timelapse/frame/x.jpg"} {
		if w := do(h, "GET", p, "10.0.0.2:1", nil); w.Code != 400 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/timelapse/frame/3.jpg", "/timelapse/frame/1.png", "/timelapse/frame/1.bgra?w=440&h=330", "/timelapse/frame/"} {
		if w := do(h, "GET", p, "10.0.0.2:1", nil); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if w := do(h, "POST", "/timelapse/frame/1.jpg", "10.0.0.2:1", nil); w.Code != 405 {
		t.Fatalf("POST: %d", w.Code)
	}
	// decoder failure
	fd.fail = errors.New("boom")
	if w := do(h, "GET", "/timelapse/frame/0.jpg", "10.0.0.2:1", nil); w.Code != 503 {
		t.Fatalf("decode error: %d", w.Code)
	}
	fd.fail = nil
	// no files at all
	os.RemoveAll(d.Timelapse.WorkDir())
	if w := do(h, "GET", "/timelapse/frame/latest.jpg", "10.0.0.2:1", nil); w.Code != 404 {
		t.Fatalf("no job: %d", w.Code)
	}
}

func TestTimelapseFrameCacheAndBudget(t *testing.T) {
	fd := useFakeDecoder(t)
	now := time.Unix(1_700_000_000, 0)
	frameNow = func() time.Time { return now }
	h, d := setup(t, Options{})
	var frames [][]byte
	for i := 0; i < 12; i++ {
		frames = append(frames, []byte{byte(i), 1, 2, 3})
	}
	writeFakeJob(t, d.Timelapse.WorkDir(), "job_b", frames)
	get := func(n string) int {
		return do(h, "GET", "/timelapse/frame/"+n+".jpg", "10.0.0.2:1", nil).Code
	}
	// two decodes in one second pass, the third is refused
	if c := get("0"); c != 200 {
		t.Fatalf("first: %d", c)
	}
	if c := get("1"); c != 200 {
		t.Fatalf("second: %d", c)
	}
	w := do(h, "GET", "/timelapse/frame/2.jpg", "10.0.0.2:1", nil)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("third: %d %v", w.Code, w.Header())
	}
	// cache hits are free
	if c := get("0"); c != 200 {
		t.Fatalf("cached under budget: %d", c)
	}
	if fd.count() != 2 {
		t.Fatalf("decodes %d", fd.count())
	}
	// a second later the budget is back
	now = now.Add(time.Second)
	if c := get("2"); c != 200 {
		t.Fatalf("after a second: %d", c)
	}
	// the cache holds 8: decode 9 distinct frames, the first one is gone, a recent one stays
	for i := 3; i <= 10; i++ {
		now = now.Add(time.Second)
		if c := get(strconv.Itoa(i)); c != 200 {
			t.Fatalf("frame %d: %d", i, c)
		}
	}
	before := fd.count()
	now = now.Add(time.Second)
	get("10") // recent: hit
	if fd.count() != before {
		t.Fatal("recent frame evicted")
	}
	get("0") // oldest: evicted
	if fd.count() != before+1 {
		t.Fatal("oldest frame still cached after 8 newer ones")
	}
}

func TestTimelapseFrameNoFFmpeg(t *testing.T) {
	h, d := setup(t, Options{}) // Snap is "off": the real decoder answers ErrNoJPEG
	writeFakeJob(t, d.Timelapse.WorkDir(), "job_c", [][]byte{[]byte("x")})
	w := do(h, "GET", "/timelapse/frame/0.jpg", "10.0.0.2:1", nil)
	if w.Code != 501 {
		t.Fatalf("no ffmpeg: %d %s", w.Code, w.Body.String())
	}
	// the JSON side still works without a decoder
	if w := do(h, "GET", "/timelapse/frames", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("frames: %d", w.Code)
	}
}

func TestTimelapseFrameAccess(t *testing.T) {
	useFakeDecoder(t)
	allow, _ := ParseAllow([]string{"private"})
	h, d := setup(t, Options{Allow: allow, Token: "s3cret"})
	writeFakeJob(t, d.Timelapse.WorkDir(), "job_d", [][]byte{[]byte("x")})
	if w := do(h, "GET", "/timelapse/frame/0.jpg", "203.0.113.9:1", nil); w.Code != 403 {
		t.Fatalf("internet client: %d", w.Code)
	}
	if w := do(h, "GET", "/timelapse/frames", "10.0.0.2:1", nil); w.Code != 401 {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := do(h, "GET", "/timelapse/frame/0.jpg?token=s3cret", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("token: %d", w.Code)
	}
	if w := do(h, "GET", "/timelapse/frame/0.jpg", "127.0.0.1:1", nil); w.Code != 200 {
		t.Fatalf("loopback without token: %d", w.Code)
	}
}
