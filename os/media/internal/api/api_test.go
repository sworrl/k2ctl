package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/camera"
	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/screen"
	"github.com/sworrl/k2ctl/os/media/internal/snapshot"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
	"github.com/sworrl/k2ctl/os/media/internal/webrtcsrv"
)

func setup(t *testing.T, o Options) (http.Handler, *Deps) {
	t.Helper()
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	testutil.Feed(ctx, t, h, 30)
	w, err := webrtcsrv.New(webrtcsrv.Config{}, h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	tl, err := timelapse.New(timelapse.Config{Dir: t.TempDir(), MinFreeMB: 1}, h)
	if err != nil {
		t.Fatal(err)
	}
	d := &Deps{
		Version: "test", Started: time.Now(), Hub: h, Camera: camera.New(camera.Config{}, h),
		WebRTC: w, Snap: snapshot.New(h, "off"), Timelapse: tl,
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		d.Screen = screen.New(screen.Config{FFmpeg: p, Linger: 200 * time.Millisecond}, h)
		t.Cleanup(d.Screen.Close)
	}
	time.Sleep(1200 * time.Millisecond) // a keyframe
	return Handler(d, o), d
}

func do(h http.Handler, method, path, remote string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestParseAllow(t *testing.T) {
	n, err := ParseAllow([]string{"private", "203.0.113.7"})
	if err != nil || len(n) != len(PrivateNets)+1 {
		t.Fatalf("%v %d", err, len(n))
	}
	if n, _ := ParseAllow([]string{"private", "any"}); n != nil {
		t.Fatal("any must disable the filter")
	}
	if _, err := ParseAllow([]string{"nonsense"}); err == nil {
		t.Fatal("bad entry accepted")
	}
}

func TestAccessControl(t *testing.T) {
	allow, _ := ParseAllow([]string{"private"})
	h, _ := setup(t, Options{Allow: allow, CORSOrigin: "*"})
	if w := do(h, "GET", "/status", "192.168.13.50:5000", nil); w.Code != 200 {
		t.Fatalf("LAN client: %d", w.Code)
	}
	if w := do(h, "GET", "/status", "100.101.102.103:5000", nil); w.Code != 200 {
		t.Fatalf("VPN client: %d", w.Code)
	}
	if w := do(h, "GET", "/status", "203.0.113.9:5000", nil); w.Code != 403 {
		t.Fatalf("internet client: %d", w.Code)
	}
	w := do(h, "OPTIONS", "/call/webrtc_local", "10.0.0.2:1", nil)
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}
}

func TestToken(t *testing.T) {
	h, _ := setup(t, Options{Token: "s3cret"})
	if w := do(h, "GET", "/status", "10.0.0.2:1", nil); w.Code != 401 {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := do(h, "GET", "/status", "10.0.0.2:1", map[string]string{"Authorization": "Bearer s3cret"}); w.Code != 200 {
		t.Fatalf("bearer: %d", w.Code)
	}
	if w := do(h, "GET", "/status?token=s3cret", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("query token: %d", w.Code)
	}
}

func TestSnapshots(t *testing.T) {
	h, _ := setup(t, Options{})
	w := do(h, "GET", "/snapshot.h264", "10.0.0.2:1", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "video/h264" {
		t.Fatalf("h264 snapshot: %d", w.Code)
	}
	au := h264x.SplitAnnexB(w.Body.Bytes())
	if s, p := h264x.ParamSets(au); s == nil || p == nil || !h264x.HasIDR(au) {
		t.Fatal("snapshot is not a self-contained keyframe")
	}
	w = do(h, "GET", "/snapshot.jpg", "10.0.0.2:1", nil)
	if w.Code != 501 {
		t.Fatalf("jpeg without ffmpeg: %d", w.Code)
	}
	var e map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	if e["h264_snapshot"] != "/snapshot.h264" {
		t.Fatalf("501 body should point to the H.264 snapshot: %s", w.Body.String())
	}
}

func TestStatusAndTimelapse(t *testing.T) {
	h, d := setup(t, Options{})
	w := do(h, "GET", "/status", "10.0.0.2:1", nil)
	var st map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"camera", "stream", "webrtc", "snapshot", "timelapse", "process"} {
		if st[k] == nil {
			t.Errorf("status lacks %s", k)
		}
	}
	if w := do(h, "POST", "/timelapse/start?name=t1", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/timelapse/frame", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("frame: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/timelapse/finish", "10.0.0.2:1", nil); w.Code != 200 {
		t.Fatalf("finish: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "GET", "/timelapse/files/t1.mp4", "10.0.0.2:1", nil); w.Code != 200 || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("download: %d", w.Code)
	}
	// nothing outside the timelapse dir
	secret := filepath.Join(filepath.Dir(d.Timelapse.Dir()), "secret.mp4")
	_ = os.WriteFile(secret, []byte("x"), 0o644)
	for _, p := range []string{"/timelapse/files/../secret.mp4", "/timelapse/files/..%2Fsecret.mp4", "/timelapse/files/.k2cam"} {
		if w := do(h, "GET", p, "10.0.0.2:1", nil); w.Code == 200 {
			t.Errorf("%s served", p)
		}
	}
	if w := do(h, "GET", "/timelapse/frame", "10.0.0.2:1", nil); w.Code != 405 {
		t.Fatalf("GET action: %d", w.Code)
	}
}

func TestScreenFeed(t *testing.T) {
	h, d := setup(t, Options{Token: "abc"})
	if d.Screen == nil {
		t.Skip("no ffmpeg")
	}
	if w := do(h, "GET", "/screen/frame?w=440&h=330", "192.168.13.50:5000", map[string]string{"Authorization": "Bearer abc"}); w.Code != 403 {
		t.Fatalf("LAN client got the local screen feed: %d", w.Code)
	}
	// local client: no token needed
	w := do(h, "GET", "/screen/frame?w=440&h=330", "127.0.0.1:5000", nil)
	if w.Code != 200 || w.Body.Len() != 440*330*4 || w.Header().Get("X-Width") != "440" {
		t.Fatalf("frame: %d, %d bytes, %v", w.Code, w.Body.Len(), w.Header())
	}
	if w := do(h, "GET", "/screen/frame?w=9000&h=1", "127.0.0.1:5000", nil); w.Code != 400 {
		t.Fatalf("bad size: %d", w.Code)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/screen/stream?w=320&h=180&fps=10&mode=smooth")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var lastSeq uint32
	t0 := time.Now()
	for i := 0; i < 8; i++ {
		hdr := make([]byte, ScreenHeaderSize)
		if _, err := io.ReadFull(resp.Body, hdr); err != nil {
			t.Fatal(err)
		}
		if string(hdr[:4]) != ScreenMagic {
			t.Fatalf("magic %q", hdr[:4])
		}
		fw, fh := binary.LittleEndian.Uint16(hdr[4:6]), binary.LittleEndian.Uint16(hdr[6:8])
		n := binary.LittleEndian.Uint32(hdr[8:12])
		seq := binary.LittleEndian.Uint32(hdr[12:16])
		if fw != 320 || fh != 180 || n != 320*180*4 || seq <= lastSeq {
			t.Fatalf("header w=%d h=%d len=%d seq=%d", fw, fh, n, seq)
		}
		lastSeq = seq
		if _, err := io.CopyN(io.Discard, resp.Body, int64(n)); err != nil {
			t.Fatal(err)
		}
	}
	// 8 frames at fps=10 must take at least 0.6 s (pacing)
	if el := time.Since(t0); el < 600*time.Millisecond {
		t.Fatalf("not paced: 8 frames in %v", el)
	}
	resp.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for len(d.Screen.Decoders()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("decoder still running after the client left")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
