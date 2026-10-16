package eye

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sworrl/k2ctl/internal/vision/checks"
)

type ctxKey struct{}

func tokenFrom(r *http.Request) Token {
	t, _ := r.Context().Value(ctxKey{}).(Token)
	return t
}

// Handler is the HTTP API. Every route but /healthz needs a bearer token with the right
// scope. No CORS headers are sent, so a web page in a browser cannot read the replies.
func (e *Eye) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"ok": "k2eye"}) })
	mux.Handle("GET /v1/frame.jpg", e.need("view", http.HandlerFunc(e.hFrame)))
	mux.Handle("GET /v1/status", e.need("view", http.HandlerFunc(e.hStatus)))
	mux.Handle("GET /v1/checks", e.need("view", http.HandlerFunc(e.hChecks)))
	mux.Handle("GET /v1/events", e.need("view", http.HandlerFunc(e.hEvents)))
	mux.Handle("GET /v1/events/{id}/frame.jpg", e.need("view", http.HandlerFunc(e.hEventFrame)))
	mux.Handle("POST /v1/analyze", e.need("analyze", http.HandlerFunc(e.hAnalyze)))
	mux.Handle("GET /v1/watch", e.need("view", http.HandlerFunc(e.hWatchGet)))
	mux.Handle("POST /v1/watch", e.need("control", http.HandlerFunc(e.hWatchSet)))
	mux.Handle("POST /v1/pause", e.need("control", http.HandlerFunc(e.hPause)))
	mux.Handle("POST /mcp", e.need("", http.HandlerFunc(e.hMCP)))
	return e.audit(mux)
}

// need checks the bearer token and, when scope is set, that the token carries it.
func (e *Eye) need(scope string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := e.Tokens.Check(bearer(r))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="k2eye"`)
			writeJSON(w, 401, map[string]string{"error": "missing or unknown token"})
			return
		}
		if scope != "" && !tok.has(scope) {
			writeJSON(w, 403, map[string]string{"error": "token lacks scope " + scope})
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, tok)))
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

// audit appends one line per request to audit.jsonl: who, what, result. No bodies, no tokens.
func (e *Eye) audit(h http.Handler) http.Handler {
	path := filepath.Join(e.Cfg.dir, "audit.jsonl")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		h.ServeHTTP(sw, r)
		if r.URL.Path == "/healthz" {
			return
		}
		name := "-"
		if t, ok := e.Tokens.Check(bearer(r)); ok {
			name = t.Name
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		line, _ := json.Marshal(map[string]any{"at": t0.UTC().Format(time.RFC3339), "token": name, "from": host,
			"method": r.Method, "path": r.URL.Path, "status": sw.code, "ms": time.Since(t0).Milliseconds()})
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(line, '\n'))
			f.Close()
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (e *Eye) hFrame(w http.ResponseWriter, r *http.Request) {
	wd, _ := strconv.Atoi(r.URL.Query().Get("w"))
	f, err := e.Frame(r.Context(), r.URL.Query().Get("source"), wd)
	if err != nil {
		fail(w, 502, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Source", f.Source)
	w.Header().Set("X-Frame-Age", strconv.Itoa(int(time.Since(f.At).Seconds())))
	w.Header().Set("X-Frame-Stale", strconv.FormatBool(f.Stale))
	_, _ = w.Write(f.JPEG)
}

func (e *Eye) hStatus(w http.ResponseWriter, r *http.Request) {
	st, err := e.Status(r.Context())
	if err != nil {
		st.Online = false
	}
	writeJSON(w, 200, st)
}

func (e *Eye) hChecks(w http.ResponseWriter, r *http.Request) {
	type pv struct {
		Name  string `json:"name"`
		Kind  string `json:"kind"`
		Model string `json:"model"`
	}
	var ps []pv
	for name, c := range e.Cfg.Provider {
		ps = append(ps, pv{name, c.Kind, c.Model})
	}
	writeJSON(w, 200, map[string]any{"checks": checks.All(), "providers": ps, "default_providers": e.Cfg.Default, "policy": e.Cfg.Policy})
}

func (e *Eye) hEvents(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	if n <= 0 {
		n = 20
	}
	writeJSON(w, 200, e.Events(n)) // Frame.JPEG is never serialized; kept frames have frame_url
}

func (e *Eye) hEventFrame(w http.ResponseWriter, r *http.Request) {
	b, err := e.EventFrame(r.PathValue("id"))
	if err != nil {
		fail(w, 404, fmt.Errorf("no frame kept for that event"))
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(b)
}

type analyzeReq struct {
	Check     string   `json:"check"`
	Providers []string `json:"providers"`
	Policy    string   `json:"policy"`
	Source    string   `json:"source"`
}

func (e *Eye) hAnalyze(w http.ResponseWriter, r *http.Request) {
	var q analyzeReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q); err != nil && err != io.EOF {
		fail(w, 400, err)
		return
	}
	tok := tokenFrom(r)
	if !e.Tokens.Allow(tok.Name, e.Cfg.Limits.AnalyzePerHour) {
		fail(w, 429, fmt.Errorf("analyze limit reached (%d per hour for this token)", e.Cfg.Limits.AnalyzePerHour))
		return
	}
	ev, err := e.Analyze(r.Context(), tok.Name, q.Check, q.Providers, q.Policy, q.Source)
	if err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, ev)
}

func (e *Eye) hWatchGet(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, e.watchView()) }

func (e *Eye) hWatchSet(w http.ResponseWriter, r *http.Request) {
	var p WatchPatch
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&p); err != nil {
		fail(w, 400, err)
		return
	}
	if err := e.PatchWatch(p); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, e.watchView())
}

func (e *Eye) hPause(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Confirm bool `json:"confirm"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b)
	if !b.Confirm {
		fail(w, 400, fmt.Errorf(`pause needs {"confirm":true}`))
		return
	}
	if err := e.Pause(r.Context()); err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, map[string]string{"paused": "requested"})
}
