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
	mu        sync.Mutex
	scripts   []string
	confirms  []string
	calls     []string
	lights    []string
	materials []string
}

func (b *backend) ModifyMaterial(ctx context.Context, box int, slot byte, material, color string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.materials = append(b.materials, fmt.Sprintf("%d%c %s %s", box, slot, material, color))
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
		"virtual_sdcard": {"progress": 0.5},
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
	b.mu.Unlock()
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
	if st["modelFanPct"] != 50 || st["fan"] != 1 || st["fanCase"] != 0 || DeviceState("complete") != 5 {
		t.Fatalf("fans/state: %v", st)
	}
	if st["state"] != 1 || st["printProgress"] != 50 || st["nozzleTemp"] != "219.500000" || st["lightSw"] != 1 || st["printLeftTime"] != 100 {
		t.Fatalf("%v", st)
	}
	d := Diff(st, map[string]any{"state": 1, "printProgress": 51})
	if len(d) != 1 || d["printProgress"] != 51 {
		t.Fatalf("diff %v", d)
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
	s, b, _ := newServer(t)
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
	send("set", map[string]any{"bedTempControl": 70})
	send("set", map[string]any{"stop": 1})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "boxType": 0, "id": 2, "rfid": "06001",
		"type": "PETG", "vendor": "x", "name": "y", "color": "#0ffffff", "minTemp": 230.00000001, "maxTemp": 250.00000001, "pressure": 0.04}})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "boxType": 0, "id": 1, "rfid": "0", "type": "PLA", "color": "#0112233"}})
	send("set", map[string]any{"modifyMaterial": map[string]any{"boxId": 1, "id": 7, "type": "PLA"}})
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
		if _, ok := reply["videoToken"]; ok {
			t.Fatal("token served")
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.Join(b.scripts, "|") != "M106 P1 S255|M107 P2|M140 S70" {
		t.Errorf("scripts %v", b.scripts)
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
