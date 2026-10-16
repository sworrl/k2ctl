// Package devsock is the optional Creality "device socket" compat server (network-cloud.md
// sections 4 and 5), so Creality Print keeps working on the LAN. It serves state, a few safe
// read keys and a small safe set of controls. It refuses everything dangerous the stock
// server accepted (arbitrary gcode, printer.cfg writes, restarts, resets, upgrades) and never
// serves key or cert files. Off by default.
package devsock

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
	"github.com/sworrl/k2ctl/os/core/internal/sysinfo"
)

// Backend is what the server needs from k2core.
type Backend interface {
	Snapshot() printer.Snapshot
	Script(ctx context.Context, gcode string) error
	// Moonraker calls a Moonraker method (history, files, print control).
	Moonraker(ctx context.Context, method string, params any, out any) error
	// Confirm queues an action for confirmation on the screen, or runs it when confirms are off.
	Confirm(action, from string, run func(ctx context.Context) error) error
	// ModifyMaterial sets a slot's material (6-digit code or type name) and colour, then
	// refreshes the slot. box 0 is the external rack. Refused while printing.
	ModifyMaterial(ctx context.Context, box int, slot byte, material, color string) error
	// Light fades the chamber light to level 0..1; ramp < 0 means the default.
	Light(level float64, ramp time.Duration)
}

type Server struct {
	cfg      config.DevSockConfig
	print    config.PrintConfig
	gcodes   string
	b        Backend
	log      *log.Logger
	identity func() (sn, mac string)

	mu      sync.Mutex
	clients map[*client]bool
	up      websocket.Upgrader
	servers []*http.Server
}

type client struct {
	conn *websocket.Conn
	from string
	wmu  sync.Mutex
	last map[string]any
}

func New(cfg *config.Config, b Backend, l *log.Logger) *Server {
	s := &Server{
		cfg: cfg.DevSock, print: cfg.Print, gcodes: cfg.Paths.Gcodes, b: b, log: l,
		clients:  map[*client]bool{},
		identity: func() (string, string) { return "", "" },
	}
	s.up = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return s
}

// SetIdentity sets how /info gets the serial and MAC when expose_identity is on.
func (s *Server) SetIdentity(f func() (string, string)) { s.identity = f }

// Handler is the HTTP handler for the port-80 side (WebSocket on any path too).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/info", s.handleInfo)
	mux.HandleFunc("/upload", s.handleUpload)
	mux.HandleFunc("/upload/", s.handleUpload)
	mux.HandleFunc("/downloads/gcode/", s.handleGcode)
	return s.lanOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			s.serveWS(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// WSHandler accepts a WebSocket on any path (port 9999 side).
func (s *Server) WSHandler() http.Handler {
	return s.lanOnly(http.HandlerFunc(s.serveWS))
}

// Start listens on both ports and pushes state every second until ctx ends.
func (s *Server) Start(ctx context.Context) error {
	for _, l := range []struct {
		port int
		h    http.Handler
	}{{s.cfg.WSPort, s.WSHandler()}, {s.cfg.HTTPPort, s.Handler()}} {
		if l.port <= 0 {
			continue
		}
		addr := net.JoinHostPort(s.cfg.Bind, strconv.Itoa(l.port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("devsock listen %s: %w", addr, err)
		}
		srv := &http.Server{Handler: l.h, ReadHeaderTimeout: 10 * time.Second}
		s.servers = append(s.servers, srv)
		go srv.Serve(ln)
		s.log.Printf("devsock: listening on %s", addr)
	}
	go func() {
		<-ctx.Done()
		for _, srv := range s.servers {
			srv.Close()
		}
	}()
	go s.pushLoop(ctx)
	return nil
}

// AllowedRemote reports a loopback, private or link-local address.
func AllowedRemote(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func (s *Server) lanOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.LANOnly && !AllowedRemote(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	sn, mac := "000000000000", "000000000000"
	if s.cfg.ExposeIdentity {
		if a, b := s.identity(); a != "" {
			sn, mac = a, b
		}
	}
	writeJSON(w, map[string]any{"mac": mac, "model": "F021", "sn": sn, "version": "1.0.0",
		"videoPort": 8000, "wssPort": s.cfg.WSPort})
}

// SafeName accepts a bare gcode file name.
func SafeName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "/\\\x00'\"\n\r") {
		return "", false
	}
	low := strings.ToLower(name)
	if !strings.HasSuffix(low, ".gcode") && !strings.HasSuffix(low, ".gco") && !strings.HasSuffix(low, ".g") {
		return "", false
	}
	return name, true
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.cfg.AllowUpload {
		http.NotFound(w, r)
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "multipart body required", http.StatusBadRequest)
		return
	}
	urlName := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/upload"), "/")
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			http.Error(w, "no file part", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if part.FileName() == "" {
			continue
		}
		name := part.FileName()
		if urlName != "" {
			name = urlName
		}
		safe, ok := SafeName(name)
		if !ok {
			http.Error(w, "bad file name", http.StatusBadRequest)
			return
		}
		tmp := filepath.Join(s.gcodes, fmt.Sprintf("%s.tmp%d", safe, rand.Int63()))
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			http.Error(w, "write failed", http.StatusInternalServerError)
			return
		}
		n, cerr := io.Copy(f, part)
		if err := f.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			os.Remove(tmp)
			http.Error(w, "write failed", http.StatusInternalServerError)
			return
		}
		if err := os.Rename(tmp, filepath.Join(s.gcodes, safe)); err != nil {
			os.Remove(tmp)
			http.Error(w, "write failed", http.StatusInternalServerError)
			return
		}
		s.log.Printf("devsock: upload %s (%d bytes) from %s", safe, n, r.RemoteAddr)
		writeJSON(w, map[string]any{"code": 0, "message": "OK", "name": safe, "size": n})
		return
	}
}

func (s *Server) handleGcode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	name, ok := SafeName(strings.TrimPrefix(r.URL.Path, "/downloads/gcode/"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.gcodes, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, f)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{conn: conn, from: r.RemoteAddr}
	conn.SetReadLimit(1 << 20)
	s.log.Printf("devsock: open %s", c.from)
	state := BuildState(s.b.Snapshot(), s.print)
	c.last = state
	c.send(state)
	s.mu.Lock()
	s.clients[c] = true
	s.mu.Unlock()
	s.broadcastCount()
	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		s.mu.Unlock()
		conn.Close()
		s.broadcastCount()
		s.log.Printf("devsock: close %s", c.from)
	}()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.handleMessage(r.Context(), c, data)
	}
}

func (c *client) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	c.conn.WriteMessage(websocket.TextMessage, b)
}

func (s *Server) broadcast(v any) {
	s.mu.Lock()
	cs := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		cs = append(cs, c)
	}
	s.mu.Unlock()
	for _, c := range cs {
		c.send(v)
	}
}

// parseModifyMaterial reads the appendix A shape: {"boxId":1,"boxType":0,"id":0,"rfid":"06001",
// "type":"PETG","color":"#0ffffff",...}. id 0..3 is slot A..D; boxType 1 (or boxId 0) is the
// external rack. The material is the box code ("0" + rfid) when rfid is a Creality id, else the
// type name. vendor, name, temperatures and pressure have no documented gcode and are ignored.
func parseModifyMaterial(raw json.RawMessage) (int, byte, string, string, error) {
	var m struct {
		BoxID   *int   `json:"boxId"`
		BoxType int    `json:"boxType"`
		ID      *int   `json:"id"`
		RFID    string `json:"rfid"`
		Type    string `json:"type"`
		Color   string `json:"color"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0, 0, "", "", fmt.Errorf("modifyMaterial: %v", err)
	}
	if m.BoxID == nil {
		return 0, 0, "", "", fmt.Errorf("modifyMaterial: boxId missing")
	}
	box := *m.BoxID
	if m.BoxType == 1 {
		box = 0
	}
	var slot byte
	if box > 0 {
		if m.ID == nil || *m.ID < 0 || *m.ID > 3 {
			return 0, 0, "", "", fmt.Errorf("modifyMaterial: id must be 0..3")
		}
		slot = "ABCD"[*m.ID]
	}
	rfid := strings.TrimSpace(m.RFID)
	material := strings.TrimSpace(m.Type)
	switch {
	case len(rfid) == 5 && isDigits(rfid):
		material = "0" + rfid
	case len(rfid) == 6 && isDigits(rfid):
		material = rfid
	}
	if material == "" && strings.TrimSpace(m.Color) == "" {
		return 0, 0, "", "", fmt.Errorf("modifyMaterial: clearing a bay is not supported")
	}
	return box, slot, material, strings.TrimSpace(m.Color), nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func (s *Server) broadcastCount() {
	s.mu.Lock()
	n := len(s.clients)
	cs := make([]*client, 0, n)
	for c := range s.clients {
		cs = append(cs, c)
	}
	s.mu.Unlock()
	for _, c := range cs {
		c.send(map[string]any{"connectionCount": n})
	}
}

// pushLoop sends changed keys to every client once a second.
func (s *Server) pushLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		cs := make([]*client, 0, len(s.clients))
		for c := range s.clients {
			cs = append(cs, c)
		}
		s.mu.Unlock()
		if len(cs) == 0 {
			continue
		}
		state := BuildState(s.b.Snapshot(), s.print)
		for _, c := range cs {
			diff := Diff(c.last, state)
			if len(diff) > 0 {
				c.last = state
				c.send(diff)
			}
		}
	}
}

// Diff returns keys of cur whose JSON form differs from prev.
func Diff(prev, cur map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cur {
		a, _ := json.Marshal(prev[k])
		b, _ := json.Marshal(v)
		if string(a) != string(b) {
			out[k] = v
		}
	}
	return out
}

func temp6(f float64) string { return strconv.FormatFloat(f, 'f', 6, 64) }

// DeviceState maps print_stats.state to the device socket "state" number. Observed on the
// stock socket: 0 standby, 1 printing, 5 after a finished job (network-cloud.md appendix A).
// Paused was not observed; 2 is master-server's paused code.
func DeviceState(ps string) int {
	switch ps {
	case "printing":
		return 1
	case "paused":
		return 2
	case "complete", "cancelled", "error":
		return 5
	}
	return 0
}

// Fans: socket on/off key, percent field, M106 index and Klipper pin (appendix A).
var fans = []struct {
	key, pct string
	index    int
	pin      string
}{
	{"fan", "modelFanPct", 0, "output_pin fan0"},
	{"fanCase", "caseFanPct", 1, "output_pin fan1"},
	{"fanAuxiliary", "auxiliaryFanPct", 2, "output_pin fan2"},
}

// BuildState builds the device-socket state object from the Klipper snapshot. Only keys
// k2core can fill truthfully are included.
func BuildState(sn printer.Snapshot, pc config.PrintConfig) map[string]any {
	host, _ := os.Hostname()
	ps := sn.PrintState()
	progress := sn.Num("virtual_sdcard", "progress")
	elapsed := sn.Num("print_stats", "print_duration")
	left := 0.0
	if progress > 0.01 && ps == "printing" {
		left = elapsed/progress - elapsed
	}
	pos := sn.Get("toolhead", "position")
	posStr := ""
	if arr, ok := pos.([]any); ok && len(arr) >= 3 {
		x, _ := printer.AsFloat(arr[0])
		y, _ := printer.AsFloat(arr[1])
		z, _ := printer.AsFloat(arr[2])
		posStr = fmt.Sprintf("X:%.2f Y:%.2f Z:%.2f", x, y, z)
	}
	layer, total := 0, 10000
	if info, ok := sn.Get("print_stats", "info").(map[string]any); ok {
		if v, ok := printer.AsFloat(info["current_layer"]); ok {
			layer = int(v)
		}
		if v, ok := printer.AsFloat(info["total_layer"]); ok && v > 0 {
			total = int(v)
		}
	}
	light := 0
	if sn.Num("output_pin LED", "value") > 0 {
		light = 1
	}
	cfsConnect := 0
	if sn.Str("box", "state") == "connect" {
		cfsConnect = 1
	}
	chamber := sn.Num("temperature_sensor chamber_temp", "temperature")
	st := map[string]any{
		"state":            DeviceState(ps),
		"deviceState":      0,
		"printFileName":    sn.Filename(),
		"printProgress":    int(math.Round(progress * 100)),
		"printJobTime":     int(elapsed),
		"printLeftTime":    int(left),
		"layer":            layer,
		"TotalLayer":       total,
		"nozzleTemp":       temp6(sn.Num("extruder", "temperature")),
		"targetNozzleTemp": int(sn.Num("extruder", "target")),
		"maxNozzleTemp":    int(pc.MaxExtruderC),
		"bedTemp0":         temp6(sn.Num("heater_bed", "temperature")),
		"targetBedTemp0":   int(sn.Num("heater_bed", "target")),
		"maxBedTemp":       int(pc.MaxBedC),
		"boxTemp":          int(math.Round(chamber)),
		"targetBoxTemp":    int(sn.Num("heater_generic chamber_heater", "target")),
		"maxBoxTemp":       int(pc.MaxChamberC),
		"lightSw":          light,
		"curFeedratePct":   int(math.Round(nz(sn.Num("gcode_move", "speed_factor"), 1) * 100)),
		"curFlowratePct":   int(math.Round(nz(sn.Num("gcode_move", "extrude_factor"), 1) * 100)),
		"curPosition":      posStr,
		"cfsConnect":       cfsConnect,
		"model":            "F021",
		"hostname":         host,
		"webrtcSupport":    1,
		"err":              map[string]any{"errcode": 0, "key": 0, "value": ""},
	}
	// The pin value is the duty after the firmware fan curve, not the requested percent.
	for _, f := range fans {
		pct := int(math.Round(sn.Num(f.pin, "value") * 100))
		st[f.pct] = pct
		st[f.key] = 0
		if pct > 0 {
			st[f.key] = 1
		}
	}
	return st
}

func nz(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}

type request struct {
	Method string                     `json:"method"`
	Params map[string]json.RawMessage `json:"params"`
}

// Refused set keys are logged by name so attempts are visible.
var refusedSet = map[string]bool{
	"gcodeCmd": true, "setPrinterCfg": true, "restartKlipper": true, "restartFirmware": true,
	"resetSystem": true, "linuxUpgrade": true, "mcuUpgrade": true, "exportLog": true,
}

func (s *Server) handleMessage(ctx context.Context, c *client, data []byte) {
	var req request
	if err := json.Unmarshal(data, &req); err != nil {
		s.log.Printf("devsock: bad json from %s", c.from)
		return
	}
	for key, raw := range req.Params {
		switch req.Method {
		case "get":
			if reply := s.get(ctx, key); reply != nil {
				c.send(reply)
			}
		case "set":
			if err := s.set(ctx, c, key, raw); err != nil {
				s.log.Printf("devsock: set %s from %s refused: %v", key, c.from, err)
			}
		default:
			s.log.Printf("devsock: unknown method %q from %s", req.Method, c.from)
			return
		}
	}
}

func (s *Server) get(ctx context.Context, key string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sn := s.b.Snapshot()
	switch key {
	case "reqPrintObjects":
		cur := sn.Str("exclude_object", "current_object")
		ex, _ := json.Marshal(sn.Get("exclude_object", "excluded_objects"))
		objs, _ := json.Marshal(sn.Get("exclude_object", "objects"))
		return map[string]any{"current_object": cur, "excluded_objects": string(ex), "objects": string(objs)}
	case "diskTotalSize", "diskUsedSize":
		d := sysinfo.DiskUsage(s.gcodes)
		return map[string]any{"diskTotalSize": float64(d.TotalMB), "diskUsedSize": float64(d.TotalMB - d.FreeMB)}
	case "materialBinStatus":
		return map[string]any{"materialBinStatus": []any{}}
	case "boxConfig":
		refill, _ := printer.AsFloat(sn.Get("box", "auto_refill"))
		return map[string]any{"boxConfig": map[string]any{"autoRefill": int(refill), "cAutoFeed": 0, "cSelfTest": 0, "cAutoUpdateFilament": 0}}
	case "boxsInfo":
		return map[string]any{"boxsInfo": BoxsInfo(sn)}
	case "reqHistory":
		return s.history(ctx)
	case "reqGcodeFile":
		return s.files(ctx)
	}
	s.log.Printf("devsock: get %s not answered", key)
	return nil
}

func (s *Server) history(ctx context.Context) map[string]any {
	var res struct {
		Jobs []struct {
			JobID         string  `json:"job_id"`
			Filename      string  `json:"filename"`
			Status        string  `json:"status"`
			StartTime     float64 `json:"start_time"`
			PrintDuration float64 `json:"print_duration"`
			FilamentUsed  float64 `json:"filament_used"`
		} `json:"jobs"`
	}
	if err := s.b.Moonraker(ctx, "server.history.list", map[string]any{"limit": 50, "order": "desc"}, &res); err != nil {
		return nil
	}
	var totals struct {
		JobTotals struct {
			TotalJobs         float64 `json:"total_jobs"`
			TotalPrintTime    float64 `json:"total_print_time"`
			TotalFilamentUsed float64 `json:"total_filament_used"`
		} `json:"job_totals"`
	}
	s.b.Moonraker(ctx, "server.history.totals", nil, &totals)
	list := []map[string]any{}
	for i, j := range res.Jobs {
		finish := 0
		if j.Status == "completed" {
			finish = 1
		}
		list = append(list, map[string]any{
			"id": i + 1, "filename": j.Filename, "size": 0, "ctime": int64(j.StartTime),
			"starttime": int64(j.StartTime), "startway": 0, "usagetime": int64(j.PrintDuration),
			"usagematerial": j.FilamentUsed, "printfinish": finish, "thumbnail": "", "filemd5": "",
			"ismulticolor": 0, "iswaitbedsteady": 0,
			"dateTime": time.Unix(int64(j.StartTime), 0).Format("2006-01-02 15:04:05"),
		})
	}
	return map[string]any{"totalJob": int(totals.JobTotals.TotalJobs), "totalUsageTime": int64(totals.JobTotals.TotalPrintTime),
		"totalUsageMaterial": totals.JobTotals.TotalFilamentUsed, "historyList": list}
}

func (s *Server) files(ctx context.Context) map[string]any {
	var res []struct {
		Path     string  `json:"path"`
		Modified float64 `json:"modified"`
		Size     int64   `json:"size"`
	}
	if err := s.b.Moonraker(ctx, "server.files.list", map[string]any{"root": "gcodes"}, &res); err != nil {
		return nil
	}
	list := []map[string]any{}
	for _, f := range res {
		list = append(list, map[string]any{
			"name": filepath.Base(f.Path), "path": filepath.Join(s.gcodes, f.Path), "type": 1,
			"file_size": f.Size, "create_time": int64(f.Modified),
		})
	}
	return map[string]any{"retGcodeFileInfo2": list}
}

// lightValue reads lightSw: 0 or 1 as stock sends it (fade with the default ramp), or the
// k2core extension {"on":1,"level":0.5,"ramp_ms":800}.
func lightValue(raw json.RawMessage) (float64, time.Duration, error) {
	if v, err := intValue(raw); err == nil {
		if v > 0 {
			return 1, -1, nil
		}
		return 0, -1, nil
	}
	var o struct {
		On     *float64 `json:"on"`
		Level  *float64 `json:"level"`
		RampMS *float64 `json:"ramp_ms"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return 0, 0, fmt.Errorf("lightSw %s not understood", string(raw))
	}
	level := 1.0
	if o.Level != nil {
		if *o.Level < 0 || *o.Level > 1 {
			return 0, 0, fmt.Errorf("level must be 0..1")
		}
		level = *o.Level
	}
	if o.On != nil && *o.On == 0 {
		level = 0
	}
	ramp := time.Duration(-1)
	if o.RampMS != nil {
		if *o.RampMS < 0 || *o.RampMS > 10000 {
			return 0, 0, fmt.Errorf("ramp_ms must be 0..10000")
		}
		ramp = time.Duration(*o.RampMS) * time.Millisecond
	}
	return level, ramp, nil
}

// intValue reads 5, "5" or {"value": 5}-less forms. Objects are refused.
func intValue(raw json.RawMessage) (int, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	f, ok := printer.AsFloat(v)
	if !ok {
		return 0, fmt.Errorf("value %s is not a number", string(raw))
	}
	if f != math.Trunc(f) || f < 0 || f > 10000 {
		return 0, fmt.Errorf("value %v out of range", f)
	}
	return int(f), nil
}

func (s *Server) set(ctx context.Context, c *client, key string, raw json.RawMessage) error {
	if refusedSet[key] {
		return fmt.Errorf("never allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	from := "devsock " + c.from
	switch key {
	case "lightSw":
		level, ramp, err := lightValue(raw)
		if err != nil {
			return err
		}
		s.b.Light(level, ramp)
		return nil
	case "fan", "fanCase", "fanAuxiliary":
		v, err := intValue(raw)
		if err != nil {
			return err
		}
		for _, f := range fans {
			if f.key != key {
				continue
			}
			// On means 100 %, as the stock socket does. M106/M107 are stock macros that
			// take P<index>.
			if v > 0 {
				return s.b.Script(ctx, fmt.Sprintf("M106 P%d S255", f.index))
			}
			return s.b.Script(ctx, fmt.Sprintf("M107 P%d", f.index))
		}
	case "modelFanPct", "caseFanPct", "auxiliaryFanPct":
		return fmt.Errorf("the stock socket ignores percent sets; use gcode M106 P<n> S<0..255>")
	case "nozzleTempControl", "bedTempControl", "boxTempControl":
		v, err := intValue(raw)
		if err != nil {
			return err
		}
		cmd, limit := "M104", s.print.MaxExtruderC
		if key == "bedTempControl" {
			cmd, limit = "M140", s.print.MaxBedC
		} else if key == "boxTempControl" {
			cmd, limit = "M141", s.print.MaxChamberC
		}
		if float64(v) > limit {
			return fmt.Errorf("%d C is above the %.0f C limit", v, limit)
		}
		return s.b.Script(ctx, fmt.Sprintf("%s S%d", cmd, v))
	case "modifyMaterial":
		box, slot, material, color, err := parseModifyMaterial(raw)
		if err != nil {
			return err
		}
		if err := s.b.ModifyMaterial(ctx, box, slot, material, color); err != nil {
			return err
		}
		// Let the box status catch up, then push the new boxsInfo to everyone.
		go func() {
			time.Sleep(time.Second)
			s.broadcast(map[string]any{"boxsInfo": BoxsInfo(s.b.Snapshot())})
		}()
		return nil
	case "pause":
		v, err := intValue(raw)
		if err != nil {
			return err
		}
		if v == 1 {
			return s.b.Confirm("pause", from, func(ctx context.Context) error {
				return s.b.Moonraker(ctx, "printer.print.pause", nil, nil)
			})
		}
		return s.b.Confirm("resume", from, func(ctx context.Context) error {
			return s.b.Moonraker(ctx, "printer.print.resume", nil, nil)
		})
	case "stop":
		v, err := intValue(raw)
		if err != nil {
			return err
		}
		if v != 1 {
			return fmt.Errorf("stop value %d not understood", v)
		}
		return s.b.Confirm("cancel", from, func(ctx context.Context) error {
			return s.b.Moonraker(ctx, "printer.print.cancel", nil, nil)
		})
	}
	return fmt.Errorf("not in the safe set")
}
