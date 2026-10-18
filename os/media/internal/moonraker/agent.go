// Package moonraker connects k2cam to Moonraker as an agent (Moonraker docs, "Agent API"),
// so timelapse runs from the print itself with no Creality daemon:
//
//   - Remote methods for Klipper macros ({action_call_remote_method("k2cam_timelapse_frame")}):
//     k2cam_timelapse_frame, k2cam_timelapse_start, k2cam_timelapse_finish,
//     k2cam_timelapse_cancel (klipper/k2cam.cfg). M5001 is not used: the stock Creality
//     module already defines it.
//     The K2's Moonraker lacks connection.register_remote_method; k2cam then skips this
//     and stays connected.
//   - The same methods plus k2cam_status as agent requests, through Moonraker's extensions
//     component: server.extensions.request {"agent":"k2cam","method":...,"arguments":{...}}.
//   - It subscribes to print_stats: a print starting opens a job named after the file, the
//     print ending renders the MP4, and (the default trigger) a frame is taken on every
//     layer change reported in print_stats.info.current_layer, unless the gcode calls the
//     frame macro.
//   - Results go out as agent events (notify_agent_event, event "timelapse").
//
// It never sends gcode and never moves anything.
package moonraker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
)

// Config for the agent.
type Config struct {
	URL            string // ws://127.0.0.1:7125/websocket
	APIKey         string
	AutoTimelapse  bool // start/finish jobs from print_stats
	LayerFrames    bool // frame per layer from print_stats.info.current_layer (when no macro calls)
	RenderOnCancel bool // cancelled/error prints still get their MP4
	Version        string
}

// Status for /status.
type Status struct {
	Connected  bool   `json:"connected"`
	Klippy     string `json:"klippy,omitempty"`
	PrintState string `json:"print_state,omitempty"`
	Filename   string `json:"filename,omitempty"`
	Layer      int    `json:"layer,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	// RemoteMethods is false when this Moonraker lacks connection.register_remote_method
	// (the K2's does): Klipper macros can't reach k2cam then, server.extensions.request can.
	RemoteMethods bool `json:"remote_methods"`
}

// Agent is the Moonraker client.
type Agent struct {
	cfg Config
	tl  *timelapse.Manager

	mu      sync.Mutex
	st      Status
	conn    *websocket.Conn
	wmu     sync.Mutex
	nextID  int
	pending map[int]chan rpcResp
	ctx     context.Context
}

type rpcResp struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	rpcResp
}

// Remote method names registered with Moonraker.
const (
	MethodFrame  = "k2cam_timelapse_frame"
	MethodStart  = "k2cam_timelapse_start"
	MethodFinish = "k2cam_timelapse_finish"
	MethodCancel = "k2cam_timelapse_cancel"
)

// New creates the agent.
func New(cfg Config, tl *timelapse.Manager) *Agent {
	if cfg.URL == "" {
		cfg.URL = "ws://127.0.0.1:7125/websocket"
	}
	return &Agent{cfg: cfg, tl: tl, pending: map[int]chan rpcResp{}}
}

// Status returns the connection state.
func (a *Agent) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st
}

// Run connects and reconnects until ctx ends.
func (a *Agent) Run(ctx context.Context) {
	a.ctx = ctx
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		err := a.session(ctx)
		a.mu.Lock()
		a.st.Connected = false
		if err != nil && ctx.Err() == nil {
			a.st.LastError = err.Error()
		}
		a.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 10*time.Second {
			backoff += 2 * time.Second
		}
	}
}

func (a *Agent) session(ctx context.Context) error {
	h := http.Header{}
	if a.cfg.APIKey != "" {
		h.Set("X-Api-Key", a.cfg.APIKey)
	}
	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := d.DialContext(ctx, a.cfg.URL, h)
	if err != nil {
		return err
	}
	defer conn.Close()
	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-sctx.Done()
		_ = conn.Close() // unblocks ReadMessage
	}()
	readErr := make(chan error, 1)
	go func() { readErr <- a.readLoop(sctx, conn) }()

	setup := func() error {
		if _, err := a.call(sctx, "server.connection.identify", map[string]any{
			"client_name": "k2cam", "version": a.cfg.Version, "type": "agent",
			"url": "https://github.com/sworrl/k2ctl",
		}); err != nil {
			return fmt.Errorf("identify: %w", err)
		}
		// Remote methods let Klipper macros call us (action_call_remote_method). Not every
		// Moonraker has them (the K2's answers -32601); that is not fatal, because calls
		// through server.extensions.request reach us either way.
		remote := true
		for _, m := range []string{MethodFrame, MethodStart, MethodFinish, MethodCancel} {
			if _, err := a.call(sctx, "connection.register_remote_method", map[string]any{"method_name": m}); err != nil {
				log.Printf("moonraker: remote methods unavailable (%v); serving server.extensions.request only", err)
				remote = false
				break
			}
		}
		a.mu.Lock()
		a.st.RemoteMethods = remote
		a.mu.Unlock()
		return nil
	}
	if err := setup(); err != nil {
		return err
	}
	a.mu.Lock()
	a.st.Connected = true
	a.st.LastError = ""
	a.mu.Unlock()
	log.Printf("moonraker: connected as agent, methods registered")
	go a.subscribeLoop(sctx)

	select {
	case <-ctx.Done():
		return nil
	case err := <-readErr:
		return err
	}
}

// subscribeLoop subscribes to print_stats, retrying while Klippy is not ready.
func (a *Agent) subscribeLoop(ctx context.Context) {
	for ctx.Err() == nil {
		res, err := a.call(ctx, "printer.objects.subscribe", map[string]any{
			// virtual_sdcard.layer is Creality's own layer counter: Creality Print files never
			// set print_stats.info.current_layer (no SET_PRINT_STATS_INFO), so without it a
			// whole print went by with no frames (2026-10-17).
			"objects": map[string]any{"print_stats": []string{"state", "filename", "info"}, "webhooks": []string{"state"},
				"virtual_sdcard": []string{"layer"}},
		})
		if err == nil {
			var r struct {
				Status map[string]json.RawMessage `json:"status"`
			}
			if json.Unmarshal(res, &r) == nil {
				a.applyStatus(r.Status, true)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *Agent) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			a.failPending()
			return err
		}
		var m rpcMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		hasID := len(m.ID) > 0 && string(m.ID) != "null"
		switch {
		case hasID && m.Method == "":
			var id int
			if json.Unmarshal(m.ID, &id) != nil {
				continue
			}
			a.mu.Lock()
			ch := a.pending[id]
			delete(a.pending, id)
			a.mu.Unlock()
			if ch != nil {
				ch <- m.rpcResp
			}
		case hasID:
			// a request forwarded by server.extensions.request; answered asynchronously so
			// a slow frame grab doesn't hold up this loop
			go a.handleRequest(ctx, m.ID, m.Method, m.Params)
		default:
			a.handleNotify(ctx, m.Method, m.Params)
		}
	}
}

func (a *Agent) failPending() {
	a.mu.Lock()
	for id, ch := range a.pending {
		close(ch)
		delete(a.pending, id)
	}
	a.mu.Unlock()
}

func (a *Agent) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	a.mu.Lock()
	conn := a.conn
	a.nextID++
	id := a.nextID
	ch := make(chan rpcResp, 1)
	a.pending[id] = ch
	a.mu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "id": id}
	if params != nil {
		msg["params"] = params
	}
	a.wmu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := conn.WriteJSON(msg)
	a.wmu.Unlock()
	if err != nil {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return nil, err
	}
	t := time.NewTimer(10 * time.Second)
	defer t.Stop()
	select {
	case r, ok := <-ch:
		if !ok {
			return nil, errors.New("connection lost")
		}
		if r.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, r.Error.Message)
		}
		return r.Result, nil
	case <-t.C:
	case <-ctx.Done():
	}
	a.mu.Lock()
	delete(a.pending, id)
	a.mu.Unlock()
	return nil, fmt.Errorf("%s: no reply", method)
}

func (a *Agent) notify(method string, params any) {
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	if conn == nil {
		return
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	a.wmu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = conn.WriteJSON(msg)
	a.wmu.Unlock()
}

// Event sends an agent event to every Moonraker client (notify_agent_event).
func (a *Agent) Event(event string, data any) {
	a.mu.Lock()
	ok := a.st.Connected
	a.mu.Unlock()
	if ok {
		a.notify("connection.send_event", map[string]any{"event": event, "data": data})
	}
}

// MethodStatus returns k2cam's timelapse and agent state (extensions.request only).
const MethodStatus = "k2cam_status"

// handleRequest answers a JSON-RPC request that Moonraker forwarded from
// server.extensions.request {"agent":"k2cam","method":...,"arguments":{...}}.
func (a *Agent) handleRequest(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) {
	var result any
	var err error
	switch method {
	case MethodFrame:
		err = a.tl.Frame(ctx, "macro")
		result = a.tl.Status()
	case MethodStart:
		name := remoteName(params)
		if name == "" {
			name = timelapse.JobName(a.Status().Filename, time.Now())
		}
		err = a.tl.Start(ctx, name)
		result = a.tl.Status()
		a.Event("timelapse", result)
	case MethodFinish:
		var res *timelapse.Result
		res, err = a.tl.Finish(ctx)
		result = res
		if res != nil {
			a.Event("timelapse", map[string]any{"rendered": res})
		}
	case MethodCancel:
		err = a.tl.Cancel()
		result = a.tl.Status()
		a.Event("timelapse", result)
	case MethodStatus:
		result = map[string]any{"timelapse": a.tl.Status(), "moonraker": a.Status()}
	default:
		a.reply(id, nil, -32601, "Method not found: "+method)
		return
	}
	if err != nil {
		a.reply(id, nil, -32000, err.Error())
		return
	}
	a.reply(id, result, 0, "")
}

func (a *Agent) reply(id json.RawMessage, result any, code int, msg string) {
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if code != 0 {
		out["error"] = map[string]any{"code": code, "message": msg}
	} else {
		if result == nil {
			result = "ok"
		}
		out["result"] = result
	}
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	if conn == nil {
		return
	}
	a.wmu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = conn.WriteJSON(out)
	a.wmu.Unlock()
}

// remoteName pulls an optional "name" argument out of a remote method call.
func remoteName(params json.RawMessage) string {
	var kw map[string]any
	if json.Unmarshal(params, &kw) != nil {
		var arr []map[string]any
		if json.Unmarshal(params, &arr) == nil && len(arr) > 0 {
			kw = arr[0]
		}
	}
	if v, ok := kw["name"].(string); ok {
		return v
	}
	return ""
}

func (a *Agent) handleNotify(ctx context.Context, method string, params json.RawMessage) {
	switch method {
	case MethodFrame:
		go a.frame(ctx, "macro")
	case MethodStart:
		name := remoteName(params)
		go func() {
			if name == "" {
				name = timelapse.JobName(a.Status().Filename, time.Now())
			}
			if err := a.tl.Start(ctx, name); err != nil {
				log.Printf("moonraker: timelapse start: %v", err)
			}
			a.Event("timelapse", a.tl.Status())
		}()
	case MethodFinish:
		go a.finish(ctx)
	case MethodCancel:
		go func() {
			_ = a.tl.Cancel()
			a.Event("timelapse", a.tl.Status())
		}()
	case "notify_status_update":
		var p []json.RawMessage
		if json.Unmarshal(params, &p) == nil && len(p) > 0 {
			var st map[string]json.RawMessage
			if json.Unmarshal(p[0], &st) == nil {
				a.applyStatus(st, false)
			}
		}
	case "notify_klippy_ready":
		a.mu.Lock()
		a.st.Klippy = "ready"
		a.mu.Unlock()
		go a.subscribeLoop(ctx)
	case "notify_klippy_shutdown":
		a.setKlippy("shutdown")
	case "notify_klippy_disconnected":
		a.setKlippy("disconnected")
	}
}

func (a *Agent) setKlippy(s string) {
	a.mu.Lock()
	a.st.Klippy = s
	a.mu.Unlock()
}

func (a *Agent) frame(ctx context.Context, trigger string) {
	if err := a.tl.Frame(ctx, trigger); err != nil {
		log.Printf("timelapse: frame (%s): %v", trigger, err)
	}
}

func (a *Agent) finish(ctx context.Context) {
	res, err := a.tl.Finish(ctx)
	if res != nil {
		a.Event("timelapse", map[string]any{"rendered": res})
	} else if err != nil {
		log.Printf("timelapse: finish: %v", err)
	}
}

type printStats struct {
	State    *string `json:"state"`
	Filename *string `json:"filename"`
	Info     *struct {
		CurrentLayer *int `json:"current_layer"`
	} `json:"info"`
}

// applyStatus reacts to print_stats changes. initial is the subscribe reply.
func (a *Agent) applyStatus(st map[string]json.RawMessage, initial bool) {
	if wh, ok := st["webhooks"]; ok {
		var w struct {
			State string `json:"state"`
		}
		if json.Unmarshal(wh, &w) == nil && w.State != "" {
			a.setKlippy(w.State)
		}
	}
	// Creality's Klipper counts layers itself in virtual_sdcard.layer; it arrives in the
	// same notification or on its own.
	var sdLayer *int
	if vs, ok := st["virtual_sdcard"]; ok {
		var v struct {
			Layer *int `json:"layer"`
		}
		if json.Unmarshal(vs, &v) == nil && v.Layer != nil {
			sdLayer = v.Layer
		}
	}
	raw, ok := st["print_stats"]
	if !ok && sdLayer == nil {
		return
	}
	var ps printStats
	if ok && json.Unmarshal(raw, &ps) != nil {
		return
	}
	a.mu.Lock()
	prev := a.st.PrintState
	prevLayer := a.st.Layer
	if ps.State != nil {
		a.st.PrintState = *ps.State
	}
	if ps.Filename != nil {
		a.st.Filename = *ps.Filename
	}
	layerChanged := false
	if ps.Info != nil && ps.Info.CurrentLayer != nil && *ps.Info.CurrentLayer > 0 {
		layerChanged = *ps.Info.CurrentLayer != prevLayer
		a.st.Layer = *ps.Info.CurrentLayer
	} else if sdLayer != nil && *sdLayer > 0 {
		layerChanged = *sdLayer != prevLayer
		a.st.Layer = *sdLayer
	}
	cur := a.st.PrintState
	file := a.st.Filename
	layer := a.st.Layer
	a.mu.Unlock()
	changed := initial || cur != prev

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	active, macroSeen := a.tl.Active()

	if a.cfg.AutoTimelapse {
		switch {
		case cur == "printing" && !active && changed && prev != "paused":
			go func() {
				if err := a.tl.Start(ctx, timelapse.JobName(file, time.Now())); err != nil {
					log.Printf("timelapse: auto start: %v", err)
				}
				a.Event("timelapse", a.tl.Status())
			}()
		case active && cur == "complete" && changed:
			go a.finish(ctx)
		case active && (cur == "cancelled" || cur == "error" || cur == "standby") && changed:
			if a.cfg.RenderOnCancel {
				go a.finish(ctx)
			} else {
				go func() { _ = a.tl.Cancel() }()
			}
		}
	}
	if a.cfg.LayerFrames && !initial && layerChanged && cur == "printing" && !macroSeen && layer > 0 {
		go a.frame(ctx, "layer")
	}
}
