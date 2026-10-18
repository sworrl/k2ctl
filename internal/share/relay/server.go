package relay

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/share/relay/widget"
	"github.com/sworrl/k2ctl/internal/share/wire"
)

// Server is the web side: read-only views of each channel, SSE, and the widget.
// It accepts nothing but GET (and OPTIONS for CORS); the feed writes.
type Server struct {
	Store     *Store
	Log       *log.Logger
	PublicURL string // for the /widget/{id} page; empty means same-origin
	// LogIPs turns client addresses on in the log lines that would otherwise omit
	// them (rate limit hits, view key failures).
	LogIPs bool
	// TrustProxy keys the rate limiter by the first X-Forwarded-For address, for a
	// relay behind Caddy or nginx on the same host; off by default so a client
	// cannot pick its own bucket.
	TrustProxy bool
	Limiter    *Limiter

	widgetOnce sync.Once
	widgetGz   []byte
	widgetTag  string
}

// iconPNG is the k2ctl app icon (assets/k2ctl-icon-128.png), served at /k2ctl-icon.png:
// the widget page's favicon and the small badge the widget shows next to "verified".
//
//go:embed k2ctl-icon.png
var iconPNG []byte

var iconTag = func() string {
	sum := sha256.Sum256(iconPNG)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}()

// Handler builds the routes. Every /c/* path goes through the rate limiter, the
// view key check and CORS; a POST anywhere gets the mux's 405.
func (s *Server) Handler() http.Handler {
	if s.Limiter == nil {
		s.Limiter = NewLimiter()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /widget.js", s.widgetJS)
	mux.HandleFunc("OPTIONS /widget.js", s.preflight)
	mux.HandleFunc("GET /widget/{id}", s.widgetPage)
	mux.HandleFunc("GET /k2ctl-icon.png", s.icon)
	mux.HandleFunc("OPTIONS /k2ctl-icon.png", s.preflight)
	view := func(pattern string, h func(http.ResponseWriter, *http.Request, *channel)) {
		mux.HandleFunc("GET "+pattern, s.guard(h))
	}
	view("/c/{id}/status.json", s.status)
	view("/c/{id}/key", s.key)
	view("/c/{id}/camera.jpg", func(w http.ResponseWriter, r *http.Request, c *channel) { s.blob(w, r, c, wire.KindCamera, 0) })
	view("/c/{id}/path.bin", func(w http.ResponseWriter, r *http.Request, c *channel) { s.blob(w, r, c, wire.KindPath, 0) })
	view("/c/{id}/lapse.json", s.lapse)
	view("/c/{id}/lapse/{file}", s.lapseFrame) // {n}.jpg; the mux cannot split a wildcard from a suffix
	view("/c/{id}/events", s.events)
	mux.HandleFunc("OPTIONS /c/", s.preflight)
	return mux
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Printf(format, args...)
	}
}

// clientKey is the rate limiter key: the peer address, or the first forwarded
// address when TrustProxy is on. It is never written to the log unless LogIPs.
func (s *Server) clientKey(r *http.Request) string {
	if s.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
		if rip := r.Header.Get("X-Real-IP"); rip != "" {
			return rip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) who(r *http.Request) string {
	if s.LogIPs {
		return s.clientKey(r)
	}
	return "client"
}

func cors(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "If-None-Match, X-View-Key")
	h.Set("Access-Control-Expose-Headers", "ETag, Last-Modified, X-K2S2-Sig, X-K2S2-Session, X-K2S2-Seq, X-K2S2-Kind, X-K2S2-Index, X-K2S2-Job, X-K2S2-Encoding")
	h.Set("Access-Control-Max-Age", "86400")
}

func (s *Server) preflight(w http.ResponseWriter, r *http.Request) {
	cors(w)
	w.WriteHeader(http.StatusNoContent)
}

// guard wraps a view handler with the limiter, the channel lookup and the view key.
func (s *Server) guard(h func(http.ResponseWriter, *http.Request, *channel)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		if !s.Limiter.Allow(s.clientKey(r)) {
			w.Header().Set("Retry-After", "1")
			fail(w, http.StatusTooManyRequests, "slow down")
			return
		}
		c := s.Store.get(r.PathValue("id"))
		if c == nil {
			fail(w, http.StatusNotFound, "no such channel")
			return
		}
		c.mu.Lock()
		ok := c.viewKeyOK(viewKey(r))
		c.mu.Unlock()
		if !ok {
			s.logf("channel %s: view key refused for %s", c.ID, s.who(r))
			fail(w, http.StatusForbidden, "view key required")
			return
		}
		h(w, r, c)
	}
}

func viewKey(r *http.Request) string {
	if k := r.Header.Get("X-View-Key"); k != "" {
		return k
	}
	return r.URL.Query().Get("k")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request, c *channel) {
	c.mu.Lock()
	body, etag := c.view(s.Store.Now())
	c.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (s *Server) key(w http.ResponseWriter, r *http.Request, c *channel) {
	c.mu.Lock()
	pk := c.PubKey
	c.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if pk == "" {
		fail(w, http.StatusNotFound, "no printer key pinned yet")
		return
	}
	writeJSON(w, 200, map[string]string{"pubkey": pk})
}

// blob serves a stored picture or the path with the signature headers a widget
// needs to verify it. path.bin is sent exactly as stored (the bytes the signature
// covers); X-K2S2-Encoding: gzip tells the widget to inflate after verifying.
// ?inflate=1 asks for the transparent Content-Encoding form instead, for a browser
// without DecompressionStream, which then cannot verify it.
func (s *Server) blob(w http.ResponseWriter, r *http.Request, c *channel, kind string, index uint32) {
	c.mu.Lock()
	m, ok := c.readMeta(kind, index)
	file := c.blobFile(kind, index)
	job := c.Job
	c.mu.Unlock()
	if !ok {
		fail(w, http.StatusNotFound, "none yet")
		return
	}
	f, err := os.Open(file)
	if err != nil {
		fail(w, http.StatusNotFound, "none yet")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		fail(w, http.StatusInternalServerError, "stat")
		return
	}
	h := w.Header()
	etag := `"` + m.ETag + `"`
	if kind == wire.KindLapse {
		h.Set("Cache-Control", "max-age=86400, immutable")
		etag = fmt.Sprintf(`"%d-%d-%s"`, job, index, m.ETag)
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	h.Set("ETag", etag)
	h.Set(wire.HeaderSig, m.Sig)
	h.Set(wire.HeaderSession, m.Session)
	h.Set(wire.HeaderSeq, strconv.FormatUint(m.Seq, 10))
	h.Set(wire.HeaderKind, m.Kind)
	h.Set(wire.HeaderIndex, strconv.FormatUint(uint64(m.Index), 10))
	h.Set(wire.HeaderJob, strconv.FormatUint(uint64(m.Job), 10))
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	switch kind {
	case wire.KindPath:
		h.Set("Content-Type", "application/octet-stream")
		if m.Gzip {
			if r.URL.Query().Get("inflate") == "1" {
				h.Set("Content-Encoding", "gzip")
			} else {
				h.Set("X-K2S2-Encoding", "gzip")
			}
		}
	default:
		h.Set("Content-Type", "image/jpeg")
	}
	// ServeContent would add Range support but also its own ETag rules; a plain
	// copy with our headers is what the widget expects.
	h.Set("Last-Modified", fi.ModTime().UTC().Format(http.TimeFormat))
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	w.WriteHeader(200)
	_, _ = copyFile(w, f)
}

func copyFile(w http.ResponseWriter, f *os.File) (int64, error) {
	buf := make([]byte, 64<<10)
	var n int64
	for {
		k, err := f.Read(buf)
		if k > 0 {
			if _, werr := w.Write(buf[:k]); werr != nil {
				return n, werr
			}
			n += int64(k)
		}
		if err != nil {
			return n, nil
		}
	}
}

func (s *Server) lapse(w http.ResponseWriter, r *http.Request, c *channel) {
	c.mu.Lock()
	inv := c.inventory()
	job := c.Job
	c.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"frames": inv.LapseFrames, "first": inv.LapseFirst, "job": job})
}

func (s *Server) lapseFrame(w http.ResponseWriter, r *http.Request, c *channel) {
	name, ok := strings.CutSuffix(r.PathValue("file"), ".jpg")
	n, err := strconv.ParseUint(name, 10, 32)
	if !ok || err != nil || n > MaxLapseIndex {
		fail(w, http.StatusNotFound, "no such frame")
		return
	}
	s.blob(w, r, c, wire.KindLapse, uint32(n))
}

// events is the SSE stream: the status view on connect, on every change the feed
// makes, and whenever the clock moves the link state; a comment every 25 s keeps
// proxies from closing an idle stream.
func (s *Server) events(w http.ResponseWriter, r *http.Request, c *channel) {
	fl, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusNotImplemented, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	sub := c.subscribe()
	defer c.unsubscribe(sub)
	var last string
	send := func(force bool) bool {
		c.mu.Lock()
		body, etag := c.view(s.Store.Now())
		c.mu.Unlock()
		if !force && etag == last {
			return true
		}
		last = etag
		_, err := fmt.Fprintf(w, "event: status\nid: %s\ndata: %s\n\n", strings.Trim(etag, `"`), body)
		fl.Flush()
		return err == nil
	}
	if !send(true) {
		return
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	keep := time.NewTicker(25 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case _, open := <-sub:
			if !open || !send(false) {
				return
			}
		case <-tick.C:
			if !send(false) {
				return
			}
		case <-keep.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// widgetJS serves the embedded bundle, gzipped when the client takes it (it is
// mostly three.js, which compresses four to one). Compressed once, on first use.
func (s *Server) widgetJS(w http.ResponseWriter, r *http.Request) {
	s.widgetOnce.Do(func() {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = zw.Write(widget.JS)
		_ = zw.Close()
		s.widgetGz = buf.Bytes()
		sum := sha256.Sum256(widget.JS)
		s.widgetTag = `"` + hex.EncodeToString(sum[:8]) + `"`
	})
	cors(w)
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "max-age=3600")
	h.Set("ETag", s.widgetTag)
	h.Set("Vary", "Accept-Encoding")
	if r.Header.Get("If-None-Match") == s.widgetTag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := widget.JS
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		body = s.widgetGz
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	_, _ = w.Write(body)
}

// icon serves the embedded app icon (public, cacheable for a day, CORS like widget.js so
// a site's own page can show it too).
func (s *Server) icon(w http.ResponseWriter, r *http.Request) {
	cors(w)
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "max-age=86400")
	h.Set("ETag", iconTag)
	if r.Header.Get("If-None-Match") == iconTag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(iconPNG)))
	w.WriteHeader(200)
	_, _ = w.Write(iconPNG)
}

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<link rel="icon" type="image/png" sizes="128x128" href="{{.Icon}}">
<title>{{.Title}}</title>
<style>html,body{margin:0;height:100%;background:#05070d}body{display:flex;align-items:center;justify-content:center}
#w{width:min(100vw,calc(100vh*16/9));height:min(100vh,calc(100vw*9/16))}</style>
</head><body>
<div id="w" data-k2share="{{.Base}}" data-view="auto" data-key-from-hash{{if .PubKey}} data-pubkey="{{.PubKey}}"{{end}}></div>
<script src="{{.Script}}" defer></script>
</body></html>
`))

// widgetPage is a page with nothing but the widget, for a link or an iframe. The
// private view key travels in the fragment (#k=v_...), which the page's widget
// reads because of data-key-from-hash; it never reaches this server.
func (s *Server) widgetPage(w http.ResponseWriter, r *http.Request) {
	c := s.Store.get(r.PathValue("id"))
	if c == nil {
		http.NotFound(w, r)
		return
	}
	c.mu.Lock()
	name, pk := c.Name, c.PubKey
	c.mu.Unlock()
	base := strings.TrimRight(s.PublicURL, "/")
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; img-src 'self' blob:; style-src 'unsafe-inline'; frame-ancestors *")
	_ = pageTmpl.Execute(w, map[string]string{
		"Title":  name,
		"Base":   base + "/c/" + c.ID,
		"Script": base + "/widget.js",
		"Icon":   base + "/k2ctl-icon.png",
		"PubKey": pk,
	})
}
