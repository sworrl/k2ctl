package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// moonrakerHTTP is Moonraker's HTTP base derived from the websocket URL
// (ws://127.0.0.1:7125/websocket -> http://127.0.0.1:7125).
func (s *Service) moonrakerHTTP() string {
	u, err := url.Parse(s.cfg.Moonraker.URL)
	if err != nil {
		return "http://127.0.0.1:7125"
	}
	scheme := "http"
	if u.Scheme == "wss" {
		scheme = "https"
	}
	return scheme + "://" + u.Host
}

func (s *Service) httpDo(ctx context.Context, method, path string, body any, out any) error {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.moonrakerHTTP()+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.Moonraker.APIKey != "" {
		req.Header.Set("X-Api-Key", s.cfg.Moonraker.APIKey)
	}
	resp, err := s.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// lightSend sends one fade step. With light.transport "http" it posts to Moonraker's
// /printer/gcode/script and waits for the reply, the path k2ctl's fade uses and that measured
// smooth on the printer; "ws" or an HTTP connection failure use the normal gcode path. With
// light.readback it reads output_pin LED back after the step and logs it.
func (s *Service) lightSend(ctx context.Context, g string) error {
	var err error
	if s.cfg.Light.Transport == "http" {
		start := time.Now()
		err = s.httpDo(ctx, http.MethodPost, "/printer/gcode/script", map[string]any{"script": g}, nil)
		if err != nil && ctx.Err() == nil && !strings.Contains(err.Error(), ": 4") && !strings.Contains(err.Error(), ": 5") {
			s.log.Printf("light: HTTP step failed (%v), using the gcode path", err)
			err = s.gcode(ctx, g)
		}
		if s.cfg.Light.Readback {
			s.lightReadback(ctx, g, time.Since(start))
		}
		return err
	}
	start := time.Now()
	err = s.gcode(ctx, g)
	if s.cfg.Light.Readback {
		s.lightReadback(ctx, g, time.Since(start))
	}
	return err
}

func (s *Service) lightReadback(ctx context.Context, g string, took time.Duration) {
	var res struct {
		Result struct {
			Status map[string]map[string]any `json:"status"`
		} `json:"result"`
	}
	v := "?"
	if err := s.httpDo(ctx, http.MethodGet, "/printer/objects/query?"+url.QueryEscape("output_pin LED")+"=value", nil, &res); err == nil {
		if f, ok := printer.AsFloat(res.Result.Status["output_pin LED"]["value"]); ok {
			v = fmt.Sprintf("%.3f", f)
		}
	} else {
		v = "error: " + err.Error()
	}
	s.log.Printf("light: readback %q took %d ms, pin now %s", g, took.Milliseconds(), v)
}
