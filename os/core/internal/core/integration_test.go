package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/klippy"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// fakeMoonraker speaks enough of Moonraker's websocket JSON-RPC to host one agent.
type fakeMoonraker struct {
	t  *testing.T
	ts *httptest.Server

	mu         sync.Mutex
	conn       *websocket.Conn
	identified map[string]any
	registered []string
	scripts    []string
	calls      []string
	events     []map[string]any
	status     map[string]any
	failScript string
	noRegister bool // answer register_remote_method with -32601, like the stock K2 Moonraker
	// gcodeDelay answers printer.gcode.script after this long, each request on its own
	// goroutine, so pipelined requests would show up as more than one in flight.
	gcodeDelay  time.Duration
	inflight    int
	maxInflight int
	scriptTimes []time.Time
	identifies  int
	// onScript sees every printer.gcode.script before it is answered (lock not held).
	onScript func(script string)
	replies  map[int64]chan map[string]any
	nextID   int64
	// gstore is what server.gcode_store answers (respond adds to it).
	gstore []map[string]any
}

// respond is a Klipper gcode response: kept for server.gcode_store and, with notify, sent as
// notify_gcode_response.
func (f *fakeMoonraker) respond(line string, notify bool) {
	f.mu.Lock()
	f.gstore = append(f.gstore, map[string]any{"message": line, "time": float64(time.Now().UnixNano()) / 1e9, "type": "response"})
	f.mu.Unlock()
	if notify {
		f.notify("notify_gcode_response", []any{line})
	}
}

// setOnScript swaps the script hook under the lock.
func (f *fakeMoonraker) setOnScript(fn func(string)) {
	f.mu.Lock()
	f.onScript = fn
	f.mu.Unlock()
}

func (f *fakeMoonraker) clearScripts() {
	f.mu.Lock()
	f.scripts = nil
	f.mu.Unlock()
}

func newFakeMoonraker(t *testing.T, status map[string]any) *fakeMoonraker {
	f := &fakeMoonraker{t: t, status: status, replies: map[int64]chan map[string]any{}, nextID: 1000}
	up := websocket.Upgrader{}
	f.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			f.serveHTTP(w, r)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = c
		f.mu.Unlock()
		f.serve(c)
	}))
	return f
}

// serveHTTP answers the two HTTP routes k2core's light uses.
func (f *fakeMoonraker) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/printer/gcode/script":
		var body struct {
			Script string `json:"script"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.scripts = append(f.scripts, body.Script)
		f.scriptTimes = append(f.scriptTimes, time.Now())
		f.calls = append(f.calls, "http:gcode")
		f.inflight++
		if f.inflight > f.maxInflight {
			f.maxInflight = f.inflight
		}
		delay := f.gcodeDelay
		f.mu.Unlock()
		time.Sleep(delay)
		f.mu.Lock()
		f.inflight--
		f.mu.Unlock()
		w.Write([]byte(`{"result":"ok"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/printer/objects/query":
		f.mu.Lock()
		led := f.status["output_pin LED"]
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"status": map[string]any{"output_pin LED": led}}})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeMoonraker) url() string {
	return "ws" + strings.TrimPrefix(f.ts.URL, "http") + "/websocket"
}

func (f *fakeMoonraker) write(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		f.conn.WriteJSON(v)
	}
}

func (f *fakeMoonraker) serve(c *websocket.Conn) {
	for {
		var m map[string]any
		if err := c.ReadJSON(&m); err != nil {
			return
		}
		method, _ := m["method"].(string)
		id, hasID := m["id"]
		if method == "" {
			// A reply from the agent to one of our requests.
			n, _ := id.(float64)
			f.mu.Lock()
			ch := f.replies[int64(n)]
			f.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		params, _ := m["params"].(map[string]any)
		var result any = "ok"
		var rpcErr map[string]any
		f.mu.Lock()
		f.calls = append(f.calls, method)
		switch method {
		case "server.connection.identify":
			f.identified = params
			f.identifies++
			result = map[string]any{"connection_id": 1}
		case "connection.register_remote_method":
			if f.noRegister {
				rpcErr = map[string]any{"code": -32601, "message": "Method not found"}
			} else {
				f.registered = append(f.registered, params["method_name"].(string))
			}
		case "connection.send_event":
			f.events = append(f.events, params)
		case "printer.objects.list":
			objs := []string{}
			for k := range f.status {
				objs = append(objs, k)
			}
			result = map[string]any{"objects": objs}
		case "printer.objects.subscribe", "printer.objects.query":
			result = map[string]any{"eventtime": 1.0, "status": f.status}
		case "printer.gcode.script":
			s := params["script"].(string)
			f.scripts = append(f.scripts, s)
			f.scriptTimes = append(f.scriptTimes, time.Now())
			if f.gcodeDelay > 0 && hasID {
				f.inflight++
				if f.inflight > f.maxInflight {
					f.maxInflight = f.inflight
				}
				delay := f.gcodeDelay
				go func() {
					time.Sleep(delay)
					f.mu.Lock()
					f.inflight--
					f.mu.Unlock()
					f.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": "ok"})
				}()
				f.mu.Unlock()
				continue
			}
			if s == f.failScript {
				rpcErr = map[string]any{"code": 400, "message": "!! fake failure"}
			}
		case "server.info":
			result = map[string]any{"klippy_state": "ready", "moonraker_version": "fake"}
		case "server.gcode_store":
			result = map[string]any{"gcode_store": append([]map[string]any{}, f.gstore...)}
		}
		hook := f.onScript
		f.mu.Unlock()
		if hook != nil && method == "printer.gcode.script" {
			hook(params["script"].(string))
		}
		if !hasID {
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcErr != nil {
			reply["error"] = rpcErr
		} else {
			reply["result"] = result
		}
		f.write(reply)
	}
}

// callAgent relays a request to the agent the way server.extensions.request does.
func (f *fakeMoonraker) callAgent(method string, args any) map[string]any {
	f.mu.Lock()
	f.nextID++
	id := f.nextID
	ch := make(chan map[string]any, 1)
	f.replies[id] = ch
	f.mu.Unlock()
	f.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": args, "id": id})
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		f.t.Fatalf("no reply to %s", method)
		return nil
	}
}

func (f *fakeMoonraker) notify(method string, params any) {
	f.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (f *fakeMoonraker) setStatus(obj string, fields map[string]any) {
	f.mu.Lock()
	cur, _ := f.status[obj].(map[string]any)
	if cur == nil {
		cur = map[string]any{}
		f.status[obj] = cur
	}
	for k, v := range fields {
		cur[k] = v
	}
	f.mu.Unlock()
	f.notify("notify_status_update", []any{map[string]any{obj: fields}, 2.0})
}

func (f *fakeMoonraker) scriptList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.scripts...)
}

func (f *fakeMoonraker) eventList() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any{}, f.events...)
}

func (f *fakeMoonraker) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// fakeKlippy answers Klipper API endpoints on a unix socket.
type fakeKlippy struct {
	path     string
	mu       sync.Mutex
	calls    []string
	conflict bool
	status   map[string]any // objects/query answer
	hang     string         // endpoint that never answers
}

func newFakeKlippy(t *testing.T) *fakeKlippy {
	dir, err := os.MkdirTemp("", "k2c")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	k := &fakeKlippy{path: filepath.Join(dir, "uds")}
	ln, err := net.Listen("unix", k.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go k.serve(c)
		}
	}()
	return k
}

func (k *fakeKlippy) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		frame, err := r.ReadBytes(0x03)
		if err != nil {
			return
		}
		var m struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		json.Unmarshal(frame[:len(frame)-1], &m)
		k.mu.Lock()
		call := m.Method
		if m.Method == "gcode/script" {
			call += " " + fmt.Sprint(m.Params["script"])
		}
		k.calls = append(k.calls, call)
		conflict := k.conflict
		status := k.status
		hang := k.hang
		k.mu.Unlock()
		if m.Method == hang {
			continue
		}
		res := map[string]any{}
		switch m.Method {
		case "filament_conflict_check":
			res = map[string]any{"conflict": conflict, "extruder": false, "five_way": false}
		case "objects/query":
			res = map[string]any{"eventtime": 1.0, "status": status}
		}
		// An unrelated frame first, to check the client matches ids.
		fmt.Fprintf(c, `{"id":%d,"result":{}}`+"\x03", m.ID+999)
		b, _ := json.Marshal(map[string]any{"id": m.ID, "result": res})
		c.Write(append(b, 0x03))
	}
}

func (k *fakeKlippy) callList() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string{}, k.calls...)
}

const testGcode = `; generated by OrcaSlicer 2.2.0
; max_z_height: 10.00
START_PRINT EXTRUDER_TEMP=220 BED_TEMP=60
T0
G1 X10 Y10 Z0.2
T1
G1 X20
END_PRINT
; filament_type = PLA;PETG
; nozzle_diameter = 0.4
; printer_model = Creality K2
`

func baseStatus() map[string]any {
	var box map[string]any
	json.Unmarshal([]byte(`{"state":"connect","enable":1,"auto_refill":1,
	 "same_material":[["009001","0ff0000",["T1A"],"PLA"],["006001","000ff00",["T1C"],"PETG"]],
	 "map":{"T1A":"T1A","T1B":"T1B","T1C":"T1C","T1D":"T1D"},
	 "T1":{"state":"connect","temperature":"26","dry_and_humidity":"36",
	   "color_value":["0ff0000","0000000","000ff00","0000000"],
	   "material_type":["009001","-1","006001","-1"],"vender":["a","b","c","d"],"remain_len":["0","0","0","0"]}}`), &box)
	return map[string]any{
		"webhooks":                               map[string]any{"state": "ready", "state_message": "Printer is ready"},
		"print_stats":                            map[string]any{"state": "standby", "filename": ""},
		"extruder":                               map[string]any{"temperature": 25.0, "target": 0.0},
		"heater_bed":                             map[string]any{"temperature": 25.0, "target": 0.0},
		"box":                                    box,
		"filament_switch_sensor filament_sensor": map[string]any{"filament_detected": true},
		"output_pin LED":                         map[string]any{"value": 0.0},
	}
}

type harness struct {
	clockMu sync.Mutex
	offset  time.Duration
	t       *testing.T
	fm      *fakeMoonraker
	fk      *fakeKlippy
	svc     *Service
	dir     string
	stop    context.CancelFunc
}

func (h *harness) now() time.Time {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return time.Now().Add(h.offset)
}

func (h *harness) advance(d time.Duration) {
	h.clockMu.Lock()
	h.offset += d
	h.clockMu.Unlock()
}

func newHarness(t *testing.T, mod func(*config.Config)) *harness {
	return newHarnessFM(t, mod, nil)
}

func newHarnessFM(t *testing.T, mod func(*config.Config), fmMod func(*fakeMoonraker)) *harness {
	dir := t.TempDir()
	gdir := filepath.Join(dir, "gcodes")
	os.MkdirAll(gdir, 0o755)
	os.WriteFile(filepath.Join(gdir, "two.gcode"), []byte(testGcode), 0o644)
	cfg := config.Default()
	fm := newFakeMoonraker(t, baseStatus())
	if fmMod != nil {
		fmMod(fm)
	}
	fk := newFakeKlippy(t)
	cfg.Moonraker.URL = fm.url()
	cfg.Moonraker.ReconnectMaxS = 1
	cfg.KlippyUDS = fk.path
	cfg.Paths.Gcodes = gdir
	cfg.Paths.StateDir = filepath.Join(dir, "state")
	cfg.Paths.LogDir = filepath.Join(dir, "logs")
	cfg.Wifi.Enabled = false
	cfg.NTP.Manage = false
	cfg.DevSock.Enabled = false // tests must not bind ports 80 and 9999
	if mod != nil {
		mod(cfg)
	}
	svc := New(cfg, log.New(io.Discard, "", 0), "test", klippy.New(cfg.KlippyUDS))
	svc.Exec = func(ctx context.Context, name string, args ...string) (string, error) { return "", nil }
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, fm: fm, fk: fk, svc: svc, dir: dir, stop: cancel}
	svc.SetClock(h.now)
	go svc.Run(ctx)
	t.Cleanup(func() {
		cancel()
		fm.ts.Close()
		// Let an aborted prep finish its heaters-off and fault write before TempDir cleanup.
		for i := 0; i < 100 && svc.prepRunning(); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		svc.light.Stop()
		time.Sleep(100 * time.Millisecond)
	})
	h.waitFor("subscribed", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.subscribed) > 0
	})
	// A job already printing on k2core's first look is never second-guessed, so tests that
	// start a job wait for the first tick to see "standby".
	h.waitFor("first tick", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.lastPS != ""
	})
	return h
}

func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s", what)
}

func result(t *testing.T, r map[string]any) map[string]any {
	t.Helper()
	if e, ok := r["error"]; ok {
		t.Fatalf("agent error: %v", e)
	}
	m, _ := r["result"].(map[string]any)
	return m
}

func TestAgentConnects(t *testing.T) {
	h := newHarness(t, nil)
	h.fm.mu.Lock()
	id := h.fm.identified
	reg := strings.Join(h.fm.registered, ",")
	h.fm.mu.Unlock()
	if id["client_name"] != "k2core" || id["type"] != "agent" {
		t.Fatalf("identify %v", id)
	}
	for _, m := range []string{"k2core_status", "k2core_print_start", "k2core_cfs_set", "k2core_cfs_action", "k2core_wifi_scan", "k2core_system_info"} {
		if !strings.Contains(reg, m) {
			t.Errorf("%s not registered", m)
		}
	}
	st := result(t, h.fm.callAgent("k2core_status", map[string]any{}))
	if st["klippy_state"] != "ready" {
		t.Fatalf("status %v", st)
	}
	cf := st["cfs"].(map[string]any)
	if cf["present"] != true {
		t.Fatalf("cfs %v", cf)
	}
	// Unknown arguments shape gives a 400.
	r := h.fm.callAgent("k2core_cfs_set", "not an object")
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 400.0 {
		t.Fatalf("want 400, got %v", r)
	}
}

func TestPrintStart(t *testing.T) {
	h := newHarness(t, nil)
	res := result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}}))
	if res["started"] != true {
		t.Fatalf("not started: %v", res)
	}
	h.waitFor("print file start", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && strings.HasPrefix(s[len(s)-1], "SDCARD_PRINT_FILE")
	})
	want := []string{"BOX_ENABLE_CFS_PRINT ENABLE=1", "BOX_MODIFY_TN T1B=T1C", "LIGHT", "WAIT_TEMP_END",
		"M220 S100 SAVE1", "M221 S100 SAVE1", "M106 S0", "SDCARD_PRINT_FILE FILENAME='two.gcode'"}
	// The light step is a fade: a run of SET_PIN steps ending at full duty, folded to "LIGHT".
	var got []string
	steps := 0
	for _, sc := range h.fm.scriptList() {
		if strings.HasPrefix(sc, "SET_PIN PIN=LED VALUE=") {
			steps++
			if sc == "SET_PIN PIN=LED VALUE=1.000" {
				got = append(got, "LIGHT")
			}
			continue
		}
		if strings.HasPrefix(sc, "G4") {
			t.Fatal("G4 in the gcode stream")
		}
		got = append(got, sc)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") || steps < 10 {
		t.Fatalf("scripts (%d light steps)\n got %v\nwant %v", steps, got, want)
	}
	// load_slot found filament in the head (not loaded by k2core: trusted), so no load and
	// no filament_conflict_check (it always fails with a loaded head)
	if got := strings.Join(h.fk.callList(), ","); got != "pause_resume/cancel_continue_print" {
		t.Fatalf("klippy calls %s", got)
	}
	// Klipper starts the file: the job belongs to k2core, no observe checks.
	h.fm.setStatus("print_stats", map[string]any{"state": "printing", "filename": "two.gcode"})
	h.waitFor("owner", func() bool {
		st := h.svc.Status()
		return st["job"].(map[string]any)["owner"] == "k2core"
	})
	st := h.svc.Status()
	if p := st["prep"].(PrepStatus); p.Stage != "done" || p.Running {
		t.Fatalf("prep %+v", p)
	}
	// A second start is refused while printing.
	r := h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode"})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 409.0 {
		t.Fatalf("want 409: %v", r)
	}
	// State events went out.
	h.waitFor("state event", func() bool {
		for _, e := range h.fm.eventList() {
			if e["event"] == "state" {
				return true
			}
		}
		return false
	})
}

func TestPrintStartBlockedAndFailure(t *testing.T) {
	h := newHarness(t, nil)
	// No slot map: T1 maps to T1B, which is empty.
	res := result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode"}))
	if res["started"] != false {
		t.Fatalf("should be blocked: %v", res)
	}
	if len(h.fm.scriptList()) != 0 {
		t.Fatal("blocked start sent gcode")
	}
	// Klipper reports a conflict: prep stops, heaters off, fault 9003.
	h.fk.mu.Lock()
	h.fk.conflict = true
	h.fk.mu.Unlock()
	res = result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}, "skip": []string{"load_slot"}}))
	if res["started"] != true {
		t.Fatalf("%v", res)
	}
	h.waitFor("heaters off", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "TURN_OFF_HEATERS"
	})
	for _, s := range h.fm.scriptList() {
		if strings.HasPrefix(s, "SDCARD_PRINT_FILE") {
			t.Fatal("file started despite conflict")
		}
	}
	h.waitFor("fault 9003", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && e["event"] == "fault" && d["code"] == 9003.0 {
				return true
			}
		}
		return false
	})
	if p := h.svc.Status()["prep"].(PrepStatus); p.Stage != "failed" {
		t.Fatalf("prep %+v", p)
	}
	// Gcode failure path too.
	h.fk.mu.Lock()
	h.fk.conflict = false
	h.fk.mu.Unlock()
	h.fm.mu.Lock()
	h.fm.failScript = "WAIT_TEMP_END"
	h.fm.scripts = nil
	h.fm.mu.Unlock()
	result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}}))
	h.waitFor("heaters off after gcode error", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "TURN_OFF_HEATERS"
	})
	if s := h.fm.scriptList(); s[len(s)-2] != "WAIT_TEMP_END" {
		t.Fatalf("kept going after error: %v", s)
	}
}

func TestFaultFromKlipper(t *testing.T) {
	h := newHarness(t, nil)
	h.fm.setStatus("print_stats", map[string]any{"state": "printing", "filename": "x.gcode"})
	h.waitFor("printing", func() bool { return h.svc.st.Snapshot().PrintState() == "printing" })
	line := `!! {"code":"key839","msg":"filament error, no filament detected at box extrude position","values":[1,"D"]}`
	h.fm.notify("notify_gcode_response", []any{line})
	h.fm.notify("notify_gcode_response", []any{line}) // duplicate within 5 s is dropped
	var fault map[string]any
	h.waitFor("fault event", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && e["event"] == "fault" && d["code"] == 2839.0 {
				fault = d
				return true
			}
		}
		return false
	})
	if fault["source"] != "box" || fault["action"] != "klipper_pauses" || fault["key"] != "key839" {
		t.Fatalf("fault %v", fault)
	}
	fl := result(t, h.fm.callAgent("k2core_fault_list", map[string]any{}))
	act := fl["active"].([]any)
	if len(act) != 1 {
		t.Fatalf("active %v", act)
	}
	id := act[0].(map[string]any)["id"].(string)
	cl := result(t, h.fm.callAgent("k2core_fault_clear", map[string]any{"id": id}))
	if cl["cleared"] != 1.0 || len(h.svc.faults.Active()) != 0 {
		t.Fatalf("clear %v", cl)
	}
	// Klipper shutdown becomes fault 9001.
	h.fm.setStatus("webhooks", map[string]any{"state": "shutdown", "state_message": "MCU shutdown"})
	h.waitFor("shutdown fault", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && d["code"] == 9001.0 {
				return true
			}
		}
		return false
	})
}

func TestCFSActions(t *testing.T) {
	h := newHarness(t, nil)
	res := result(t, h.fm.callAgent("k2core_cfs_set", map[string]any{"box": 1, "slot": "b", "material": "006001", "color": "#1B04AE"}))
	if res["ok"] != true {
		t.Fatal(res)
	}
	res = result(t, h.fm.callAgent("k2core_cfs_set", map[string]any{"box": 0, "color": "ffffff", "material": "001001"}))
	res = result(t, h.fm.callAgent("k2core_cfs_action", map[string]any{"box": 1, "slot": "C", "action": "refresh"}))
	want := []string{
		"BOX_MODIFY_TN_DATA ADDR=1 NUM=B PART=material_type DATA=006001",
		"BOX_MODIFY_TN_DATA ADDR=1 NUM=B PART=color_value DATA=01b04ae",
		"FILAMENT_RACK_MODIFY COLOR_VALUE=0ffffff MATERIAL_TYPE=001001",
		"BOX_INFO_REFRESH ADDR=1 NUM=4",
	}
	if got := h.fm.scriptList(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", got)
	}
	for _, bad := range []map[string]any{
		{"box": 1, "slot": "B", "material": "PLA PLUS"},
		{"box": 5, "slot": "B", "material": "006001"},
		{"box": 1, "slot": "E", "color": "#000000"},
	} {
		r := h.fm.callAgent("k2core_cfs_set", bad)
		if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 400.0 {
			t.Errorf("%v: want 400, got %v", bad, r)
		}
	}
	// Unconnected CFS unit is refused with 409 instead of wedging Klipper's RS-485 bus.
	for _, call := range []struct {
		m string
		a map[string]any
	}{
		{"k2core_cfs_action", map[string]any{"box": 2, "action": "refresh"}},
		{"k2core_cfs_set", map[string]any{"box": 2, "slot": "A", "material": "006001"}},
	} {
		r := h.fm.callAgent(call.m, call.a)
		if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 409.0 {
			t.Errorf("%s %v: want 409, got %v", call.m, call.a, r)
		}
	}
	// Refused while printing.
	h.fm.setStatus("print_stats", map[string]any{"state": "printing", "filename": "x.gcode"})
	h.waitFor("printing", func() bool { return h.svc.st.Snapshot().PrintState() == "printing" })
	r := h.fm.callAgent("k2core_cfs_set", map[string]any{"box": 1, "slot": "A", "color": "#000000"})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 403.0 {
		t.Errorf("while printing: %v", r)
	}
}

func TestObservedMoonrakerJob(t *testing.T) {
	h := newHarness(t, nil)
	// Another client starts two.gcode with the identity map: T1 goes to the empty T1B.
	h.fm.setStatus("print_stats", map[string]any{"state": "printing", "filename": "two.gcode"})
	h.waitFor("pause", func() bool {
		for _, c := range h.fm.callList() {
			if c == "printer.print.pause" {
				return true
			}
		}
		return false
	})
	h.waitFor("job check fault", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && d["code"] == 9005.0 && d["action"] == "k2core_paused" {
				return true
			}
		}
		return false
	})
	if h.svc.Status()["job"].(map[string]any)["owner"] != "moonraker" {
		t.Fatal("owner")
	}
}

func TestHookAndReconnect(t *testing.T) {
	h := newHarness(t, nil)
	// Install the hook: k2core must start files through the renamed command.
	h.fm.mu.Lock()
	h.fm.status["gcode_macro SDCARD_PRINT_FILE"] = map[string]any{}
	h.fm.conn.Close() // drop the agent connection, it must come back on its own
	h.fm.mu.Unlock()
	h.waitFor("hook seen after reconnect", func() bool { return h.svc.hookInstalled() })
	h.fm.callAgent("k2core_cfs_map", map[string]any{"map": map[string]any{"T1": "T1C"}})
	h.fm.notify("k2core_print_request", map[string]any{"filename": "two.gcode"})
	h.waitFor("hook start", func() bool {
		for _, s := range h.fm.scriptList() {
			if s == "_K2CORE_SDCARD_PRINT_FILE FILENAME='two.gcode'" {
				return true
			}
		}
		return false
	})
}

// The stock K2 Moonraker has agents but no connection.register_remote_method (-32601).
// k2core must stay connected, answer relayed calls and send events anyway.
func TestNoRemoteMethodRegistration(t *testing.T) {
	h := newHarnessFM(t, nil, func(f *fakeMoonraker) { f.noRegister = true })
	st := result(t, h.fm.callAgent("k2core_status", map[string]any{}))
	mr := st["moonraker"].(map[string]any)
	if mr["connected"] != true || mr["remote_methods"] != false || st["klippy_state"] != "ready" {
		t.Fatalf("status %v", st)
	}
	line := `!! {"code":"key831","msg":"serial_485 communication timeout","values":[1]}`
	h.fm.notify("notify_gcode_response", []any{line})
	h.waitFor("fault event without registration", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && d["code"] == 2831.0 {
				return true
			}
		}
		return false
	})
	time.Sleep(2 * time.Second)
	h.fm.mu.Lock()
	n := h.fm.identifies
	h.fm.mu.Unlock()
	if n != 1 || !h.svc.mr.Connected() {
		t.Fatalf("connection was dropped: %d identifies, connected %v", n, h.svc.mr.Connected())
	}
	res := result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}}))
	if res["started"] != true {
		t.Fatalf("print start: %v", res)
	}
}

// With Moonraker gone, the idle heater-off must still happen, through Klipper's own socket.
func TestSafetyWhileMoonrakerDown(t *testing.T) {
	h := newHarness(t, nil)
	h.fk.mu.Lock()
	h.fk.status = map[string]any{
		"webhooks":    map[string]any{"state": "ready"},
		"print_stats": map[string]any{"state": "standby", "filename": ""},
		"extruder":    map[string]any{"temperature": 200.0, "target": 200.0},
		"heater_bed":  map[string]any{"temperature": 60.0, "target": 60.0},
		"box":         map[string]any{},
	}
	h.fk.mu.Unlock()
	// Stop accepting, then drop the agent's websocket (hijacked, so Close doesn't do it).
	h.fm.ts.Listener.Close()
	h.fm.mu.Lock()
	h.fm.conn.Close()
	h.fm.mu.Unlock()
	h.waitFor("moonraker down", func() bool { return !h.svc.mr.Connected() })
	h.waitFor("state from klippy socket", func() bool {
		return h.svc.st.Snapshot().Num("extruder", "target") == 200
	})
	time.Sleep(1500 * time.Millisecond) // let a tick start the idle clock
	h.advance(31 * time.Minute)
	h.waitFor("heaters off via klippy socket", func() bool {
		for _, c := range h.fk.callList() {
			if c == "gcode/script TURN_OFF_HEATERS" {
				return true
			}
		}
		return false
	})
	found := false
	for _, f := range h.svc.faults.Active() {
		if f.Code == 9004 && f.Action == "heaters_off" {
			found = true
		}
	}
	if !found {
		t.Fatal("no 9004 fault recorded")
	}
}

func TestLightMethod(t *testing.T) {
	h := newHarness(t, nil)
	res := result(t, h.fm.callAgent("k2core_light", map[string]any{"level": 0.5, "ramp_ms": 0}))
	if res["level"] != 0.5 {
		t.Fatal(res)
	}
	h.waitFor("instant set", func() bool {
		for _, sc := range h.fm.scriptList() {
			if sc == "SET_PIN PIN=LED VALUE=0.218" {
				return true
			}
		}
		return false
	})
	r := h.fm.callAgent("k2core_light", map[string]any{"level": 2})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 400.0 {
		t.Fatalf("want 400: %v", r)
	}
	result(t, h.fm.callAgent("k2core_light", map[string]any{"on": false, "ramp_ms": 200}))
	h.waitFor("fade off", func() bool {
		s := h.fm.scriptList()
		return s[len(s)-1] == "SET_PIN PIN=LED VALUE=0.000"
	})
}

// Each fade step must wait for the reply to its own gcode request: with a Moonraker that takes
// 30 ms per gcode, never more than one SET_PIN in flight, and the steps span the ramp.
func TestLightStepsWaitForReplies(t *testing.T) {
	h := newHarnessFM(t, nil, func(f *fakeMoonraker) { f.gcodeDelay = 30 * time.Millisecond })
	h.svc.st.Merge(map[string]any{"output_pin LED": map[string]any{"value": 1.0}})
	h.fm.mu.Lock()
	h.fm.status["output_pin LED"] = map[string]any{"value": 1.0}
	h.fm.mu.Unlock()
	start := time.Now()
	result(t, h.fm.callAgent("k2core_light", map[string]any{"on": false, "ramp_ms": 1000}))
	h.waitFor("fade end", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "SET_PIN PIN=LED VALUE=0.000"
	})
	h.fm.mu.Lock()
	defer h.fm.mu.Unlock()
	if h.fm.maxInflight > 1 {
		t.Fatalf("%d SET_PIN requests in flight at once", h.fm.maxInflight)
	}
	var times []time.Duration
	var duties []float64
	for i, sc := range h.fm.scripts {
		if strings.HasPrefix(sc, "SET_PIN PIN=LED VALUE=") {
			times = append(times, h.fm.scriptTimes[i].Sub(start))
			v, _ := strconv.ParseFloat(strings.TrimPrefix(sc, "SET_PIN PIN=LED VALUE="), 64)
			duties = append(duties, v)
		}
	}
	if len(times) < 8 {
		t.Fatalf("only %d steps: %v", len(times), times)
	}
	if last := times[len(times)-1]; last < 900*time.Millisecond {
		t.Fatalf("fade ended at %v, want about 1 s (times %v)", last, times)
	}
	// Duty must follow wall-clock time: a step sent before 0.4 s is still above 0.3.
	for i, at := range times {
		if at < 400*time.Millisecond && duties[i] < 0.3 {
			t.Fatalf("duty %v already at %v (times %v duties %v)", duties[i], at, times, duties)
		}
	}
}

// The light's start value comes from a fresh query, not a stale or missing subscription value.
func TestLightStartValue(t *testing.T) {
	h := newHarness(t, nil)
	h.fm.mu.Lock()
	delete(h.fm.status, "output_pin LED")
	h.fm.mu.Unlock()
	h.svc.st.Reset()
	if _, err := h.svc.lightDuty(context.Background()); err == nil {
		t.Fatal("no LED anywhere: want an error, not 0")
	}
	h.svc.st.Merge(map[string]any{"output_pin LED": map[string]any{"value": 0.0}})
	h.fm.mu.Lock()
	h.fm.status["output_pin LED"] = map[string]any{"value": 1.0}
	h.fm.mu.Unlock()
	if v, err := h.svc.lightDuty(context.Background()); err != nil || v != 1 {
		t.Fatalf("want the fresh 1.0, got %v %v", v, err)
	}
}

func cfsOpStage(h *harness) string {
	return h.svc.Status()["cfs_op"].(CFSOp).Stage
}

func TestCFSLoadUnload(t *testing.T) {
	h := newHarness(t, nil)
	// T1B is empty in the fixture.
	r := h.fm.callAgent("k2core_cfs_action", map[string]any{"box": 1, "slot": "B", "action": "load"})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 409.0 {
		t.Fatalf("empty slot: %v", r)
	}
	res := result(t, h.fm.callAgent("k2core_cfs_action", map[string]any{"box": 1, "slot": "A", "action": "load"}))
	if res["started"] != true || res["slot"] != "T1A" {
		t.Fatal(res)
	}
	h.waitFor("load done", func() bool { return cfsOpStage(h) == "done" })
	want := "BOX_LOAD_MATERIAL_HEATING|BOX_LOAD_MATERIAL_CUT_MATERIAL|BOX_LOAD_MATERIAL_RETRUDE_MATERIAL|" +
		"BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=T1A|BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=T1A|BOX_LOAD_MATERIAL_END"
	if got := strings.Join(h.fm.scriptList(), "|"); got != want {
		t.Fatalf("load\n got %s\nwant %s", got, want)
	}
	if st := h.svc.Status()["toolhead"].(map[string]any); st["slot"] != "T1A" {
		t.Fatalf("toolhead after a verified load: %v", st)
	}
	h.fm.mu.Lock()
	h.fm.scripts = nil
	h.fm.mu.Unlock()
	// the unload empties the toolhead sensor (it is only "done" when it does)
	h.fm.setOnScript(func(sc string) {
		if sc == "BOX_QUIT_MATERIAL" {
			h.fm.setStatus("filament_switch_sensor filament_sensor", map[string]any{"filament_detected": false})
		}
	})
	result(t, h.fm.callAgent("k2core_cfs_action", map[string]any{"action": "unload"}))
	h.waitFor("unload done", func() bool { return cfsOpStage(h) == "done" && len(h.fm.scriptList()) == 1 })
	if s := h.fm.scriptList(); s[0] != "BOX_QUIT_MATERIAL" {
		t.Fatal(s)
	}
	h.fm.setOnScript(nil)
	h.fm.setStatus("filament_switch_sensor filament_sensor", map[string]any{"filament_detected": true})
	h.waitFor("sensor", func() bool { d, _ := h.svc.st.Snapshot().FilamentDetected(); return d })
	h.fm.mu.Lock()
	h.fm.scripts = nil
	h.fm.mu.Unlock()
	result(t, h.fm.callAgent("k2core_cfs_action", map[string]any{"box": 0, "action": "load"}))
	h.waitFor("rack load", func() bool { return cfsOpStage(h) == "done" && len(h.fm.scriptList()) == 1 })
	if s := h.fm.scriptList(); s[0] != "LOAD_MATERIAL" {
		t.Fatal(s)
	}
	// A failing step stops the load, turns the heaters off and records 9008.
	h.fm.mu.Lock()
	h.fm.scripts = nil
	h.fm.failScript = "BOX_LOAD_MATERIAL_CUT_MATERIAL"
	h.fm.mu.Unlock()
	result(t, h.fm.callAgent("k2core_cfs_action", map[string]any{"box": 1, "slot": "C", "action": "load"}))
	h.waitFor("load failed", func() bool { return cfsOpStage(h) == "failed" })
	h.waitFor("heaters off", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "TURN_OFF_HEATERS"
	})
	if got := strings.Join(h.fm.scriptList(), "|"); got != "BOX_LOAD_MATERIAL_HEATING|BOX_LOAD_MATERIAL_CUT_MATERIAL|TURN_OFF_HEATERS" {
		t.Fatalf("after failure: %s", got)
	}
	found := false
	for _, f := range h.svc.faults.Active() {
		found = found || f.Code == 9008
	}
	if !found {
		t.Fatal("no 9008 fault")
	}
	// Not while printing.
	h.fm.setStatus("print_stats", map[string]any{"state": "printing", "filename": "x.gcode"})
	h.waitFor("printing", func() bool { return h.svc.st.Snapshot().PrintState() == "printing" })
	r = h.fm.callAgent("k2core_cfs_action", map[string]any{"action": "unload"})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 409.0 {
		t.Fatalf("unload while printing: %v", r)
	}
}

// Device-socket modifyMaterial goes through the same path: code from rfid, colour from
// "#0RRGGBB", then a slot refresh.
func TestModifyMaterialPath(t *testing.T) {
	h := newHarness(t, nil)
	if err := (devBackend{h.svc}).ModifyMaterial(context.Background(), 1, 'C', "006001", "#0ffffff"); err != nil {
		t.Fatal(err)
	}
	want := "BOX_MODIFY_TN_DATA ADDR=1 NUM=C PART=material_type DATA=006001|" +
		"BOX_MODIFY_TN_DATA ADDR=1 NUM=C PART=color_value DATA=0ffffff|BOX_INFO_REFRESH ADDR=1 NUM=4"
	if got := strings.Join(h.fm.scriptList(), "|"); got != want {
		t.Fatalf("got %s", got)
	}
}

// The fade goes over Moonraker HTTP by default, and readback logs the pin after each step.
func TestLightHTTPTransport(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Light.Readback = true })
	result(t, h.fm.callAgent("k2core_light", map[string]any{"level": 1, "ramp_ms": 200}))
	h.waitFor("fade over http", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "SET_PIN PIN=LED VALUE=1.000"
	})
	n := 0
	for _, c := range h.fm.callList() {
		if c == "http:gcode" {
			n++
		}
	}
	if n < 3 {
		t.Fatalf("only %d HTTP gcode posts", n)
	}
	// ws transport uses the agent socket.
	h2 := newHarness(t, func(c *config.Config) { c.Light.Transport = "ws" })
	result(t, h2.fm.callAgent("k2core_light", map[string]any{"level": 1, "ramp_ms": 0}))
	h2.waitFor("ws set", func() bool {
		for _, c := range h2.fm.callList() {
			if c == "printer.gcode.script" {
				return true
			}
		}
		return false
	})
}

// The power-loss clear endpoint is skipped when print_stats.power_loss is 0, and an endpoint
// that never answers times out after print.endpoint_timeout_s.
func TestPowerLossSkipAndEndpointTimeout(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Print.EndpointTimeoutS = 1 })
	h.fm.setStatus("print_stats", map[string]any{"power_loss": 0.0})
	h.waitFor("power_loss seen", func() bool {
		_, ok := printer.AsFloat(h.svc.st.Snapshot().Get("print_stats", "power_loss"))
		return ok
	})
	res := result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}}))
	if res["started"] != true {
		t.Fatal(res)
	}
	for _, st := range res["steps"].([]any) {
		if st == "power_loss_clear" {
			t.Fatal("power_loss_clear planned with power_loss = 0")
		}
	}
	h.waitFor("started", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && strings.HasPrefix(s[len(s)-1], "SDCARD_PRINT_FILE")
	})
	for _, c := range h.fk.callList() {
		if c == "pause_resume/cancel_continue_print" {
			t.Fatal("endpoint called with nothing pending")
		}
	}
	// A hanging endpoint fails within the timeout instead of blocking the prep.
	h.fk.mu.Lock()
	h.fk.hang = "filament_conflict_check"
	h.fk.mu.Unlock()
	h.svc.st.Merge(map[string]any{"print_stats": map[string]any{"state": "standby"}})
	h.fm.setStatus("print_stats", map[string]any{"state": "standby"})
	h.waitFor("standby", func() bool { return h.svc.st.Snapshot().PrintState() == "standby" && !h.svc.busy() })
	t0 := time.Now()
	result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}, "skip": []string{"load_slot"}}))
	h.waitFor("prep failed", func() bool {
		return h.svc.Status()["prep"].(PrepStatus).Stage == "failed"
	})
	if el := time.Since(t0); el > 5*time.Second {
		t.Fatalf("endpoint timeout took %v", el)
	}
}

// k2core_print_cancel names itself as the cause.
func TestPrepCancelCause(t *testing.T) {
	h := newHarness(t, nil)
	h.fk.mu.Lock()
	h.fk.hang = "filament_conflict_check"
	h.fk.mu.Unlock()
	result(t, h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode", "slot_map": map[string]any{"T1": "T1C"}, "skip": []string{"load_slot"}}))
	time.Sleep(300 * time.Millisecond)
	result(t, h.fm.callAgent("k2core_print_cancel", map[string]any{}))
	h.waitFor("aborted", func() bool { return h.svc.Status()["prep"].(PrepStatus).Stage == "aborted" })
	if e := h.svc.Status()["prep"].(PrepStatus).Error; !strings.Contains(e, "k2core_print_cancel") {
		t.Fatalf("error %q", e)
	}
}

// Idle-off end to end: the light reported on by Moonraker (not set by k2core) while idle
// starts the timer, k2core_status shows it, and after light.idle_off_min the light fades off
// through the normal fade path.
func TestLightIdleOff(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Light.RampMS = 200 })
	if st := h.svc.Status()["light"].(map[string]any); st["idle_off_s"] != nil {
		t.Fatalf("light off: want no timer, got %v", st)
	}
	h.fm.mu.Lock()
	h.fm.status["output_pin LED"] = map[string]any{"value": 1.0}
	h.fm.mu.Unlock()
	h.svc.st.Merge(map[string]any{"output_pin LED": map[string]any{"value": 1.0}})
	h.waitFor("timer started", func() bool {
		s, _ := h.svc.Status()["light"].(map[string]any)["idle_off_s"].(int64)
		return s > 590 && s <= 600
	})
	for _, sc := range h.fm.scriptList() {
		if strings.HasPrefix(sc, "SET_PIN") {
			t.Fatalf("light touched before the timeout: %q", sc)
		}
	}
	h.advance(10*time.Minute + time.Second)
	h.waitFor("faded off", func() bool {
		s := h.fm.scriptList()
		return len(s) > 1 && s[len(s)-1] == "SET_PIN PIN=LED VALUE=0.000"
	})
}

// A CFS bay never takes flexible filament, by name or by a code the CFS reports as TPU; the
// rack (box 0) does.
func TestCFSSetRefusesFlexible(t *testing.T) {
	h := newHarness(t, nil)
	r := h.fm.callAgent("k2core_cfs_set", map[string]any{"box": 1, "slot": "a", "material": "TPU"})
	if e, _ := r["error"].(map[string]any); e == nil || e["code"] != 409.0 || !strings.Contains(fmt.Sprint(e["message"]), "external spool holder") {
		t.Fatalf("TPU in a bay must be refused with 409: %+v", r)
	}
	res := result(t, h.fm.callAgent("k2core_cfs_set", map[string]any{"box": 1, "slot": "a", "material": "PLA"}))
	if res["ok"] != true {
		t.Fatalf("PLA in a bay: %v", res)
	}
}
