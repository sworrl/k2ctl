package eye

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// MCP (Model Context Protocol) over HTTP at POST /mcp: JSON-RPC 2.0, one request per POST,
// plain JSON replies (the streamable-HTTP transport without server-sent events). Claude Code,
// Antigravity and other agents reach it through `k2eye mcp`, a stdio bridge that adds the
// token, or directly over HTTP with an Authorization header.
//
// Tools are filtered by the token's scopes: a view-only token does not even see
// analyze_print or pause_print.

const mcpVersion = "2025-06-18"

var mcpVersions = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	scope       string
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (e *Eye) tools() []tool {
	provs := make([]string, 0, len(e.Cfg.Provider))
	for n := range e.Cfg.Provider {
		provs = append(provs, n)
	}
	return []tool{
		{Name: "camera_snapshot", Title: "Camera snapshot", scope: "view",
			Description: "Current frame from the Creality K2 chamber camera, as an image. The camera sits low at the front of the chamber looking across the bed. source: auto (live WebRTC when possible, else the printer AI's last capture), live, or printer.",
			InputSchema: obj(map[string]any{
				"width":  map[string]any{"type": "integer", "minimum": 160, "maximum": 1280, "description": "scale to this width (default 1280)"},
				"source": map[string]any{"type": "string", "enum": []string{"auto", "http", "live", "printer"}},
			})},
		{Name: "printer_status", Title: "Printer status", scope: "view",
			Description: "Job state, file, progress, layer, temperatures, device errors, and the printer's own AI switches (aiSw, aiDetection, aiPausePrint, aiFirstFloor).",
			InputSchema: obj(map[string]any{})},
		{Name: "analyze_print", Title: "Analyze print", scope: "analyze",
			Description: "Take a frame and have vision models judge it. Returns a verdict (ok, warn, fail, unknown), issues and each model's answer. Checks: print (in-progress health), first_layer, bed_clear (before a print), nozzle. Costs model time; rate limited.",
			InputSchema: obj(map[string]any{
				"check":     map[string]any{"type": "string", "enum": []string{"print", "first_layer", "bed_clear", "nozzle"}},
				"providers": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": provs}, "description": "default: the configured default providers"},
				"policy":    map[string]any{"type": "string", "enum": []string{"any", "all"}, "description": "with several providers: any = worst verdict wins, all = fail only if every provider says fail"},
			})},
		{Name: "watch_events", Title: "Recent verdicts", scope: "view",
			Description: "The latest analyses (from the background watcher and from agents), newest first.",
			InputSchema: obj(map[string]any{"n": map[string]any{"type": "integer", "minimum": 1, "maximum": 100}})},
		{Name: "watch_configure", Title: "Configure watcher", scope: "control",
			Description: "Turn the background print watcher on or off and set how often it checks, which providers it uses, and whether a confirmed failure pauses the print.",
			InputSchema: obj(map[string]any{
				"enabled":         map[string]any{"type": "boolean"},
				"interval_s":      map[string]any{"type": "integer", "minimum": 30},
				"providers":       map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": provs}},
				"policy":          map[string]any{"type": "string", "enum": []string{"any", "all"}},
				"pause_on_fail":   map[string]any{"type": "boolean"},
				"fail_streak":     map[string]any{"type": "integer", "minimum": 1},
				"min_confidence":  map[string]any{"type": "number", "minimum": 0, "maximum": 1},
				"feed_enabled":    map[string]any{"type": "boolean", "description": "the extrusion check that posts feeding/not_feeding to k2core's feed watchdog (never pauses)"},
				"feed_interval_s": map[string]any{"type": "integer", "minimum": 30},
			})},
		{Name: "pause_print", Title: "Pause print", scope: "control",
			Description: "Pause the running print. Only when the camera clearly shows a failure and the user has agreed, or the user asked for it. confirm must be true.",
			InputSchema: obj(map[string]any{"confirm": map[string]any{"type": "boolean"}}, "confirm")},
	}
}

func (e *Eye) hMCP(w http.ResponseWriter, r *http.Request) {
	var q rpcReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
		writeJSON(w, 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcErr{-32700, "parse error"}})
		return
	}
	if len(q.ID) == 0 { // notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, rerr := e.rpc(r.Context(), tokenFrom(r), q)
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	if rerr != nil {
		out["error"] = rerr
	} else {
		out["result"] = res
	}
	writeJSON(w, 200, out)
}

func (e *Eye) rpc(ctx context.Context, tok Token, q rpcReq) (any, *rpcErr) {
	switch q.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(q.Params, &p)
		v := mcpVersion
		if mcpVersions[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "k2eye", "title": "K2 camera and print check", "version": "1"},
			"instructions": "k2eye shows the Creality K2's chamber camera and judges print quality. " +
				"Use camera_snapshot to look, printer_status for context, analyze_print for a structured verdict from the configured vision models. " +
				"Never pause a print unless the user asked or agreed.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		var list []tool
		for _, t := range e.tools() {
			if tok.has(t.scope) {
				list = append(list, t)
			}
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(q.Params, &p); err != nil {
			return nil, &rpcErr{-32602, "bad params"}
		}
		for _, t := range e.tools() {
			if t.Name == p.Name {
				if !tok.has(t.scope) {
					return toolErr("this token lacks the " + t.scope + " scope"), nil
				}
				return e.callTool(ctx, tok, p.Name, p.Arguments), nil
			}
		}
		return nil, &rpcErr{-32602, "unknown tool " + p.Name}
	}
	return nil, &rpcErr{-32601, "method not found: " + q.Method}
}

func toolErr(msg string) map[string]any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": msg}}}
}

func toolJSON(v any) map[string]any {
	b, _ := json.MarshalIndent(v, "", "  ")
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}
}

func (e *Eye) callTool(ctx context.Context, tok Token, name string, raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	switch name {
	case "camera_snapshot":
		var a struct {
			Width  int    `json:"width"`
			Source string `json:"source"`
		}
		_ = json.Unmarshal(raw, &a)
		f, err := e.Frame(ctx, a.Source, a.Width)
		if err != nil {
			return toolErr(err.Error())
		}
		age := int(time.Since(f.At).Seconds())
		meta := fmt.Sprintf("%dx%d from %s, %d s old", f.Width, f.Height, f.Source, age)
		if f.Stale {
			meta += " (STALE: the camera is not streaming right now)"
		}
		return map[string]any{"content": []any{
			map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(f.JPEG), "mimeType": "image/jpeg"},
			map[string]any{"type": "text", "text": meta},
		}}
	case "printer_status":
		st, err := e.Status(ctx)
		if err != nil {
			return toolErr(err.Error())
		}
		return toolJSON(st)
	case "analyze_print":
		var a analyzeReq
		if err := json.Unmarshal(raw, &a); err != nil {
			return toolErr(err.Error())
		}
		if !e.Tokens.Allow(tok.Name, e.Cfg.Limits.AnalyzePerHour) {
			return toolErr(fmt.Sprintf("analyze limit reached (%d per hour)", e.Cfg.Limits.AnalyzePerHour))
		}
		ev, err := e.Analyze(ctx, tok.Name, a.Check, a.Providers, a.Policy, "")
		if err != nil {
			return toolErr(err.Error())
		}
		return toolJSON(ev)
	case "watch_events":
		var a struct {
			N int `json:"n"`
		}
		_ = json.Unmarshal(raw, &a)
		if a.N <= 0 {
			a.N = 10
		}
		return toolJSON(e.Events(a.N))
	case "watch_configure":
		var p WatchPatch
		if err := json.Unmarshal(raw, &p); err != nil {
			return toolErr(err.Error())
		}
		if err := e.PatchWatch(p); err != nil {
			return toolErr(err.Error())
		}
		return toolJSON(e.watchView())
	case "pause_print":
		var a struct {
			Confirm bool `json:"confirm"`
		}
		_ = json.Unmarshal(raw, &a)
		if !a.Confirm {
			return toolErr("confirm must be true")
		}
		if err := e.Pause(ctx); err != nil {
			return toolErr(err.Error())
		}
		return toolJSON(map[string]string{"paused": "requested"})
	}
	return toolErr("unknown tool")
}

// Bridge is `k2eye mcp`: MCP over stdio for clients that launch a command (Claude Code,
// Antigravity, Claude Desktop). Each line from stdin is POSTed to the daemon's /mcp with
// the token; each reply is written back as one line.
func Bridge(url, token string, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	hc := &http.Client{Timeout: 10 * time.Minute} // analyze_print can take minutes with the CLIs
	enc := bufio.NewWriter(out)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		req, _ := http.NewRequest("POST", strings.TrimRight(url, "/")+"/mcp", bytes.NewReader(line))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := hc.Do(req)
		var id json.RawMessage
		var probe struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(line, &probe)
		id = probe.ID
		if err != nil {
			if len(id) > 0 {
				writeLine(enc, map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcErr{-32000, "k2eye daemon unreachable: " + err.Error()}})
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusAccepted || len(id) == 0 {
			continue
		}
		if resp.StatusCode != 200 {
			writeLine(enc, map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcErr{-32000, fmt.Sprintf("k2eye: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))}})
			continue
		}
		var compact bytes.Buffer
		if json.Compact(&compact, body) == nil {
			compact.WriteByte('\n')
			_, _ = enc.Write(compact.Bytes())
			_ = enc.Flush()
		}
	}
	return sc.Err()
}

func writeLine(w *bufio.Writer, v any) {
	b, _ := json.Marshal(v)
	_, _ = w.Write(append(b, '\n'))
	_ = w.Flush()
}

// ReadToken loads a token for the bridge: K2EYE_TOKEN, else the file named by path.
func ReadToken(path string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("K2EYE_TOKEN")); t != "" {
		return t, nil
	}
	if path == "" {
		return "", fmt.Errorf("set K2EYE_TOKEN or pass -token-file")
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be chmod 600", path)
	}
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}
