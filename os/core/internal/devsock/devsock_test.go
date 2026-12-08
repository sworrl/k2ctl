package devsock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

type backend struct {
	mu         sync.Mutex
	scripts    []string
	confirms   []string
	calls      []string
	lights     []string
	materials  []string
	cfsActions []string
	starts     []string
	files      string // JSON for server.files.list, "" for none
}

func (b *backend) StartPrint(ctx context.Context, filename string, slotMap map[string]string, from string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.starts = append(b.starts, fmt.Sprintf("%s %v", filename, slotMap))
	if filename == "blocked.gcode" {
		return fmt.Errorf("T0 wants PLA but slot T1A holds PETG.")
	}
	return nil
}

func (b *backend) ModifyMaterial(ctx context.Context, box int, slot byte, material, color string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.materials = append(b.materials, fmt.Sprintf("%d%c %s %s", box, slot, material, color))
	return nil
}

func (b *backend) CFSAction(ctx context.Context, box int, slot byte, action string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := "-"
	if slot != 0 {
		s = string(slot)
	}
	b.cfsActions = append(b.cfsActions, fmt.Sprintf("%s %d%s", action, box, s))
	return nil
}

func (b *backend) Light(level float64, ramp time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lights = append(b.lights, fmt.Sprintf("%.2f/%v", level, ramp))
}

func (b *backend) Snapshot() printer.Snapshot {
	return printer.Snapshot{
		"print_stats":     {"state": "printing", "filename": "a.gcode", "print_duration": 100.0},
		"extruder":        {"temperature": 219.5, "target": 220.0},
		"heater_bed":      {"temperature": 60.0, "target": 60.0},
		"output_pin LED":  {"value": 1.0},
		"output_pin fan0": {"value": 0.5},
		"output_pin fan1": {"value": 0.0},
		"box": {"state": "connect", "enable": 1.0, "map": map[string]any{"T1A": "T1C"},
			"same_material": []any{[]any{"006001", "000ff00", []any{"T1C"}, "PETG"}},
			"T1": map[string]any{"state": "connect", "temperature": "26", "dry_and_humidity": "36",
				"material_type": []any{"-1", "-1", "006001", "-1"}, "color_value": []any{"0", "0", "000ff00", "0"},
				"vender": []any{"-1", "-1", "x", "-1"}, "sn": "SECRET"},
			"T2": map[string]any{"state": "None", "material_type": []any{"-1", "-1", "-1", "-1"}}},
		"virtual_sdcard": {"progress": 0.5, "layer": 42.0, "cur_print_data": map[string]any{"metadata": map[string]any{"layer_count": 180.0}}},
	}
}
func (b *backend) Script(ctx context.Context, g string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scripts = append(b.scripts, g)
	return nil
}
func (b *backend) Moonraker(ctx context.Context, m string, p any, out any) error {
	b.mu.Lock()
	b.calls = append(b.calls, m)
	files := b.files
	b.mu.Unlock()
	if m == "server.files.list" && files != "" && out != nil {
		return json.Unmarshal([]byte(files), out)
	}
	return nil
}
func (b *backend) Confirm(action, from string, run func(ctx context.Context) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.confirms = append(b.confirms, action)
	return nil
}

func TestAllowedRemote(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:1": true, "192.168.13.5:80": true, "10.1.2.3:1": true,
		"[fe80::1]:1": true, "8.8.8.8:1": false, "[2001:db8::1]:1": false, "garbage": false} {
		if AllowedRemote(addr) != want {
			t.Errorf("%s want %v", addr, want)
		}
	}
}

func TestSafeName(t *testing.T) {
	for n, ok := range map[string]bool{"a.gcode": true, "../a.gcode": false, "a/b.gcode": false, ".x.gcode": false,
		"server.key": false, "a'b.gcode": false, "x.GCODE": true} {
		if _, got := SafeName(n); got != ok {
			t.Errorf("%q want %v", n, ok)
		}
	}
}

func TestBuildState(t *testing.T) {
	st := BuildState((&backend{}).Snapshot(), config.Default().Print)
	if st["modelFanPct"] != 50 || st["fan"] != 1 || st["fanCase"] != 0 {
		t.Fatalf("fans: %v", st)
	}
	// Creality Print's table: a finished job must not read as paused (5), or the app
	// refuses the next send.
	for ps, want := range map[string]int{"standby": 0, "printing": 1, "complete": 2, "error": 3, "cancelled": 4, "paused": 5, "": 0} {
		if got := DeviceState(ps); got != want {
			t.Errorf("DeviceState(%q) = %d, want %d", ps, got, want)
		}
	}
	if busy("printing") != 1 || busy("paused") != 1 || busy("complete") != 0 || st["deviceState"] != 1 {
		t.Fatalf("deviceState: %v", st["deviceState"])
	}
	if st["state"] != 1 || st["printProgress"] != 50 || st["nozzleTemp"] != "219.500000" || st["lightSw"] != 1 || st["printLeftTime"] != 100 || st["layer"] != 42 || st["TotalLayer"] != 180 {
		t.Fatalf("%v", st)
	}
	// While k2core runs pre-print prep after a cancelled print, BuildState reports the new
	// file as printing (state 1, deviceState 1) with its selfTestStep instead of stale "Print Abort".
	prepSn := (&backend{}).Snapshot()
	prepSn["print_stats"] = map[string]any{"state": "cancelled", "filename": "old.gcode", "print_duration": 2778.0}
	prepSn["k2core_prep"] = map[string]any{"running": true, "filename": "new.gcode", "stage": "load_slot", "elapsed": 14.0}
	pst := BuildState(prepSn, config.Default().Print)
	if pst["state"] != 1 || pst["deviceState"] != 1 || pst["selfTestStep"] != 7 || pst["printFileName"] != "new.gcode" || pst["printProgress"] != 0 || pst["printJobTime"] != 14 {
		t.Fatalf("prep state: %v", pst)
	}
	d := Diff(st, map[string]any{"state": 1, "printProgress": 51})
	if len(d) != 1 || d["printProgress"] != 51 {
		t.Fatalf("diff %v", d)
	}
	faultSn := (&backend{}).Snapshot()
	faultSn["k2core_fault"] = map[string]any{"errcode": 9021, "key": 9021, "value": "Feed watchdog paused the print"}
	fst := BuildState(faultSn, config.Default().Print)
	errMap, _ := fst["err"].(map[string]any)
	if errMap["errcode"] != 9021 || errMap["key"] != 9021 || errMap["value"] != "Feed watchdog paused the print" {
		t.Fatalf("fault err: %v", fst["err"])
	}
}

func TestTimeLeft(t *testing.T) {
	// no slicer estimate: the pace alone, and nothing before there is a percent to go on
	if got := TimeLeft(0.5, 100, 0); got != 100 {
		t.Errorf("pace: %v", got)
	}
	if got := TimeLeft(0.005, 600, 0); got != 0 {
		t.Errorf("early, no estimate: %v", got)
	}
	// the slicer's number while the start gcode heats and dwells (progress still 0)
	if got := TimeLeft(0, 600, 16179); got != 16179 {
		t.Errorf("start: %v", got)
	}
	// the tray print at 09:46: M73 said 29 %, 5426 s elapsed, slicer said 4h29m. Bytes
	// (23 %) and pace alone gave 5h02m; the blend lands between the slicer (3h11m) and
	// the measured pace (3h41m).
	got := TimeLeft(0.29, 5426, 16179)
	if got < 11400 || got > 13300 {
		t.Errorf("mid print: %v", got)
	}
	// near the end it is the measured pace
	if got := TimeLeft(0.99, 16000, 16179); got < 150 || got > 170 {
		t.Errorf("end: %v", got)
	}
	// progress sources and the estimate from Creality's Klipper
	sn := printer.Snapshot{
		"virtual_sdcard": {"progress": 0.2, "cur_print_data": map[string]any{"metadata": map[string]any{"estimated_time": 1000.0}}},
		"display_status": {"progress": 0.3},
	}
	if JobProgress(sn) != 0.3 || SlicerEstimate(sn) != 1000 {
		t.Errorf("progress %v estimate %v", JobProgress(sn), SlicerEstimate(sn))
	}
	delete(sn, "display_status")
	if JobProgress(sn) != 0.2 || SlicerEstimate(printer.Snapshot{}) != 0 {
		t.Errorf("fallbacks: %v %v", JobProgress(sn), SlicerEstimate(printer.Snapshot{}))
	}
	// an M73 that disagrees with the file position by more than 20 points is ignored
	sn["display_status"] = map[string]any{"progress": 0.45}
	sn["virtual_sdcard"] = map[string]any{"progress": 0.93}
	if JobProgress(sn) != 0.93 {
		t.Errorf("stale M73 must lose: %v", JobProgress(sn))
	}
	sn["virtual_sdcard"] = map[string]any{"progress": 0.4}
	if JobProgress(sn) != 0.45 {
		t.Errorf("agreeing M73 wins: %v", JobProgress(sn))
	}
	// the countdown falls second by second while the slicer's progress stands still,
	// re-blends when it moves, and starts over for another file or a restarted one
	var cd Countdown
	a := cd.Left("a.gcode", 0.29, 5426, 16179)
	if b := cd.Left("a.gcode", 0.29, 5436, 16179); b != a-10 {
		t.Errorf("countdown: %v then %v", a, b)
	}
	if c := cd.Left("a.gcode", 0.30, 5500, 16179); c != TimeLeft(0.30, 5500, 16179) {
		t.Errorf("re-blend: %v", c)
	}
	if d := cd.Left("b.gcode", 0, 0, 1000); d != 1000 {
		t.Errorf("new file: %v", d)
	}
	if e := cd.Left("b.gcode", 0.5, 100, 0); e != 100 {
		t.Errorf("no estimate: %v", e)
	}
	if f := cd.Left("b.gcode", 0.5, 300, 0); f != 0 {
		t.Errorf("never below zero: %v", f)
	}
}

func newServer(t *testing.T) (*Server, *backend, string) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Paths.Gcodes = dir
	b := &backend{}
	return New(cfg, b, log.New(io.Discard, "", 0)), b, dir
}

func TestHTTP(t *testing.T) {
	s, _, dir := newServer(t)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	for _, p := range []string{"/downloads/defData/cert/server.key", "/downloads/", "/get", "/sse", "/"} {
		r, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != 404 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
		r.Body.Close()
	}
	r, _ := http.Get(ts.URL + "/info")
	var info map[string]any
	json.NewDecoder(r.Body).Decode(&info)
	if info["model"] != "F021" || info["sn"] != "000000000000" || r.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("info %v", info)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "cube.gcode")
	fw.Write([]byte("G28\n"))
	mw.Close()
	r, _ = http.Post(ts.URL+"/upload", mw.FormDataContentType(), &body)
	if r.StatusCode != 200 {
		t.Fatalf("upload %d", r.StatusCode)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "cube.gcode")); err != nil || string(b) != "G28\n" {
		t.Fatal("upload content", err)
	}
	r, _ = http.Get(ts.URL + "/downloads/gcode/cube.gcode")
	got, _ := io.ReadAll(r.Body)
	if string(got) != "G28\n" {
		t.Fatal("download")
	}
}

func TestWebSocket(t *testing.T) {
	s, b, dir := newServer(t)
	ts := httptest.NewServer(s.WSHandler())
	defer ts.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/anything", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var first, count map[string]any
	c.ReadJSON(&first)
	c.ReadJSON(&count)
	if first["model"] != "F021" || count["connectionCount"] != 1.0 {
		t.Fatalf("%v %v", first, count)
	}
	send := func(m string, p map[string]any) {
		c.WriteJSON(map[string]any{"method": m, "params": p})
	}
	send("set", map[string]any{"gcodeCmd": "G28", "setPrinterCfg": "x", "restartKlipper": 1, "resetSystem": 1})
	send("set", map[string]any{"lightSw": 0})
	send("set", map[string]any{"lightSw": map[string]any{"on": 1, "level": 0.5, "ramp_ms": 300}})
	send("set", map[string]any{"fanCase": 1})
	send("set", map[string]any{"fanAuxiliary": 0})
	send("set", map[string]any{"modelFanPct": 40})
	send("set", map[string]any{"nozzleTempControl": 400})
	send("set", map[string]any{"bedTempControl": map[string]any{"num": 0, "val": 70}})
	send("set", map[string]any{"setFeedratePct": 125})
	send("set", map[string]any{"feedInOrOut": map[string]any{"boxId": 1, "materialId": 3, "isFeed": 1}})
	send("set", map[string]any{"feedInOrOut": map[string]any{"boxId": 1, "materialId": 3, "isFeed": 0}})
	send("set", map[string]any{"refreshBox": map[string]any{"boxId": 1, "materialId": 2}})
	send("set", map[string]any{"stop": 1})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "boxType": 0, "id": 2, "rfid": "06001",
		"type": "PETG", "vendor": "x", "name": "y", "color": "#0ffffff", "minTemp": 230.00000001, "maxTemp": 250.00000001, "pressure": 0.04}})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "boxType": 0, "id": 1, "rfid": "0", "type": "PLA", "color": "#0112233"}})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "id": 7, "type": "PLA"}})
	// Creality Print "send and print": colorMatch for the file, then multiColorPrint with the
	// path it saw in retGcodeFileInfo2; or opGcodeFile printprt: for a plain start.
	send("set", map[string]any{"colorMatch": map[string]any{"path": dir + "/legs.gcode",
		"list": []map[string]any{{"id": "T1A", "type": "PLA", "color": "#ffffff", "boxId": 1, "materialId": 3}}}})
	send("set", map[string]any{"multiColorPrint": map[string]any{"gcode": dir + "/legs.gcode", "enableSelfTest": 0}})
	send("set", map[string]any{"opGcodeFile": "printprt:" + dir + "/cube.gcode", "enableSelfTest": 0})
	send("set", map[string]any{"opGcodeFile": "printprt:" + dir + "/blocked.gcode"})
	send("set", map[string]any{"opGcodeFile": "deleteprt:" + dir + "/cube.gcode"})
	send("set", map[string]any{"opGcodeFile": "printprt:/etc/passwd"})
	send("set", map[string]any{"opGcodeFile": "printprt:" + dir + "/../x.gcode"})
	send("set", map[string]any{"multiColorPrint": map[string]any{"gcode": "/mnt/other/a.gcode"}})
	send("get", map[string]any{"getToken": 1, "reqProbedMatrix": 1})
	send("get", map[string]any{"materialBinStatus": 1})
	var reply map[string]any
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if err := c.ReadJSON(&reply); err != nil {
			t.Fatal(err)
		}
		if _, ok := reply["materialBinStatus"]; ok {
			break
		}
		if tok, ok := reply["videoToken"]; ok && tok != "" {
			t.Fatal("a real video token was served")
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.Join(b.scripts, "|") != "M106 P1 S255|M107 P2|M140 S70|M220 S125" {
		t.Errorf("scripts %v", b.scripts)
	}
	if strings.Join(b.cfsActions, "|") != "load 1D|unload 1D|refresh 1C" {
		t.Errorf("cfsActions %v", b.cfsActions)
	}
	if strings.Join(b.lights, ",") != "0.00/-1ns,0.50/300ms" {
		t.Errorf("lights %v", b.lights)
	}
	if strings.Join(b.materials, "|") != "1C 006001 #0ffffff|1B PLA #0112233" {
		t.Errorf("materials %v", b.materials)
	}
	if len(b.confirms) != 1 || b.confirms[0] != "cancel" {
		t.Errorf("confirms %v", b.confirms)
	}
	// legs.gcode starts with the colorMatch map (tool 0 to bay D), cube.gcode with none, the
	// blocked one is attempted (and refused by the backend); nothing outside the folder is.
	if strings.Join(b.starts, "|") != "legs.gcode map[T0:T1D]|cube.gcode map[]|blocked.gcode map[]" {
		t.Errorf("starts %v", b.starts)
	}
}

func TestPrintStartOff(t *testing.T) {
	s, b, dir := newServer(t)
	s.cfg.AllowPrintStart = false
	c := &client{from: "test"}
	if err := s.set(context.Background(), c, "opGcodeFile", json.RawMessage(`"printprt:`+dir+`/cube.gcode"`)); err == nil {
		t.Fatal("print start accepted with allow_print_start off")
	}
	if len(b.starts) != 0 {
		t.Fatalf("starts %v", b.starts)
	}
}

func TestParseColorMatch(t *testing.T) {
	gcodes := "/mnt/UDISK/printer_data/gcodes"
	name, slots, err := parseColorMatch(gcodes, json.RawMessage(`{"path":"/mnt/UDISK/printer_data/gcodes/two.gcode",
		"list":[{"id":"T1A","type":"PETG","color":"#1b04ae","boxId":1,"materialId":2},{"id":"T1B","boxId":2,"materialId":0},{"id":"T2A","boxId":1,"materialId":3}]}`))
	if err != nil || name != "two.gcode" || fmt.Sprint(slots) != "map[T0:T1C T1:T2A T4:T1D]" {
		t.Fatalf("%s %v %v", name, slots, err)
	}
	for _, bad := range []string{
		`{"path":"/mnt/UDISK/printer_data/gcodes/a.gcode","list":[{"id":"T5A","boxId":1,"materialId":0}]}`,
		`{"path":"/mnt/UDISK/printer_data/gcodes/a.gcode","list":[{"id":"T1A","boxId":0,"materialId":0}]}`,
		`{"path":"/mnt/UDISK/printer_data/gcodes/a.gcode","list":[{"id":"T1A","boxId":1,"materialId":4}]}`,
		`{"path":"/etc/a.gcode","list":[]}`,
		`{"path":"/mnt/UDISK/printer_data/gcodes/sub/a.gcode","list":[]}`,
		`[]`,
	} {
		if _, _, err := parseColorMatch(gcodes, json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if n, ok := gcodeName(gcodes, "plain.gcode"); !ok || n != "plain.gcode" {
		t.Errorf("bare name: %q %v", n, ok)
	}
	if _, ok := gcodeName(gcodes, gcodes); ok {
		t.Error("the folder itself was accepted")
	}
}

func TestFilesNewestFirst(t *testing.T) {
	s, b, dir := newServer(t)
	b.files = `[{"path":"old.gcode","modified":1700000000,"size":10},{"path":"new.gcode","modified":1700009999,"size":20},{"path":"mid.gcode","modified":1700005000,"size":30}]`
	list := s.files(context.Background())["retGcodeFileInfo2"].([]map[string]any)
	if len(list) != 3 || list[0]["name"] != "new.gcode" || list[1]["name"] != "mid.gcode" || list[2]["name"] != "old.gcode" {
		t.Fatalf("%v", list)
	}
	if list[0]["path"] != filepath.Join(dir, "new.gcode") || list[0]["file_size"] != int64(20) {
		t.Fatalf("%v", list[0])
	}
}

// TestStateModelVersion: every state frame carries modelVersion in the stock shape, even
// before the real value is set.
func TestStateModelVersion(t *testing.T) {
	s, _, _ := newServer(t)
	if got := s.state()["modelVersion"]; got != EmptyModelVersion {
		t.Fatalf("default %v", got)
	}
	s.SetModelVersion("")
	s.SetModelVersion("printer hw ver:A;printer sw ver:1;DWIN hw ver:A;DWIN sw ver:1.1.7.0;")
	ts := httptest.NewServer(s.WSHandler())
	defer ts.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var first map[string]any
	c.ReadJSON(&first)
	mv, _ := first["modelVersion"].(string)
	if !strings.HasSuffix(mv, "DWIN sw ver:1.1.7.0;") || strings.Count(mv, ":") != 4 {
		t.Fatalf("first frame modelVersion %q", mv)
	}
}

// TestUploadAnnounce: an upload pushes the new file list to connected clients, with the
// uploaded file first, once Moonraker lists it; a list that never shows it is still pushed
// when the wait runs out.
func TestUploadAnnounce(t *testing.T) {
	const wait = 300 * time.Millisecond
	for _, tc := range []struct {
		name, files, wantFirst string
	}{
		{"listed", `[{"path":"old.gcode","modified":1700000000,"size":10},{"path":"cube.gcode","modified":1700009999,"size":4}]`, "cube.gcode"},
		{"stale", `[{"path":"old.gcode","modified":1700000000,"size":10}]`, "old.gcode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, b, _ := newServer(t)
			s.announceWait = wait
			b.files = tc.files
			ws := httptest.NewServer(s.WSHandler())
			defer ws.Close()
			hs := httptest.NewServer(s.Handler())
			defer hs.Close()
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ws.URL, "http")+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var first, count map[string]any
			c.ReadJSON(&first)
			c.ReadJSON(&count)
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("file", "cube.gcode")
			fw.Write([]byte("G28\n"))
			mw.Close()
			start := time.Now()
			r, err := http.Post(hs.URL+"/upload", mw.FormDataContentType(), &body)
			if err != nil || r.StatusCode != 200 {
				t.Fatalf("upload %v %v", err, r)
			}
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			var m map[string]any
			if err := c.ReadJSON(&m); err != nil {
				t.Fatal(err)
			}
			list, _ := m["retGcodeFileInfo2"].([]any)
			if len(list) == 0 {
				t.Fatalf("no file list pushed: %v", m)
			}
			if got := list[0].(map[string]any)["name"]; got != tc.wantFirst {
				t.Fatalf("first file %v, want %s", got, tc.wantFirst)
			}
			if took := time.Since(start); tc.name == "listed" && took > 200*time.Millisecond {
				t.Fatalf("listed file took %v to announce", took)
			} else if tc.name == "stale" && took < wait {
				t.Fatalf("stale list announced after only %v", took)
			}
		})
	}
}

func TestKeepAlive(t *testing.T) {
	old := keepAlive
	keepAlive = 50 * time.Millisecond
	defer func() { keepAlive = old }()
	s, _, _ := newServer(t)
	ts := httptest.NewServer(s.WSHandler())
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.pushLoop(ctx)
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// The snapshot never changes, so after the state and connectionCount frames only the
	// keepalive can arrive, and it has to arrive well inside Creality Print's 20 s read timeout.
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var frames int
	for {
		var m map[string]any
		if err := c.ReadJSON(&m); err != nil {
			t.Fatalf("after %d frames: %v", frames, err)
		}
		frames++
		if _, ok := m["connectionCount"]; ok || m["model"] != nil {
			continue
		}
		if m["nozzleTemp"] != "219.500000" || m["bedTemp0"] != "60.000000" || len(m) != 3 {
			t.Fatalf("keepalive frame %v", m)
		}
		return
	}
}

func TestBoxsInfo(t *testing.T) {
	bi := BoxsInfo((&backend{}).Snapshot())
	b, _ := json.Marshal(bi)
	js := string(b)
	if n := len(bi["materialBoxs"].([]map[string]any)); n != 1 || strings.Contains(js, "CFS2") {
		t.Fatalf("disconnected unit 2 listed: %s", js)
	}
	if strings.Contains(js, "SECRET") {
		t.Fatal("serial leaked")
	}
	for _, w := range []string{`"colorMatch":[{"boxId":1,"id":"T1A","materialId":2}]`, `"rfid":"06001"`, `"color":"#000ff00"`,
		`"same_material":[["006001","000ff00",[{"boxId":1,"materialId":2}],"PETG"]]`, `"enable":1`} {
		if !strings.Contains(js, w) {
			t.Errorf("missing %s in %s", w, js)
		}
	}
}
