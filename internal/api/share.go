package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/internal/share/publish"
)

// ---- Share my print status (docs/share.md) ----

func (s *Server) shareGet(w http.ResponseWriter, r *http.Request) {
	if s.Share == nil {
		fail(w, 503, fmt.Errorf("sharing is not available in this build"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, s.Share.Public())
}

func (s *Server) shareSet(w http.ResponseWriter, r *http.Request) {
	if s.Share == nil || s.ShareStore == nil {
		fail(w, 503, fmt.Errorf("sharing is not available in this build"))
		return
	}
	var req struct {
		Enabled         *bool `json:"enabled"`
		IncludeCamera   *bool `json:"include_camera"`
		IncludeLapse    *bool `json:"include_lapse"`
		IncludeModel    *bool `json:"include_model"`
		StatusIntervalS *int  `json:"status_interval_s"`
		CameraIntervalS *int  `json:"camera_interval_s"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	cur := s.ShareStore.Get()
	if req.Enabled != nil && *req.Enabled && (cur.RelayHost == "" || cur.ChannelID == "" || cur.Key == "") {
		fail(w, 409, fmt.Errorf("pair with a relay first (POST /api/share/link)"))
		return
	}
	_, err := s.ShareStore.Update(func(c *publish.Config) {
		if req.Enabled != nil {
			c.Enabled = *req.Enabled
		}
		if req.IncludeCamera != nil {
			c.IncludeCamera = *req.IncludeCamera
		}
		if req.IncludeLapse != nil {
			c.IncludeLapse = *req.IncludeLapse
		}
		if req.IncludeModel != nil {
			c.IncludeModel = *req.IncludeModel
		}
		if req.StatusIntervalS != nil {
			c.StatusIntervalS = *req.StatusIntervalS
		}
		if req.CameraIntervalS != nil {
			c.CameraIntervalS = *req.CameraIntervalS
		}
	})
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, s.Share.Public())
}

func (s *Server) shareLink(w http.ResponseWriter, r *http.Request) {
	if s.ShareStore == nil {
		fail(w, 503, fmt.Errorf("sharing is not available in this build"))
		return
	}
	var req struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	if _, err := s.ShareStore.Pair(req.Link); err != nil {
		fail(w, 400, err)
		return
	}
	s.Log.Printf("share: paired with a relay")
	writeJSON(w, 200, s.Share.Public())
}

func (s *Server) shareUnlink(w http.ResponseWriter, r *http.Request) {
	if s.ShareStore == nil {
		fail(w, 503, fmt.Errorf("sharing is not available in this build"))
		return
	}
	if _, err := s.ShareStore.Unpair(); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, s.Share.Public())
}

func (s *Server) shareTest(w http.ResponseWriter, r *http.Request) {
	if s.Share == nil {
		fail(w, 503, fmt.Errorf("sharing is not available in this build"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.Share.Publish(ctx); err != nil {
		writeJSON(w, 502, map[string]any{"ok": false, "error": err.Error(), "share": s.Share.Public()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "share": s.Share.Public()})
}

// ---- k2cam, for the desktop app and the dashboard ----

// camHost is k2cam's host:port, next to Moonraker.
func (s *Server) camHost() string {
	host := "127.0.0.1"
	if s.Moon != nil {
		if u, err := url.Parse(s.Moon.Base()); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
	}
	return net.JoinHostPort(host, "8000")
}

// camProxy passes one k2cam GET through, with its content type and the headers the
// frame endpoints set. Query parameters are allow-listed (w, h).
func (s *Server) camProxy(w http.ResponseWriter, r *http.Request, path string) {
	q := url.Values{}
	for _, k := range []string{"w", "h"} {
		if v := r.URL.Query().Get(k); v != "" {
			if _, err := strconv.Atoi(v); err == nil {
				q.Set(k, v)
			}
		}
	}
	u := url.URL{Scheme: "http", Host: s.camHost(), Path: path, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if v := r.Header.Get("If-None-Match"); v != "" {
		req.Header.Set("If-None-Match", v)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		fail(w, 502, fmt.Errorf("k2cam: %w", err))
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Cache-Control", "ETag", "X-Frame-Index", "X-Frame-Count", "X-Frame-Job", "Retry-After"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

func (s *Server) timelapseFrames(w http.ResponseWriter, r *http.Request) {
	s.camProxy(w, r, "/timelapse/frames")
}

func (s *Server) timelapseFrame(w http.ResponseWriter, r *http.Request) {
	n := strings.TrimSuffix(r.PathValue("n"), ".jpg")
	if n != "latest" {
		if _, err := strconv.Atoi(n); err != nil {
			fail(w, 400, fmt.Errorf("frame must be a number or latest"))
			return
		}
	}
	s.camProxy(w, r, "/timelapse/frame/"+n+".jpg")
}

func (s *Server) cameraSnapshot(w http.ResponseWriter, r *http.Request) {
	s.camProxy(w, r, "/snapshot.jpg")
}

// cameraStreamH264 proxies k2cam's live 15 fps H.264 Annex-B stream (/stream.h264) for the
// desktop app and other clients, flushing every chunk immediately.
func (s *Server) cameraStreamH264(w http.ResponseWriter, r *http.Request) {
	u := url.URL{Scheme: "http", Host: s.camHost(), Path: "/stream.h264"}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		fail(w, 500, err)
		return
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fail(w, 502, fmt.Errorf("k2cam: %w", err))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 64<<10))
		return
	}
	w.Header().Set("Content-Type", "video/h264")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
