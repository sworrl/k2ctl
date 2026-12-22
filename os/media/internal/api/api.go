// Package api is k2cam's HTTP side on port 8000: the stock-compatible WebRTC signaling,
// WHEP, status, stills, a raw H.264 stream and timelapse control.
package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/camera"
	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/moonraker"
	"github.com/sworrl/k2ctl/os/media/internal/rtspsrv"
	"github.com/sworrl/k2ctl/os/media/internal/screen"
	"github.com/sworrl/k2ctl/os/media/internal/snapshot"
	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
	"github.com/sworrl/k2ctl/os/media/internal/webrtcsrv"
)

// Deps are the parts the API reports on and drives. Nil parts are reported as disabled.
type Deps struct {
	Version   string
	Started   time.Time
	Hub       *hub.Hub
	Camera    *camera.Camera
	WebRTC    *webrtcsrv.Server
	RTSP      *rtspsrv.Server
	RTSPAddr  string
	Snap      *snapshot.Snapshotter
	Timelapse *timelapse.Manager
	Moonraker *moonraker.Agent
	Screen    *screen.Feed
	// Event, when set, is called after timelapse actions (Moonraker agent event).
	Event func(event string, data any)
}

// Options for access control.
type Options struct {
	Allow      []*net.IPNet // nil = everyone
	CORSOrigin string       // "*" for compatibility with the stock streamer
	Token      string       // "" = none
	MaxStreams int          // concurrent /stream.h264 clients
}

// PrivateNets are the default allowed client ranges: loopback, RFC 1918, link-local,
// CGNAT (VPNs such as Tailscale) and IPv6 ULA/link-local.
var PrivateNets = []string{
	"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16",
	"100.64.0.0/10", "::1/128", "fc00::/7", "fe80::/10",
}

// ParseAllow turns entries (CIDR, single IP, "private" or "any") into networks.
// "any" returns nil (no restriction).
func ParseAllow(entries []string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, e := range entries {
		e = strings.TrimSpace(e)
		switch e {
		case "":
			continue
		case "any":
			return nil, nil
		case "private":
			for _, p := range PrivateNets {
				_, n, _ := net.ParseCIDR(p)
				out = append(out, n)
			}
			continue
		}
		if !strings.Contains(e, "/") {
			if ip := net.ParseIP(e); ip != nil {
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				e = fmt.Sprintf("%s/%d", e, bits)
			}
		}
		_, n, err := net.ParseCIDR(e)
		if err != nil {
			return nil, fmt.Errorf("allow entry %q: %w", e, err)
		}
		out = append(out, n)
	}
	return out, nil
}

// Handler builds the HTTP handler.
func Handler(d *Deps, o Options) http.Handler {
	if o.MaxStreams <= 0 {
		o.MaxStreams = 4
	}
	a := &apiServer{d: d, o: o, frames: newFrameCache()}
	mux := http.NewServeMux()
	mux.HandleFunc("/", a.index)
	mux.HandleFunc("/status", a.status)
	mux.HandleFunc("/snapshot.h264", a.snapH264)
	mux.HandleFunc("/snapshot.jpg", a.snapJPEG)
	mux.HandleFunc("/snapshot", a.snapJPEG)
	mux.HandleFunc("/stream.h264", a.stream)
	mux.HandleFunc("/timelapse", a.tlStatus)
	mux.HandleFunc("/timelapse/", a.tlAction)
	mux.HandleFunc("/screen/frame", a.screenFrame)
	mux.HandleFunc("/screen/stream", a.screenStream)
	if d.WebRTC != nil {
		mux.HandleFunc("/call/webrtc_local", d.WebRTC.HandleCompat)
		mux.HandleFunc("/whep", d.WebRTC.HandleWHEP)
		mux.HandleFunc("/whep/", d.WebRTC.HandleWHEP)
	}
	return a.guard(mux)
}

type apiServer struct {
	d       *Deps
	o       Options
	streams atomic.Int32
	frames  *frameCache // decoded timelapse frames (tlframes.go)
}

func (a *apiServer) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.o.CORSOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", a.o.CORSOrigin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-K2cam-Token")
			w.Header().Set("Access-Control-Expose-Headers", "Location")
		}
		if !a.allowed(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// local processes (k2screen, k2core) are trusted; the token guards the network side
		if a.o.Token != "" && !isLoopback(r) && !a.tokenOK(r) {
			http.Error(w, "token required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *apiServer) allowed(r *http.Request) bool {
	if a.o.Allow == nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range a.o.Allow {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (a *apiServer) tokenOK(r *http.Request) bool {
	t := r.Header.Get("X-K2cam-Token")
	if t == "" {
		t = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if t == "" {
		t = r.URL.Query().Get("token")
	}
	return t == a.o.Token
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string, extra map[string]any) {
	m := map[string]any{"error": msg}
	for k, v := range extra {
		m[k] = v
	}
	writeJSON(w, code, m)
}

func (a *apiServer) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, `k2cam %s

POST /call/webrtc_local   WebRTC, base64 JSON offer -> base64 JSON answer (stock compatible)
POST /whep                WebRTC, application/sdp offer -> answer (WHEP)
GET  /status              JSON status
GET  /snapshot.h264       newest keyframe as H.264 (decode on the client)
GET  /snapshot.jpg        JPEG, only if ffmpeg is on the printer
GET  /stream.h264         live raw H.264 (Annex-B) over HTTP
GET  /timelapse           timelapse state and finished files
POST /timelapse/{start,frame,finish,cancel}
GET  /timelapse/files/<name>.mp4
GET  /timelapse/frames    frames recorded so far (JSON)
GET  /timelapse/frame/<n>.jpg[?w=]  stored frame n (0-based, or "latest") as JPEG
GET  /screen/frame?w=&h=[&mode=key|smooth] raw BGRA frame, 127.0.0.1 only (touchscreen)
GET  /screen/stream?w=&h=&fps=[&mode=]     framed BGRA stream, 127.0.0.1 only
RTSP %s
`, a.d.Version, rtspURL(r, a.d.RTSPAddr))
}

func rtspURL(r *http.Request, addr string) string {
	if addr == "" {
		return "disabled"
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	_, port, _ := net.SplitHostPort(addr)
	return fmt.Sprintf("rtsp://%s:%s/live", host, port)
}

func (a *apiServer) status(w http.ResponseWriter, r *http.Request) {
	d := a.d
	frames, bytes, gen := d.Hub.Stats()
	st := map[string]any{
		"version":     d.Version,
		"uptime_s":    int(time.Since(d.Started).Seconds()),
		"camera":      d.Camera.State(),
		"stream":      a.streamInfo(frames, bytes, gen),
		"rtsp":        map[string]any{"enabled": d.RTSP != nil, "url": rtspURL(r, d.RTSPAddr), "readers": rtspReaders(d.RTSP)},
		"http_h264":   map[string]any{"clients": a.streams.Load(), "max": a.o.MaxStreams},
		"subscribers": d.Hub.Subscribers(),
		"process":     procInfo(),
	}
	if d.WebRTC != nil {
		st["webrtc"] = map[string]any{"stats": d.WebRTC.Stats(), "sessions": d.WebRTC.Sessions()}
	}
	if d.Snap != nil {
		ok, why := d.Snap.JPEGAvailable()
		st["snapshot"] = map[string]any{"h264": "/snapshot.h264", "jpeg": ok, "jpeg_note": why}
	}
	if d.Timelapse != nil {
		st["timelapse"] = d.Timelapse.Status()
	}
	if d.Moonraker != nil {
		st["moonraker"] = d.Moonraker.Status()
	}
	if d.Screen != nil {
		st["screen"] = map[string]any{"decoders": d.Screen.Decoders()}
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *apiServer) streamInfo(frames, bytes, gen uint64) map[string]any {
	m := map[string]any{"frames": frames, "bytes": bytes, "camera_generation": gen}
	if k := a.d.Hub.LastKey(); k != nil {
		m["last_keyframe_age_ms"] = time.Since(k.Time).Milliseconds()
	}
	if f := a.d.Hub.Last(); f != nil {
		m["last_frame_age_ms"] = time.Since(f.Time).Milliseconds()
	}
	if sps, _ := a.d.Hub.ParamSets(); sps != nil {
		m["profile_level_id"] = h264x.ProfileLevelID(sps)
	}
	return m
}

func rtspReaders(s *rtspsrv.Server) int {
	if s == nil {
		return 0
	}
	return s.Readers()
}

func procInfo() map[string]any {
	m := map[string]any{"goroutines": runtime.NumGoroutine()}
	for _, d := range []string{"/proc/self/fd", "/dev/fd"} {
		f, err := os.Open(d)
		if err != nil {
			continue
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err == nil {
			m["open_fds"] = len(names) - 1
			break
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m["heap_bytes"] = ms.HeapAlloc
	m["sys_bytes"] = ms.Sys
	return m
}

func (a *apiServer) snapH264(w http.ResponseWriter, r *http.Request) {
	if a.d.Snap == nil {
		http.NotFound(w, r)
		return
	}
	f, err := a.d.Snap.Keyframe(r.Context())
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error(), nil)
		return
	}
	w.Header().Set("Content-Type", "video/h264")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Time", f.Time.UTC().Format(time.RFC3339Nano))
	_, _ = w.Write(f.AnnexB())
}

func (a *apiServer) snapJPEG(w http.ResponseWriter, r *http.Request) {
	if a.d.Snap == nil {
		http.NotFound(w, r)
		return
	}
	jpg, f, err := a.d.Snap.JPEG(r.Context())
	if errors.Is(err, snapshot.ErrNoJPEG) {
		_, why := a.d.Snap.JPEGAvailable()
		jsonErr(w, http.StatusNotImplemented, err.Error(), map[string]any{"h264_snapshot": "/snapshot.h264", "reason": why})
		return
	}
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error(), nil)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Time", f.Time.UTC().Format(time.RFC3339Nano))
	_, _ = w.Write(jpg)
}

// stream sends live Annex-B H.264 until the client goes away (ffmpeg -i http://...:8000/stream.h264).
func (a *apiServer) stream(w http.ResponseWriter, r *http.Request) {
	if n := a.streams.Add(1); int(n) > a.o.MaxStreams {
		a.streams.Add(-1)
		http.Error(w, "too many stream clients", http.StatusServiceUnavailable)
		return
	}
	defer a.streams.Add(-1)
	sub := a.d.Hub.Subscribe(60)
	defer a.d.Hub.Unsubscribe(sub)
	w.Header().Set("Content-Type", "video/h264")
	w.Header().Set("Cache-Control", "no-store")
	fl, _ := w.(http.Flusher)
	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case f := <-sub.C:
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := w.Write(f.AnnexB()); err != nil {
				return
			}
			// Access Unit Delimiter (ITU-T H.264 7.3.2.4) lets streaming decoders flush
			// the slice immediately instead of waiting for the next frame's start code.
			if _, err := w.Write([]byte{0, 0, 0, 1, 0x09, 0xf0}); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
	}
}

func (a *apiServer) tlStatus(w http.ResponseWriter, r *http.Request) {
	if a.d.Timelapse == nil {
		jsonErr(w, http.StatusNotFound, "timelapse disabled", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": a.d.Timelapse.Status(), "dir": a.d.Timelapse.Dir(), "files": a.d.Timelapse.Files()})
}

func (a *apiServer) tlAction(w http.ResponseWriter, r *http.Request) {
	tl := a.d.Timelapse
	if tl == nil {
		jsonErr(w, http.StatusNotFound, "timelapse disabled", nil)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/timelapse/")
	if strings.HasPrefix(rest, "files/") {
		a.tlFile(w, r, strings.TrimPrefix(rest, "files/"))
		return
	}
	if rest == "frames" {
		a.tlFrames(w, r)
		return
	}
	if strings.HasPrefix(rest, "frame/") {
		a.tlFrame(w, r, strings.TrimPrefix(rest, "frame/"))
		return
	}
	if r.Method != http.MethodPost {
		jsonErr(w, http.StatusMethodNotAllowed, "POST only", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	var err error
	var res any
	switch rest {
	case "start":
		err = tl.Start(ctx, r.URL.Query().Get("name"))
	case "frame":
		err = tl.Frame(ctx, "http")
	case "finish":
		res, err = tl.Finish(ctx)
	case "cancel":
		err = tl.Cancel()
	default:
		jsonErr(w, http.StatusNotFound, "unknown action", nil)
		return
	}
	if a.d.Event != nil {
		a.d.Event("timelapse", tl.Status())
	}
	if err != nil {
		jsonErr(w, http.StatusConflict, err.Error(), map[string]any{"result": res, "status": tl.Status()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res, "status": tl.Status()})
}

func (a *apiServer) tlFile(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		jsonErr(w, http.StatusMethodNotAllowed, "GET only", nil)
		return
	}
	clean := filepath.Base(name)
	if clean != name || !strings.HasSuffix(clean, ".mp4") || strings.HasPrefix(clean, ".") {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(a.d.Timelapse.Dir(), clean)
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, clean, fi.ModTime(), f)
}

// --- local screen feed (k2screen) ---

// ScreenMagic starts every frame on /screen/stream.
const ScreenMagic = "K2SF"

// ScreenHeaderSize is the size of the per-frame header on /screen/stream:
// "K2SF", width uint16, height uint16, payload length uint32, sequence uint32 (little-endian).
const ScreenHeaderSize = 16

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *apiServer) screenParams(w http.ResponseWriter, r *http.Request) (*screen.Decoder, bool) {
	if a.d.Screen == nil {
		jsonErr(w, http.StatusNotFound, "screen feed disabled", nil)
		return nil, false
	}
	if !isLoopback(r) {
		jsonErr(w, http.StatusForbidden, "screen feed is local only (127.0.0.1)", nil)
		return nil, false
	}
	q := r.URL.Query()
	wd, _ := strconv.Atoi(q.Get("w"))
	ht, _ := strconv.Atoi(q.Get("h"))
	wd, ht, mode, err := a.d.Screen.Validate(wd, ht, q.Get("mode"))
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error(), nil)
		return nil, false
	}
	dec, err := a.d.Screen.Acquire(wd, ht, mode)
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error(), nil)
		return nil, false
	}
	return dec, true
}

// screenFrame returns one decoded frame as raw BGRA (w*h*4 bytes, top-down rows, the
// camera picture scaled to fit and centred on black).
func (a *apiServer) screenFrame(w http.ResponseWriter, r *http.Request) {
	dec, ok := a.screenParams(w, r)
	if !ok {
		return
	}
	defer a.d.Screen.Release(dec)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	fr := dec.Latest()
	if fr == nil || time.Since(fr.Time) > 250*time.Millisecond {
		var seq uint64
		if fr != nil {
			seq = fr.Seq
		}
		var err error
		if fr, err = dec.Next(ctx, seq); err != nil {
			jsonErr(w, http.StatusServiceUnavailable, "no picture: "+err.Error(), nil)
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Width", strconv.Itoa(fr.W))
	h.Set("X-Height", strconv.Itoa(fr.H))
	h.Set("X-Pixel-Format", "BGRA")
	h.Set("X-Frame-Seq", strconv.FormatUint(fr.Seq, 10))
	h.Set("X-Frame-Time", fr.Time.UTC().Format(time.RFC3339Nano))
	h.Set("Content-Length", strconv.Itoa(len(fr.Pix)))
	_, _ = w.Write(fr.Pix)
}

// screenStream sends frames as they are decoded, at most fps per second, each behind a
// 16-byte header (see ScreenHeaderSize). Ends when the client goes away.
func (a *apiServer) screenStream(w http.ResponseWriter, r *http.Request) {
	dec, ok := a.screenParams(w, r)
	if !ok {
		return
	}
	defer a.d.Screen.Release(dec)
	fps, _ := strconv.Atoi(r.URL.Query().Get("fps"))
	if fps <= 0 {
		fps = 30
	}
	if fps > 30 {
		fps = 30
	}
	gap := time.Second / time.Duration(fps)
	w.Header().Set("Content-Type", "application/x-k2cam-bgra-stream")
	w.Header().Set("Cache-Control", "no-store")
	fl, _ := w.(http.Flusher)
	rc := http.NewResponseController(w)
	var seq uint64
	var last time.Time
	hdr := make([]byte, ScreenHeaderSize)
	for {
		if wait := gap - time.Since(last); wait > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(wait):
			}
		}
		fr, err := dec.Next(r.Context(), seq)
		if err != nil {
			return
		}
		seq, last = fr.Seq, time.Now()
		copy(hdr[0:4], ScreenMagic)
		binary.LittleEndian.PutUint16(hdr[4:6], uint16(fr.W))
		binary.LittleEndian.PutUint16(hdr[6:8], uint16(fr.H))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(fr.Pix)))
		binary.LittleEndian.PutUint32(hdr[12:16], uint32(fr.Seq))
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := w.Write(hdr); err != nil {
			return
		}
		if _, err := w.Write(fr.Pix); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
	}
}
