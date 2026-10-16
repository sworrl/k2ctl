package moonraker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
)

// fakeMoonraker answers the few calls the agent makes and lets the test push
// notifications, the way Moonraker relays print_stats and remote method calls.
type fakeMoonraker struct {
	mu      sync.Mutex
	conn    *websocket.Conn
	methods []string
	remote  []string
	events  []map[string]any
	ready   chan struct{}
	once    sync.Once
	// noRemote makes connection.register_remote_method fail like the K2's Moonraker
	noRemote bool
	replies  map[int]map[string]any
}

func (f *fakeMoonraker) handler(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conn = c
	f.mu.Unlock()
	for {
		var m struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result any             `json:"result"`
			Error  any             `json:"error"`
		}
		if err := c.ReadJSON(&m); err != nil {
			return
		}
		f.mu.Lock()
		if m.Method == "" && m.ID != nil { // the agent answering a forwarded request
			if f.replies == nil {
				f.replies = map[int]map[string]any{}
			}
			f.replies[*m.ID] = map[string]any{"result": m.Result, "error": m.Error}
			f.mu.Unlock()
			continue
		}
		f.methods = append(f.methods, m.Method)
		var result any = "ok"
		switch m.Method {
		case "server.connection.identify":
			result = map[string]any{"connection_id": 1}
		case "connection.register_remote_method":
			var p map[string]string
			_ = json.Unmarshal(m.Params, &p)
			f.remote = append(f.remote, p["method_name"])
		case "printer.objects.subscribe":
			result = map[string]any{"eventtime": 1.0, "status": map[string]any{
				"print_stats": map[string]any{"state": "standby", "filename": "", "info": map[string]any{"current_layer": nil}},
				"webhooks":    map[string]any{"state": "ready"},
			}}
		case "connection.send_event":
			var p map[string]any
			_ = json.Unmarshal(m.Params, &p)
			f.events = append(f.events, p)
		}
		noRemote := f.noRemote && m.Method == "connection.register_remote_method"
		f.mu.Unlock()
		if m.ID != nil && noRemote {
			f.send(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
		} else if m.ID != nil {
			f.send(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		}
		if m.Method == "printer.objects.subscribe" {
			f.once.Do(func() { close(f.ready) })
		}
	}
}

func (f *fakeMoonraker) send(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.conn.WriteJSON(v)
}

func (f *fakeMoonraker) status(ps map[string]any) {
	f.send(map[string]any{"jsonrpc": "2.0", "method": "notify_status_update", "params": []any{map[string]any{"print_stats": ps}, 2.0}})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAgentDrivesTimelapse(t *testing.T) {
	fm := &fakeMoonraker{ready: make(chan struct{})}
	ts := httptest.NewServer(http.HandlerFunc(fm.handler))
	defer ts.Close()

	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testutil.Feed(ctx, t, h, 60)
	tl, err := timelapse.New(timelapse.Config{Dir: t.TempDir(), MinFreeMB: 1}, h)
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{URL: "ws" + strings.TrimPrefix(ts.URL, "http"), AutoTimelapse: true, LayerFrames: true, RenderOnCancel: true, Version: "test"}, tl)
	go a.Run(ctx)
	select {
	case <-fm.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("agent never subscribed")
	}
	fm.mu.Lock()
	if len(fm.methods) < 6 || fm.methods[0] != "server.connection.identify" || len(fm.remote) != 4 {
		t.Fatalf("handshake: %v remote %v", fm.methods, fm.remote)
	}
	fm.mu.Unlock()
	waitFor(t, "initial status", func() bool {
		s := a.Status()
		return s.Connected && s.Klippy == "ready" && s.PrintState == "standby"
	})

	// print starts: job named after the file
	fm.status(map[string]any{"state": "printing", "filename": "cube.gcode"})
	waitFor(t, "job start", func() bool { st := tl.Status(); return st.Active && strings.HasPrefix(st.Name, "cube_") })

	// layer changes give frames while no macro has been seen
	for l := 1; l <= 3; l++ {
		fm.status(map[string]any{"info": map[string]any{"current_layer": l}})
		want := l
		waitFor(t, "layer frame", func() bool { return tl.Status().Frames == want })
	}
	// a macro call (M5001 -> action_call_remote_method) takes over
	fm.send(map[string]any{"jsonrpc": "2.0", "method": MethodFrame, "params": map[string]any{}})
	waitFor(t, "macro frame", func() bool { st := tl.Status(); return st.Frames == 4 && st.Trigger == "macro" })
	fm.status(map[string]any{"info": map[string]any{"current_layer": 4}})
	time.Sleep(600 * time.Millisecond)
	if n := tl.Status().Frames; n != 4 {
		t.Fatalf("layer frame taken although the gcode calls the macro: %d", n)
	}
	// pause/resume must not restart the job
	name := tl.Status().Name
	fm.status(map[string]any{"state": "paused"})
	fm.status(map[string]any{"state": "printing"})
	time.Sleep(200 * time.Millisecond)
	if tl.Status().Name != name {
		t.Fatal("resume restarted the job")
	}

	// print completes: rendered and announced
	fm.status(map[string]any{"state": "complete"})
	waitFor(t, "render", func() bool { st := tl.Status(); return !st.Active && st.Last != nil && st.Last.File != "" })
	waitFor(t, "event", func() bool {
		fm.mu.Lock()
		defer fm.mu.Unlock()
		for _, e := range fm.events {
			if d, ok := e["data"].(map[string]any); ok && e["event"] == "timelapse" && d["rendered"] != nil {
				return true
			}
		}
		return false
	})
	if tl.Status().Last.Frames != 4 {
		t.Fatalf("frames %d", tl.Status().Last.Frames)
	}
}

func TestAgentReconnects(t *testing.T) {
	var mu sync.Mutex
	conns := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		conns++
		n := conns
		mu.Unlock()
		if n == 1 {
			c.Close() // drop the first connection at once
			return
		}
		for {
			var m struct {
				ID *int `json:"id"`
			}
			if c.ReadJSON(&m) != nil {
				return
			}
			if m.ID != nil {
				_ = c.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": "ok"})
			}
		}
	}))
	defer ts.Close()
	tl, _ := timelapse.New(timelapse.Config{Dir: t.TempDir(), MinFreeMB: 1}, hub.New())
	a := New(Config{URL: "ws" + strings.TrimPrefix(ts.URL, "http")}, tl)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	waitFor(t, "reconnect", func() bool { return a.Status().Connected })
}

// The K2's Moonraker has no register_remote_method: the agent must stay connected and
// answer calls forwarded by server.extensions.request.
func TestAgentWithoutRemoteMethods(t *testing.T) {
	fm := &fakeMoonraker{ready: make(chan struct{}), noRemote: true}
	ts := httptest.NewServer(http.HandlerFunc(fm.handler))
	defer ts.Close()
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testutil.Feed(ctx, t, h, 60)
	tl, err := timelapse.New(timelapse.Config{Dir: t.TempDir(), MinFreeMB: 1}, h)
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{URL: "ws" + strings.TrimPrefix(ts.URL, "http"), AutoTimelapse: true, LayerFrames: true, RenderOnCancel: true}, tl)
	go a.Run(ctx)
	select {
	case <-fm.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not carry on to subscribe after registration failed")
	}
	waitFor(t, "connected", func() bool { s := a.Status(); return s.Connected && !s.RemoteMethods })

	reply := func(id int) map[string]any {
		var r map[string]any
		waitFor(t, "reply", func() bool {
			fm.mu.Lock()
			defer fm.mu.Unlock()
			r = fm.replies[id]
			return r != nil
		})
		return r
	}
	// what Moonraker sends the agent for server.extensions.request
	fm.send(map[string]any{"jsonrpc": "2.0", "id": 9001, "method": MethodStart, "params": map[string]any{"name": "ext"}})
	if r := reply(9001); r["error"] != nil {
		t.Fatalf("start: %v", r)
	}
	fm.send(map[string]any{"jsonrpc": "2.0", "id": 9002, "method": MethodFrame, "params": map[string]any{}})
	if r := reply(9002); r["error"] != nil {
		t.Fatalf("frame: %v", r)
	}
	fm.send(map[string]any{"jsonrpc": "2.0", "id": 9003, "method": MethodFinish})
	r := reply(9003)
	res, _ := r["result"].(map[string]any)
	if r["error"] != nil || res["frames"] != float64(1) {
		t.Fatalf("finish: %v", r)
	}
	fm.send(map[string]any{"jsonrpc": "2.0", "id": 9004, "method": "no_such_method"})
	if e, _ := reply(9004)["error"].(map[string]any); e == nil || e["code"] != float64(-32601) {
		t.Fatal("unknown method must answer -32601")
	}
	fm.send(map[string]any{"jsonrpc": "2.0", "id": 9005, "method": MethodStatus})
	if r := reply(9005); r["result"] == nil {
		t.Fatal("status")
	}
}
