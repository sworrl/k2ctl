// Package devsock is the optional Creality "device socket" compat server (network-cloud.md
// sections 4 and 5), so Creality Print keeps working on the LAN. It serves state, a few safe
// read keys and a small safe set of controls. It refuses everything dangerous the stock
// server accepted (arbitrary gcode, printer.cfg writes, restarts, resets, upgrades) and never
// serves key or cert files. Off by default.
package devsock

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"sort"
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
	// CFSAction runs a safe CFS or rack operation ("load", "unload", "refresh").
	CFSAction(ctx context.Context, box int, slot byte, action string) error
	// Light fades the chamber light to level 0..1; ramp < 0 means the default.
	Light(level float64, ramp time.Duration)
	// StartPrint runs k2core's own print start (every check, the CFS slot map, the prep) for a
	// file in the gcodes folder. A refused or blocked start comes back as an error naming why.
	StartPrint(ctx context.Context, filename string, slotMap map[string]string, from string) error
}

// keepAlive is the longest a client goes without a frame. Creality Print's device page drops
// and reopens its socket after 20 s of silence (the stock server pushes bedTemp1 and
// printLeftTime continuously while idle), so a quiet printer gets a small frame this often.
var keepAlive = 8 * time.Second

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

	// match holds the colorMatch Creality Print sends for a file just before it starts it,
	// keyed by the file name in the gcodes folder.
	matchMu sync.Mutex
	match   map[string]colorMatch

	// announceWait bounds how long announceUpload waits for Moonraker to list a new file.
	announceWait time.Duration

	// modelVersion is the stock "printer hw ver:...;...;DWIN sw ver:<version>;" string sent
	// in every state frame. Creality Print's send dialog reads the text after its last ":"
	// right before it sends the print command, and throws when the key is missing, which
	// leaves the dialog on "Prepare to jump to details" with no print started.
	modelVersion string
	// eta keeps printLeftTime counting down between the slicer's progress updates.
	eta Countdown
}

// colorMatch is one file's tool-to-bay choice from Creality Print, as a k2core slot map.
type colorMatch struct {
	slots map[string]string
	at    time.Time
}

type client struct {
	conn     *websocket.Conn
	from     string
	wmu      sync.Mutex
	lastSend time.Time
	last     map[string]any
}

func New(cfg *config.Config, b Backend, l *log.Logger) *Server {
	s := &Server{
		cfg: cfg.DevSock, print: cfg.Print, gcodes: cfg.Paths.Gcodes, b: b, log: l,
		clients:  map[*client]bool{},
		match:    map[string]colorMatch{},
		identity: func() (string, string) { return "", "" },

		announceWait: 8 * time.Second,
		modelVersion: EmptyModelVersion,
	}
	s.up = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return s
}

// SetIdentity sets how /info gets the serial and MAC when expose_identity is on.
func (s *Server) SetIdentity(f func() (string, string)) { s.identity = f }

// EmptyModelVersion is the stock shape with every field empty: still a string, so the app
// never trips over a missing key.
const EmptyModelVersion = "printer hw ver:;printer sw ver:;DWIN hw ver:;DWIN sw ver:;"

// SetModelVersion sets the modelVersion string (sysinfo.Manager.ModelVersion). Call before
// Start; an empty value keeps EmptyModelVersion.
func (s *Server) SetModelVersion(v string) {
	if v != "" {
		s.modelVersion = v
	}
}

// state is BuildState plus the per-server keys (modelVersion, boxsInfo).
func (s *Server) state() map[string]any {
	sn := s.b.Snapshot()
	st := buildState(sn, s.print, &s.eta)
	st["modelVersion"] = s.modelVersion
	st["boxsInfo"] = BoxsInfo(sn)
	return st
}

// Handler is the HTTP handler for the port-80 side (WebSocket on any path too).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/info", s.handleInfo)
	mux.HandleFunc("/upload", s.handleUpload)
	mux.HandleFunc("/upload/", s.handleUpload)
	mux.HandleFunc("/downloads/gcode/", s.handleGcode)
	mux.HandleFunc("/downloads/humbnail/", s.handleImage)
	mux.HandleFunc("/downloads/original/", s.handleImage)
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
		go s.announceUpload(safe)
		return
	}
}

// announceUpload pushes a fresh retGcodeFileInfo2 to every client once Moonraker lists the
// uploaded file, as the stock socket does after an upload. Creality Print's native side asks
// its device page whether the new file is the newest entry with the uploaded size
// (check_upload_file_ready) before it goes on to the print command. The page only has the
// list it last asked for, so without this push it answers "not yet" until its next reconnect
// and the send dialog sits on "will jump to the device page" with no print started.
func (s *Server) announceUpload(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.announceWait)
	defer cancel()
	var last map[string]any
	for {
		if l := s.files(ctx); l != nil {
			last = l
			if firstFile(l) == name {
				break
			}
		}
		select {
		case <-ctx.Done():
			if last != nil {
				s.broadcast(last)
			}
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	s.broadcast(last)
}

// firstFile is the name at entry 0 of a files() answer, or "".
func firstFile(l map[string]any) string {
	list, _ := l["retGcodeFileInfo2"].([]map[string]any)
	if len(list) == 0 {
		return ""
	}
	n, _ := list[0]["name"].(string)
	return n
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

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	sub := "humbnail"
	name := strings.TrimPrefix(r.URL.Path, "/downloads/humbnail/")
	if strings.HasPrefix(r.URL.Path, "/downloads/original/") {
		sub = "original"
		name = strings.TrimPrefix(r.URL.Path, "/downloads/original/")
	}
	name = strings.TrimSpace(name)
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "/\\\x00'\"\n\r") || !strings.HasSuffix(strings.ToLower(name), ".png") {
		http.NotFound(w, r)
		return
	}
	base := name[:len(name)-4]
	if base == "current_print_image" {
		if fn := s.b.Snapshot().Filename(); fn != "" {
			base = strings.TrimSuffix(filepath.Base(fn), filepath.Ext(fn))
		} else if ents, err := os.ReadDir(s.gcodes); err == nil {
			var newest string
			var newestMod time.Time
			for _, e := range ents {
				if e.IsDir() {
					continue
				}
				if _, ok := SafeName(e.Name()); !ok {
					continue
				}
				if fi, err := e.Info(); err == nil && fi.ModTime().After(newestMod) {
					newestMod = fi.ModTime()
					newest = e.Name()
				}
			}
			if newest != "" {
				base = strings.TrimSuffix(newest, filepath.Ext(newest))
			}
		}
	} else {
		for _, dir := range []string{
			filepath.Join("/mnt/UDISK/creality/local_gcode", sub),
			"/mnt/UDISK/creality/local_gcode/humbnail",
			"/mnt/UDISK/creality/local_gcode/original",
		} {
			if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil && len(b) > 0 {
				w.Header().Set("Content-Type", "image/png")
				w.Write(b)
				return
			}
		}
	}
	for _, ext := range []string{".gcode", ".gco", ".g"} {
		if png := extractGcodePNG(filepath.Join(s.gcodes, base+ext)); len(png) > 0 {
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
			return
		}
	}
	http.NotFound(w, r)
}

func extractGcodePNG(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 256*1024)
	n, _ := f.Read(buf)
	if n <= 0 {
		return nil
	}
	lines := strings.Split(string(buf[:n]), "\n")
	var best []byte
	var cur bytes.Buffer
	inThumb := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "; thumbnail begin") {
			cur.Reset()
			inThumb = true
			continue
		}
		if strings.HasPrefix(line, "; thumbnail end") {
			if inThumb {
				if dec, err := base64.StdEncoding.DecodeString(cur.String()); err == nil && len(dec) > len(best) {
					best = dec
				}
			}
			inThumb = false
			continue
		}
		if inThumb && strings.HasPrefix(line, ";") {
			cur.WriteString(strings.TrimSpace(line[1:]))
		}
	}
	return best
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
	state := s.state()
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
	c.lastSend = time.Now()
}

// sinceSend is how long ago the client last got a frame.
func (c *client) sinceSend() time.Duration {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return time.Since(c.lastSend)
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

// pushLoop sends changed keys to every client once a second, and a small frame to any client
// that has heard nothing for keepAlive.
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
		state := s.state()
		for _, c := range cs {
			diff := Diff(c.last, state)
			if len(diff) > 0 {
				c.last = state
				c.send(diff)
				continue
			}
			if c.sinceSend() >= keepAlive {
				c.send(map[string]any{"nozzleTemp": state["nozzleTemp"], "bedTemp0": state["bedTemp0"],
					"printLeftTime": state["printLeftTime"]})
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

// DeviceState maps print_stats.state to the device socket "state" number, using Creality
// Print 7.3's own table (deviceMgr bundle, printerStatus): 0 idle, 1 printing, 2 complete,
// 3 failed, 4 aborted, 5 paused, 6 pausing, 7 stopping, 8 restoring. Creality Print only
// offers "send and print" for 0, 2, 3 and 4; 1 and 5 show the printer as busy. The earlier
// mapping (5 after a finished job, from network-cloud.md appendix A) made the app show
// "Printing Paused" after every completed print and refuse the next send.
func DeviceState(ps string) int {
	switch ps {
	case "printing":
		return 1
	case "paused":
		return 5
	case "complete":
		return 2
	case "error":
		return 3
	case "cancelled":
		return 4
	}
	return 0
}

// busy is Creality Print's deviceState: 1 while a job is printing or paused, else 0.
func busy(ps string) int {
	if ps == "printing" || ps == "paused" {
		return 1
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

// JobProgress is the slicer's progress (M73, display_status.progress while printing) when
// the file sends it, else the share of the file read. Bytes make a poor clock: the first
// layers of a solid part are slow and the start gcode waits minutes before the first move.
func JobProgress(sn printer.Snapshot) float64 {
	m73 := sn.Num("display_status", "progress")
	bytes := sn.Num("virtual_sdcard", "progress")
	// Creality Print 7.3's M73 is not to be trusted on its own: the tray of 2026-10-17 said
	// 45 % at 93 % of the file, 20 minutes from the end (its R value near the end claimed
	// 147 minutes). The slicer's number is used only while it agrees with the file position
	// within 20 points; otherwise the file position it is.
	if m73 > 0 && (bytes <= 0 || math.Abs(m73-bytes) <= 0.2) {
		return m73
	}
	return bytes
}

// SlicerEstimate is the file's own time estimate in seconds, which Creality's Klipper
// carries with the running print (virtual_sdcard.cur_print_data.metadata.estimated_time);
// 0 when it is not there.
func SlicerEstimate(sn printer.Snapshot) float64 {
	cur, _ := sn.Get("virtual_sdcard", "cur_print_data").(map[string]any)
	meta, _ := cur["metadata"].(map[string]any)
	est, _ := printer.AsFloat(meta["estimated_time"])
	return est
}

// TimeLeft is the seconds left in the job: the slicer's estimate scaled by its progress,
// blended towards the print's measured pace as it gets further along,
// (1-p)*((1-p)*estimate + elapsed). Without an estimate it is the pace alone once there is
// a percent to go on; 0 when nothing is known.
func TimeLeft(progress, elapsed, estimate float64) float64 {
	progress = math.Max(0, math.Min(1, progress))
	if estimate > 0 {
		if progress < 0.01 {
			return estimate
		}
		return (1 - progress) * ((1-progress)*estimate + elapsed)
	}
	if progress > 0.01 && elapsed > 60 {
		return elapsed/progress - elapsed
	}
	return 0
}

// Countdown turns TimeLeft into a clock. The blend is taken when the progress changes (the
// slicer's M73 comes every layer or so) and counts down with elapsed time in between;
// recomputed every second it would creep up by (1-p) a second while the progress stood still.
type Countdown struct {
	mu                sync.Mutex
	file              string
	progress          float64
	elapsedAt, leftAt float64
	set               bool
}

// Left is the seconds left now for this file at this progress and elapsed time.
func (c *Countdown) Left(file string, progress, elapsed, estimate float64) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.set || file != c.file || progress != c.progress || elapsed < c.elapsedAt {
		c.file, c.progress, c.elapsedAt, c.set = file, progress, elapsed, true
		c.leftAt = TimeLeft(progress, elapsed, estimate)
	}
	return math.Max(0, c.leftAt-(elapsed-c.elapsedAt))
}

// SelfTestStep maps a k2core prep stage to Creality Print 7.3's printerSelfTestStep code
// (2 Homing, 3 Nozzle Wiping, 5 Leveling, 7 Feed, 15 Print Plate Detection, 20 PA Calibration).
func SelfTestStep(stage string) int {
	switch stage {
	case "cfs_enable", "cfs_map", "load_slot":
		return 7
	case "platform_check":
		return 15
	case "nozzle_clean":
		return 3
	case "bed_mesh":
		return 5
	case "pressure_advance":
		return 20
	case "":
		return 0
	default:
		return 2
	}
}

// BuildState builds the device-socket state object from the Klipper snapshot. Only keys
// k2core can fill truthfully are included.
func BuildState(sn printer.Snapshot, pc config.PrintConfig) map[string]any {
	return buildState(sn, pc, nil)
}

func buildState(sn printer.Snapshot, pc config.PrintConfig, cd *Countdown) map[string]any {
	host, _ := os.Hostname()
	ps := sn.PrintState()
	filename := sn.Filename()
	progress := JobProgress(sn)
	elapsed := sn.Num("print_stats", "print_duration")
	left := 0.0
	selfTestStep := 0
	if prepRunning, _ := sn.Get("k2core_prep", "running").(bool); prepRunning && ps != "printing" && ps != "paused" {
		// While k2core runs pre-print prep (CFS slot load, homing, etc.) Klipper's print_stats
		// still holds the previous job's state ("cancelled" or "complete") and filename. Report
		// the new job as printing with its prep step so Creality Print does not show a stale
		// "Print Abort" for the previous file.
		ps = "printing"
		if fn := sn.Str("k2core_prep", "filename"); fn != "" {
			filename = fn
		}
		progress = 0
		elapsed = sn.Num("k2core_prep", "elapsed")
		selfTestStep = SelfTestStep(sn.Str("k2core_prep", "stage"))
	} else if ps == "printing" || ps == "paused" {
		if cd != nil {
			left = cd.Left(filename, progress, elapsed, SlicerEstimate(sn))
		} else {
			left = TimeLeft(progress, elapsed, SlicerEstimate(sn))
		}
	}
	pos := sn.Get("toolhead", "position")
	posStr := ""
	if arr, ok := pos.([]any); ok && len(arr) >= 3 {
		x, _ := printer.AsFloat(arr[0])
		y, _ := printer.AsFloat(arr[1])
		z, _ := printer.AsFloat(arr[2])
		posStr = fmt.Sprintf("X:%.2f Y:%.2f Z:%.2f", x, y, z)
	}
	layer, total := 0, 0
	if info, ok := sn.Get("print_stats", "info").(map[string]any); ok {
		if v, ok := printer.AsFloat(info["current_layer"]); ok && v > 0 {
			layer = int(v)
		}
		if v, ok := printer.AsFloat(info["total_layer"]); ok && v > 0 {
			total = int(v)
		}
	}
	if layer == 0 {
		if v := int(sn.Num("virtual_sdcard", "layer")); v > 0 {
			layer = v
		}
	}
	if total == 0 {
		if v := int(sn.Num("virtual_sdcard", "layer_count")); v > 0 {
			total = v
		} else if cur, ok := sn.Get("virtual_sdcard", "cur_print_data").(map[string]any); ok {
			if meta, ok := cur["metadata"].(map[string]any); ok {
				if v, ok := printer.AsFloat(meta["layer_count"]); ok && v > 0 {
					total = int(v)
				}
			}
		}
	}
	if selfTestStep > 0 {
		layer, total = 0, 0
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
	targetBox := int(sn.Num("heater_generic chamber_heater", "target"))
	if targetBox == 0 {
		targetBox = int(sn.Num("temperature_fan chamber_fan", "target"))
	}
	st := map[string]any{
		"state":            DeviceState(ps),
		"deviceState":      busy(ps),
		"selfTestStep":     selfTestStep,
		"printFileName":    filename,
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
		"targetBoxTemp":    targetBox,
		"maxBoxTemp":       int(pc.MaxChamberC),
		"lightSw":          light,
		"curFeedratePct":   int(math.Round(nz(sn.Num("gcode_move", "speed_factor"), 1) * 100)),
		"curFlowratePct":   int(math.Round(nz(sn.Num("gcode_move", "extrude_factor"), 1) * 100)),
		"curPosition":      posStr,
		"cfsConnect":       cfsConnect,
		"model":            "F021",
		"hostname":         host,
		"webrtcSupport":    1,
		"err":              buildErr(sn),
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

func buildErr(sn printer.Snapshot) map[string]any {
	if f, ok := sn["k2core_fault"]; ok {
		if code, ok := printer.AsFloat(f["errcode"]); ok && code > 0 {
			key, _ := printer.AsFloat(f["key"])
			val, _ := f["value"].(string)
			return map[string]any{"errcode": int(code), "key": int(key), "value": val}
		}
	}
	return map[string]any{"errcode": 0, "key": 0, "value": ""}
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

// materialDB is the K2's own material preset database (read-only, shipped with the firmware).
const materialDB = "/etc/sysConfig/defData/material/F021_material_database.json"

// materials answers reqMaterials with the presets the stock printer serves: the database's
// result.list as retMaterials (network-cloud.md section 4, E8). Nil when the file is missing.
func materials() map[string]any {
	b, err := os.ReadFile(materialDB)
	if err != nil {
		return nil
	}
	var db struct {
		Result struct {
			List []json.RawMessage `json:"list"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &db) != nil {
		return nil
	}
	return map[string]any{"retMaterials": db.Result.List}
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
	case "reqGcodeFile", "reqGcodeList":
		return s.files(ctx)
	case "reqElapseVideoList":
		return map[string]any{"elapseVideoList": []any{}}
	case "reqMaterials":
		return materials()
	case "getToken":
		// An empty token: the app can finish its send flow, and no video token is minted, so
		// the camera stays off (network-cloud.md section 4.5; design: never mint a token).
		return map[string]any{"videoToken": ""}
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
		thumb := ""
		if base := strings.TrimSuffix(filepath.Base(j.Filename), filepath.Ext(j.Filename)); base != "" {
			thumb = "/mnt/UDISK/creality/local_gcode/humbnail/" + base + ".png"
		}
		list = append(list, map[string]any{
			"id": i + 1, "filename": j.Filename, "size": 0, "ctime": int64(j.StartTime),
			"starttime": int64(j.StartTime), "startway": 0, "usagetime": int64(j.PrintDuration),
			"usagematerial": j.FilamentUsed, "printfinish": finish, "thumbnail": thumb, "filemd5": "",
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
	// Newest first: after an upload Creality Print's device page looks for its file at entry 0
	// (and waits 15 s before giving up on that) before it sends the print command.
	sort.SliceStable(res, func(i, j int) bool { return res[i].Modified > res[j].Modified })
	list := []map[string]any{}
	for _, f := range res {
		name, ok := SafeName(f.Path)
		if !ok {
			continue
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		fullPath := filepath.Join(s.gcodes, name)
		meta := parseGcodeMeta(fullPath)
		list = append(list, map[string]any{
			"name":                      name,
			"path":                      fullPath,
			"type":                      1,
			"custom_types":              1,
			"file_size":                 f.Size,
			"create_time":               int64(f.Modified),
			"thumbnail":                 "/mnt/UDISK/creality/local_gcode/humbnail/" + base + ".png",
			"preview":                   "/mnt/UDISK/creality/local_gcode/original/" + base + ".png",
			"timeCost":                  meta.timeCost,
			"consumables":               meta.consumables,
			"floorHeight":               meta.floorHeight,
			"material":                  meta.material,
			"materialColors":            meta.materialColors,
			"materialUsed":              meta.materialUsed,
			"filamentWeight":            meta.filamentWeight,
			"nozzle_diameter_from_file": meta.nozzleDiameter,
		})
	}
	return map[string]any{"retGcodeFileInfo2": list}
}

type gcodeMeta struct {
	timeCost       int
	consumables    float64
	floorHeight    int
	material       string
	materialColors []string
	materialUsed   []float64
	filamentWeight float64
	nozzleDiameter string
}

func parseGcodeMeta(path string) gcodeMeta {
	m := gcodeMeta{
		floorHeight:    20,
		material:       "PLA",
		materialColors: []string{},
		materialUsed:   []float64{},
		nozzleDiameter: "0.40",
	}
	f, err := os.Open(path)
	if err != nil {
		return m
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= 0 {
		return m
	}
	head := make([]byte, 64*1024)
	hn, _ := f.Read(head)
	tailSize := int64(64 * 1024)
	if fi.Size() < tailSize {
		tailSize = fi.Size()
	}
	tail := make([]byte, tailSize)
	tn, _ := f.ReadAt(tail, fi.Size()-tailSize)
	for _, chunk := range []string{string(head[:hn]), string(tail[:tn])} {
		for _, line := range strings.Split(chunk, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, ";") {
				continue
			}
			kv := strings.SplitN(strings.TrimSpace(line[1:]), "=", 2)
			if len(kv) != 2 {
				continue
			}
			k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
			switch k {
			case "estimated printing time (normal mode)":
				if s := parseDurationSec(v); s > 0 {
					m.timeCost = s
				}
			case "filament used [mm]":
				var sum float64
				var used []float64
				for _, p := range strings.Split(v, ",") {
					if fv, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil && fv > 0 {
						sum += fv
						used = append(used, fv)
					}
				}
				if sum > 0 {
					m.consumables = sum
					m.materialUsed = used
				}
			case "filament used [g]":
				var sum float64
				for _, p := range strings.Split(v, ",") {
					if fv, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil && fv > 0 {
						sum += fv
					}
				}
				if sum > 0 {
					m.filamentWeight = sum
				}
			case "layer_height":
				if fv, err := strconv.ParseFloat(v, 64); err == nil && fv > 0 {
					m.floorHeight = int(math.Round(fv * 100))
				}
			case "filament_type":
				for _, p := range strings.Split(v, ";") {
					if p = strings.TrimSpace(p); p != "" {
						m.material = p
						break
					}
				}
			case "filament_colour":
				var cols []string
				for _, p := range strings.Split(v, ";") {
					if p = strings.TrimSpace(p); strings.HasPrefix(p, "#") {
						cols = append(cols, p)
					}
				}
				if len(cols) > 0 {
					m.materialColors = cols
				}
			case "nozzle_diameter":
				for _, p := range strings.Split(v, ";") {
					if fv, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil && fv > 0 {
						m.nozzleDiameter = fmt.Sprintf("%.2f", fv)
						break
					}
				}
			}
		}
	}
	return m
}

func parseDurationSec(s string) int {
	total := 0
	for _, tok := range strings.Fields(s) {
		n := len(tok)
		if n < 2 {
			continue
		}
		v, err := strconv.Atoi(tok[:n-1])
		if err != nil {
			continue
		}
		switch tok[n-1] {
		case 'd':
			total += v * 86400
		case 'h':
			total += v * 3600
		case 'm':
			total += v * 60
		case 's':
			total += v
		}
	}
	return total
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

// tempControlValue reads a scalar temperature or Creality Print 7.3's bedTempControl object
// {"num":0,"val":60}.
func tempControlValue(raw json.RawMessage) (int, error) {
	if v, err := intValue(raw); err == nil {
		return v, nil
	}
	var o struct {
		Val json.RawMessage `json:"val"`
	}
	if err := json.Unmarshal(raw, &o); err == nil && len(o.Val) > 0 {
		return intValue(o.Val)
	}
	return intValue(raw)
}

func parseFeedInOrOut(raw json.RawMessage) (int, byte, string, error) {
	var m struct {
		BoxID      *int `json:"boxId"`
		MaterialID *int `json:"materialId"`
		IsFeed     *int `json:"isFeed"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.BoxID == nil || m.IsFeed == nil {
		return 0, 0, "", fmt.Errorf("feedInOrOut %s not understood", string(raw))
	}
	box := *m.BoxID
	if box < 0 || box > 4 {
		return 0, 0, "", fmt.Errorf("feedInOrOut: boxId %d out of range", box)
	}
	var slot byte
	if box > 0 {
		if m.MaterialID == nil || *m.MaterialID < 0 || *m.MaterialID > 3 {
			return 0, 0, "", fmt.Errorf("feedInOrOut: materialId must be 0..3")
		}
		slot = "ABCD"[*m.MaterialID]
	}
	action := "unload"
	if *m.IsFeed != 0 {
		action = "load"
	}
	return box, slot, action, nil
}

func parseRefreshBox(raw json.RawMessage) (int, byte, error) {
	var m struct {
		BoxID      *int `json:"boxId"`
		MaterialID *int `json:"materialId"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.BoxID == nil {
		return 0, 0, fmt.Errorf("refreshBox %s not understood", string(raw))
	}
	if *m.BoxID < 1 || *m.BoxID > 4 {
		return 0, 0, fmt.Errorf("refreshBox: boxId %d out of range", *m.BoxID)
	}
	var slot byte
	if m.MaterialID != nil && *m.MaterialID >= 0 && *m.MaterialID <= 3 {
		slot = "ABCD"[*m.MaterialID]
	}
	return *m.BoxID, slot, nil
}

func (s *Server) set(ctx context.Context, c *client, key string, raw json.RawMessage) error {
	if refusedSet[key] {
		return fmt.Errorf("never allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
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
		v, err := tempControlValue(raw)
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
	case "setFeedratePct":
		v, err := intValue(raw)
		if err != nil {
			return err
		}
		if v < 10 || v > 200 {
			return fmt.Errorf("feedrate %d %% out of 10..200 range", v)
		}
		return s.b.Script(ctx, fmt.Sprintf("M220 S%d", v))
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
	case "feedInOrOut":
		box, slot, action, err := parseFeedInOrOut(raw)
		if err != nil {
			return err
		}
		if err := s.b.CFSAction(ctx, box, slot, action); err != nil {
			return err
		}
		go func() {
			time.Sleep(time.Second)
			s.broadcast(map[string]any{"boxsInfo": BoxsInfo(s.b.Snapshot())})
		}()
		return nil
	case "refreshBox":
		box, slot, err := parseRefreshBox(raw)
		if err != nil {
			return err
		}
		if err := s.b.CFSAction(ctx, box, slot, "refresh"); err != nil {
			return err
		}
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
	case "enableSelfTest":
		// Creality Print sends this next to opGcodeFile (calibration before the print). There
		// is no equivalent here, so it is read and ignored rather than logged as refused.
		return nil
	case "colorMatch":
		name, slots, err := parseColorMatch(s.gcodes, raw)
		if err != nil {
			return err
		}
		s.matchMu.Lock()
		s.match[name] = colorMatch{slots: slots, at: time.Now()}
		s.matchMu.Unlock()
		s.log.Printf("devsock: colorMatch %s %v from %s", name, slots, c.from)
		return nil
	case "multiColorPrint":
		var m struct {
			Gcode string `json:"gcode"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return fmt.Errorf("multiColorPrint: %v", err)
		}
		return s.startPrint(ctx, c, m.Gcode)
	case "opGcodeFile":
		var op string
		if err := json.Unmarshal(raw, &op); err != nil {
			return fmt.Errorf("opGcodeFile: %v", err)
		}
		if !strings.HasPrefix(op, "printprt:") {
			return fmt.Errorf("opGcodeFile %q: only printprt: is supported", op)
		}
		return s.startPrint(ctx, c, strings.TrimPrefix(op, "printprt:"))
	}
	return fmt.Errorf("not in the safe set")
}

// startPrint is the Creality Print "send and print" end: multiColorPrint, or opGcodeFile
// printprt:, with the path of a file in the gcodes folder. The colorMatch sent for that file
// just before (if any) becomes the slot map. The start itself is k2core's print start, so every
// check runs and a blocked start comes back as the error (and a fault on the screen).
func (s *Server) startPrint(ctx context.Context, c *client, p string) error {
	if !s.cfg.AllowPrintStart {
		return fmt.Errorf("print start over the device socket is off (devsock.allow_print_start)")
	}
	name, ok := gcodeName(s.gcodes, p)
	if !ok {
		return fmt.Errorf("print %q: not a file in %s", p, s.gcodes)
	}
	var slots map[string]string
	s.matchMu.Lock()
	if m, ok := s.match[name]; ok {
		delete(s.match, name)
		if time.Since(m.at) < 10*time.Minute {
			slots = m.slots
		}
	}
	s.matchMu.Unlock()
	s.log.Printf("devsock: print %s %v from %s", name, slots, c.from)
	return s.b.StartPrint(ctx, name, slots, "devsock "+c.from)
}

// gcodeName turns the path Creality Print sends (the absolute path it saw in
// retGcodeFileInfo2, with the uploaded name put in) back into a bare name in the gcodes
// folder. A bare name is accepted too. Anything outside the folder is refused.
func gcodeName(gcodes, p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "/") {
		rel, err := filepath.Rel(gcodes, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return "", false
		}
		p = rel
	}
	return SafeName(p)
}

// parseColorMatch reads {"path": "<gcode path>", "list": [{"id": "T1A", "boxId": 1,
// "materialId": 2, ...}]} (network-cloud.md 4.4). id names the file's tool, numbered like a
// bay: T1A is tool 0, T1B tool 1, T2A tool 4. boxId 1..4 and materialId 0..3 (A..D) are the
// physical bay. Returns the file name and a k2core slot map such as {"T0": "T1C"}.
func parseColorMatch(gcodes string, raw json.RawMessage) (string, map[string]string, error) {
	var m struct {
		Path string `json:"path"`
		List []struct {
			ID         string `json:"id"`
			BoxID      int    `json:"boxId"`
			MaterialID int    `json:"materialId"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", nil, fmt.Errorf("colorMatch: %v", err)
	}
	name, ok := gcodeName(gcodes, m.Path)
	if !ok {
		return "", nil, fmt.Errorf("colorMatch: path %q is not a file in %s", m.Path, gcodes)
	}
	slots := map[string]string{}
	for _, e := range m.List {
		id := strings.ToUpper(strings.TrimSpace(e.ID))
		if len(id) != 3 || id[0] != 'T' || id[1] < '1' || id[1] > '4' || id[2] < 'A' || id[2] > 'D' {
			return "", nil, fmt.Errorf("colorMatch: tool id %q not understood", e.ID)
		}
		if e.BoxID < 1 || e.BoxID > 4 || e.MaterialID < 0 || e.MaterialID > 3 {
			return "", nil, fmt.Errorf("colorMatch: bay %d/%d for %s out of range", e.BoxID, e.MaterialID, e.ID)
		}
		tool := int(id[1]-'1')*4 + int(id[2]-'A')
		slots[fmt.Sprintf("T%d", tool)] = fmt.Sprintf("T%d%c", e.BoxID, 'A'+rune(e.MaterialID))
	}
	return name, slots, nil
}
