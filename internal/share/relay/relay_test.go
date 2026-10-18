package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
)

// env is a relay with a controllable clock and one paired fake printer.
type env struct {
	t     *testing.T
	store *Store
	feed  *Feed
	srv   *Server
	web   http.Handler
	in    http.Handler // the feed's TCP side
	mu    sync.Mutex
	now   time.Time
	p     *printer
}

type printer struct {
	id      string
	ch      [16]byte
	key     [32]byte
	s       [16]byte
	ks      [32]byte
	pub     ed25519.PublicKey
	priv    ed25519.PrivateKey
	seq     uint64
	viewKey string
}

func newEnv(t *testing.T, private bool) *env {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, store: store, now: time.Date(2026, 10, 17, 14, 0, 0, 0, time.UTC)}
	store.Now = e.clock
	e.feed = &Feed{Store: store}
	e.srv = &Server{Store: store, PublicURL: "https://status.example"}
	e.web = e.srv.Handler()
	e.in = e.feed.Handler()
	e.p = e.pair(private)
	return e
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func (e *env) pair(private bool) *printer {
	e.t.Helper()
	c, viewKey, err := e.store.Create("Test", private)
	if err != nil {
		e.t.Fatal(err)
	}
	p := &printer{id: c.ID, viewKey: viewKey}
	p.ch, _ = wire.ParseChannel(c.ID)
	p.key, _ = wire.ParseKey(c.Key)
	p.newSession()
	p.pub, p.priv, _ = ed25519.GenerateKey(rand.Reader)
	return p
}

func (p *printer) newSession() {
	rand.Read(p.s[:])
	p.ks = wire.SessionKey(p.key, p.s)
	p.seq = 0
}

func (p *printer) hdr(typ uint8) wire.Header {
	p.seq++
	return wire.Header{Type: typ, Channel: p.ch, Session: p.s, Seq: p.seq}
}

// dgram seals a datagram of type typ with body v (JSON) under the printer's keys.
func (p *printer) dgram(t *testing.T, typ uint8, v any) []byte {
	t.Helper()
	body, _ := json.Marshal(v)
	pkt, err := wire.SealDatagram(p.ks, p.priv, p.hdr(typ), body)
	if err != nil {
		t.Fatal(err)
	}
	return pkt
}

func (p *printer) hello(t *testing.T) []byte {
	return p.dgram(t, wire.TypeHello, wire.Hello{PubKey: wire.B64.EncodeToString(p.pub), Printer: "test", Caps: []string{"udp", "tcp"}})
}

func (p *printer) status(t *testing.T, st wire.Status) []byte {
	return p.dgram(t, wire.TypeStatus, st)
}

// send feeds a datagram and returns the ack, if any.
func (e *env) send(pkt []byte) []byte {
	var ack []byte
	e.feed.HandleDatagram(pkt, func(b []byte) { ack = b })
	return ack
}

// blob PUTs a sealed blob through the feed handler and returns the response.
func (e *env) blob(kind string, index, job uint32, data []byte) *httptest.ResponseRecorder {
	e.t.Helper()
	p := e.p
	hdr := p.hdr(wire.TypeBlob)
	body, err := wire.SealBlob(p.ks, p.priv, hdr, kind, index, job, data)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.putBlob(p, hdr, kind, index, job, wire.BlobID(data), body)
}

func (e *env) putBlob(p *printer, hdr wire.Header, kind string, index, job uint32, id string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PUT", "/p/"+p.id+"/blob/"+id, bytes.NewReader(body))
	req.Header.Set(wire.HeaderSession, wire.FormatSession(hdr.Session))
	req.Header.Set(wire.HeaderSeq, fmt.Sprint(hdr.Seq))
	req.Header.Set(wire.HeaderKind, kind)
	req.Header.Set(wire.HeaderIndex, fmt.Sprint(index))
	req.Header.Set(wire.HeaderJob, fmt.Sprint(job))
	rec := httptest.NewRecorder()
	e.in.ServeHTTP(rec, req)
	return rec
}

func (e *env) get(path string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.web.ServeHTTP(rec, req)
	return rec
}

func (e *env) view() map[string]any {
	e.t.Helper()
	rec := e.get("/c/" + e.p.id + "/status.json")
	if rec.Code != 200 {
		e.t.Fatalf("status.json: %d %s", rec.Code, rec.Body)
	}
	var v map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func printing(progress float64, layer int) wire.Status {
	return wire.Status{State: "printing", Progress: progress, Layer: layer, TotalLayers: 50, TimeLeftS: 600, NozzleC: 215, Filament: []wire.Filament{{Type: "PLA", Color: "#1e88e5"}}}
}

func jpeg(n int) []byte {
	b := bytes.Repeat([]byte{0xff, 0xd8, 0xff, 0xe0}, n/4+1)
	return b[:n]
}

// Ingress.

func TestHelloPinsKey(t *testing.T) {
	e := newEnv(t, false)
	if e.send(e.p.status(t, printing(1, 1))) != nil || e.feed.Dropped.Load() != 1 {
		t.Fatal("a status before any hello was accepted")
	}
	ack := e.send(e.p.hello(t))
	if ack == nil {
		t.Fatal("no ack after hello")
	}
	hdr, body, err := wire.OpenAck(e.p.ks, ack)
	if err != nil || hdr.Seq != e.p.seq {
		t.Fatalf("ack: %v %+v", err, hdr)
	}
	var a wire.Ack
	json.Unmarshal(body, &a)
	if a.Seq != e.p.seq || a.Lost != 0 {
		t.Fatalf("ack body %+v", a)
	}
	c, _ := e.store.Get(e.p.id)
	if c.PubKey != wire.B64.EncodeToString(e.p.pub) {
		t.Fatalf("pinned %q", c.PubKey)
	}
	if e.feed.pinnedKey(e.p.id) == nil {
		t.Fatal("no key in memory")
	}
	// channel.json carries the pin across a restart.
	b, _ := os.ReadFile(filepath.Join(e.store.Dir, "channels", e.p.id, "channel.json"))
	if !strings.Contains(string(b), c.PubKey) {
		t.Fatal("pin not persisted")
	}

	// A second printer with the same channel key but its own signing key cannot
	// take the channel over, in this session or a new one.
	other := *e.p
	other.pub, other.priv, _ = ed25519.GenerateKey(rand.Reader)
	before := e.feed.Dropped.Load()
	other.seq = e.p.seq
	e.send(other.hello(t))
	other.newSession()
	e.send(other.hello(t))
	if e.feed.Dropped.Load() != before+2 {
		t.Fatal("a hello signed by a foreign key was accepted")
	}
	c, _ = e.store.Get(e.p.id)
	if c.PubKey != wire.B64.EncodeToString(e.p.pub) {
		t.Fatal("pin changed")
	}
}

func TestForgedSignatureRejected(t *testing.T) {
	e := newEnv(t, false)
	e.send(e.p.hello(t))
	e.send(e.p.status(t, printing(10, 5)))
	_, forgedPriv, _ := ed25519.GenerateKey(rand.Reader)
	body, _ := json.Marshal(printing(99, 49))
	pkt, _ := wire.SealDatagram(e.p.ks, forgedPriv, e.p.hdr(wire.TypeStatus), body) // right Ks, wrong signer
	before := e.feed.Dropped.Load()
	if e.send(pkt); e.feed.Dropped.Load() != before+1 {
		t.Fatal("forged status counted as accepted")
	}
	if v := e.view(); v["progress"].(float64) != 10 {
		t.Fatalf("forged status stored: %v", v["progress"])
	}
	// A forged blob is refused with 401 and nothing is stored.
	hdr := e.p.hdr(wire.TypeBlob)
	data := jpeg(300)
	sealed, _ := wire.SealBlob(e.p.ks, forgedPriv, hdr, wire.KindCamera, 0, 0, data)
	if rec := e.putBlob(e.p, hdr, wire.KindCamera, 0, 0, wire.BlobID(data), sealed); rec.Code != 401 {
		t.Fatalf("forged blob: %d", rec.Code)
	}
	if rec := e.get("/c/" + e.p.id + "/camera.jpg"); rec.Code != 404 {
		t.Fatalf("forged camera served: %d", rec.Code)
	}
	// Tampered ciphertext too.
	pkt = e.p.status(t, printing(50, 25))
	pkt[len(pkt)-1] ^= 1
	before = e.feed.Dropped.Load()
	if e.send(pkt); e.feed.Dropped.Load() != before+1 {
		t.Fatal("tampered datagram accepted")
	}
}

func TestReplayDropped(t *testing.T) {
	e := newEnv(t, false)
	e.send(e.p.hello(t))
	first := e.p.status(t, printing(10, 5))
	e.send(first)
	e.send(e.p.status(t, printing(20, 10)))
	before := e.feed.Dropped.Load()
	e.send(first) // replay
	if e.feed.Dropped.Load() != before+1 {
		t.Fatal("replay accepted")
	}
	if v := e.view(); v["progress"].(float64) != 20 {
		t.Fatalf("replay overwrote the status: %v", v["progress"])
	}
	// A restarted relay remembers the last seq.
	store2, err := Open(e.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	store2.Now = e.clock
	feed2 := &Feed{Store: store2}
	feed2.HandleDatagram(first, nil)
	if feed2.Dropped.Load() != 1 {
		t.Fatal("replay accepted after restart")
	}
	feed2.HandleDatagram(e.p.status(t, printing(30, 15)), nil)
	if feed2.Dropped.Load() != 1 {
		t.Fatal("a fresh status after restart was refused")
	}
	// Gaps are counted as lost, not treated as replays.
	e.p.seq += 5
	e.send(e.p.status(t, printing(40, 20)))
	if v := e.view(); v["lost"].(float64) < 5 {
		t.Fatalf("lost %v", v["lost"])
	}
}

func TestNewSessionNeedsHello(t *testing.T) {
	e := newEnv(t, false)
	e.send(e.p.hello(t))
	e.send(e.p.status(t, printing(10, 5)))
	old := *e.p
	e.p.newSession()
	before := e.feed.Dropped.Load()
	e.send(e.p.status(t, printing(20, 10))) // new session, no hello yet
	if e.feed.Dropped.Load() != before+1 {
		t.Fatal("status from an unannounced session accepted")
	}
	e.send(e.p.hello(t))
	e.send(e.p.status(t, printing(30, 15)))
	if v := e.view(); v["progress"].(float64) != 30 {
		t.Fatalf("new session status not stored: %v", v["progress"])
	}
	// The old session is dead.
	before = e.feed.Dropped.Load()
	e.send(old.status(t, printing(99, 49)))
	if e.feed.Dropped.Load() != before+1 {
		t.Fatal("old session still accepted")
	}
}

func TestStatusAllowList(t *testing.T) {
	e := newEnv(t, false)
	e.send(e.p.hello(t))
	raw := map[string]any{"state": "printing", "progress": 42.26, "layer": 3, "file": "secret.gcode", "host": "printer.lan", "nozzle_c": 210, "state2": "x"}
	e.send(e.p.dgram(t, wire.TypeStatus, raw))
	rec := e.get("/c/" + e.p.id + "/status.json")
	body := rec.Body.String()
	for _, leak := range []string{"secret", "printer.lan", "state2", "file"} {
		if strings.Contains(body, leak) {
			t.Fatalf("%q leaked: %s", leak, body)
		}
	}
	v := e.view()
	if v["progress"].(float64) != 42.3 || v["nozzle_c"].(float64) != 210 {
		t.Fatalf("status %v", v)
	}
	// The signed bytes are what the printer sent, verbatim, for the widget.
	signed, _ := wire.B64.DecodeString(v["signed"].(string))
	if !bytes.HasPrefix(signed, []byte("K2S2")) || !bytes.Contains(signed, []byte("secret.gcode")) {
		t.Fatal("signed bytes are not the original datagram header+body")
	}
	sig, _ := wire.B64.DecodeString(v["sig"].(string))
	if !ed25519.Verify(e.p.pub, signed, sig) {
		t.Fatal("served signature does not verify")
	}
}

func TestTCPStatusBlob(t *testing.T) {
	e := newEnv(t, false)
	// Before a hello: 409.
	body, _ := json.Marshal(printing(5, 2))
	if rec := e.blob(wire.KindStatus, uint32(wire.TypeStatus), 0, body); rec.Code != 409 {
		t.Fatalf("status blob before hello: %d", rec.Code)
	}
	e.send(e.p.hello(t))
	if rec := e.blob(wire.KindStatus, uint32(wire.TypeStatus), 0, body); rec.Code != 204 {
		t.Fatalf("status blob: %d %s", rec.Code, rec.Body)
	}
	v := e.view()
	if v["progress"].(float64) != 5 || v["link"] != "live" {
		t.Fatalf("status via TCP: %v", v)
	}
	signed, _ := wire.B64.DecodeString(v["signed"].(string))
	if !bytes.HasPrefix(signed, []byte("blob")) || signed[44] != byte(len(wire.KindStatus)) {
		t.Fatalf("signed form of a TCP status: %q", signed[:50])
	}
	sig, _ := wire.B64.DecodeString(v["sig"].(string))
	if !ed25519.Verify(e.p.pub, signed, sig) {
		t.Fatal("TCP status signature does not re-verify")
	}
	// Replay of the same seq: 401.
	hdr := wire.Header{Type: wire.TypeBlob, Channel: e.p.ch, Session: e.p.s, Seq: e.p.seq}
	sealed, _ := wire.SealBlob(e.p.ks, e.p.priv, hdr, wire.KindStatus, uint32(wire.TypeStatus), 0, body)
	if rec := e.putBlob(e.p, hdr, wire.KindStatus, uint32(wire.TypeStatus), 0, wire.BlobID(body), sealed); rec.Code != 401 {
		t.Fatalf("replayed status blob: %d", rec.Code)
	}
	// Wrong session: 409.
	other := *e.p
	other.newSession()
	hdr = other.hdr(wire.TypeBlob)
	sealed, _ = wire.SealBlob(other.ks, other.priv, hdr, wire.KindStatus, 0, 0, body)
	if rec := e.putBlob(&other, hdr, wire.KindStatus, 0, 0, wire.BlobID(body), sealed); rec.Code != 409 {
		t.Fatalf("foreign session blob: %d", rec.Code)
	}
	// Tampered: 401. Oversize: 413 (status cap 16 KB).
	hdr = e.p.hdr(wire.TypeBlob)
	sealed, _ = wire.SealBlob(e.p.ks, e.p.priv, hdr, wire.KindStatus, 0, 0, body)
	sealed[3] ^= 0x10
	if rec := e.putBlob(e.p, hdr, wire.KindStatus, 0, 0, wire.BlobID(body), sealed); rec.Code != 401 {
		t.Fatalf("tampered blob: %d", rec.Code)
	}
	big := make([]byte, 17<<10)
	if rec := e.putBlob(e.p, e.p.hdr(wire.TypeBlob), wire.KindStatus, 0, 0, wire.BlobID(big), big); rec.Code != 413 {
		t.Fatalf("oversize status blob: %d", rec.Code)
	}
	// Mismatched id: 400.
	hdr = e.p.hdr(wire.TypeBlob)
	sealed, _ = wire.SealBlob(e.p.ks, e.p.priv, hdr, wire.KindStatus, 0, 0, body)
	if rec := e.putBlob(e.p, hdr, wire.KindStatus, 0, 0, "AAAAAAAAAAAAAAAAAAAAAA", sealed); rec.Code != 400 {
		t.Fatalf("wrong blob id: %d", rec.Code)
	}
}

func TestLiveness(t *testing.T) {
	e := newEnv(t, false)
	if v := e.view(); v["link"] != "off" {
		t.Fatalf("fresh channel link %v", v["link"])
	}
	e.send(e.p.hello(t))
	e.send(e.p.status(t, printing(10, 5)))
	steps := []struct {
		after time.Duration
		want  string
	}{{0, "live"}, {9 * time.Second, "live"}, {6 * time.Second, "stale"}, {40 * time.Second, "stale"}, {10 * time.Second, "lost"}, {9 * time.Minute, "off"}}
	for _, s := range steps {
		e.advance(s.after)
		if v := e.view(); v["link"] != s.want {
			t.Fatalf("after %s: link %v, want %s", s.after, v["link"], s.want)
		}
	}
	// Back, idle: the 20 s idle heartbeat still counts as live.
	e.send(e.p.status(t, wire.Status{State: "idle"}))
	e.advance(25 * time.Second)
	if v := e.view(); v["link"] != "live" {
		t.Fatalf("idle after 25 s: %v", v["link"])
	}
	e.advance(10 * time.Second)
	if v := e.view(); v["link"] != "stale" {
		t.Fatalf("idle after 35 s: %v", v["link"])
	}
	// Ended: job_end while heartbeats continue; a new print clears it.
	e.send(e.p.dgram(t, wire.TypeJobStart, wire.JobStart{Job: 7}))
	e.send(e.p.status(t, printing(100, 50)))
	e.send(e.p.dgram(t, wire.TypeJobEnd, wire.JobEnd{Job: 7, State: "complete"}))
	if v := e.view(); v["link"] != "ended" || v["ended"] != "complete" || v["job"].(float64) != 7 {
		t.Fatalf("ended: %v", v)
	}
	e.send(e.p.status(t, printing(1, 1)))
	if v := e.view(); v["link"] != "live" {
		t.Fatalf("printing again: %v", v["link"])
	}
	// Bye: off at once; a hello brings it back.
	e.send(e.p.dgram(t, wire.TypeBye, struct{}{}))
	if v := e.view(); v["link"] != "off" {
		t.Fatalf("after bye: %v", v["link"])
	}
	e.send(e.p.hello(t))
	if v := e.view(); v["link"] != "live" {
		t.Fatalf("after hello: %v", v["link"])
	}
}

func TestBlobsAndJobs(t *testing.T) {
	e := newEnv(t, false)
	e.send(e.p.hello(t))
	e.send(e.p.dgram(t, wire.TypeJobStart, wire.JobStart{Job: 1}))
	path := append([]byte("K2TP\x01"), make([]byte, 40)...)
	if rec := e.blob(wire.KindPath, 0, 1, path); rec.Code != 204 {
		t.Fatalf("path: %d %s", rec.Code, rec.Body)
	}
	if rec := e.blob(wire.KindCamera, 0, 1, jpeg(500)); rec.Code != 204 {
		t.Fatalf("camera: %d", rec.Code)
	}
	for i := uint32(0); i < 3; i++ {
		if rec := e.blob(wire.KindLapse, i, 1, jpeg(100+int(i))); rec.Code != 204 {
			t.Fatalf("lapse %d: %d", i, rec.Code)
		}
	}
	rec := e.get("/c/" + e.p.id + "/path.bin")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), path) {
		t.Fatalf("path.bin: %d", rec.Code)
	}
	h := rec.Header()
	if h.Get(wire.HeaderSig) == "" || h.Get(wire.HeaderSession) != wire.FormatSession(e.p.s) || h.Get(wire.HeaderJob) != "1" || h.Get(wire.HeaderKind) != "path" {
		t.Fatalf("blob headers %v", h)
	}
	if h.Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(h.Get("Access-Control-Expose-Headers"), wire.HeaderSig) {
		t.Fatalf("CORS headers %v", h)
	}
	// The served signature verifies over BlobAAD || data, as the widget computes it.
	sig, _ := wire.B64.DecodeString(h.Get(wire.HeaderSig))
	var seq uint64
	fmt.Sscan(h.Get(wire.HeaderSeq), &seq)
	if !wire.VerifyBlob(e.p.pub, wire.Header{Channel: e.p.ch, Session: e.p.s, Seq: seq}, "path", 0, 1, path, sig) {
		t.Fatal("served path signature does not verify")
	}
	etag := h.Get("ETag")
	if rec := e.get("/c/"+e.p.id+"/path.bin", "If-None-Match", etag); rec.Code != 304 {
		t.Fatalf("path 304: %d", rec.Code)
	}
	rec = e.get("/c/" + e.p.id + "/lapse.json")
	var lj map[string]any
	json.Unmarshal(rec.Body.Bytes(), &lj)
	if lj["frames"].(float64) != 3 || lj["first"].(float64) != 0 || lj["job"].(float64) != 1 {
		t.Fatalf("lapse.json %v", lj)
	}
	rec = e.get("/c/" + e.p.id + "/lapse/2.jpg")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "max-age=86400") || !strings.HasPrefix(rec.Header().Get("ETag"), `"1-2-`) {
		t.Fatalf("lapse frame: %d %v", rec.Code, rec.Header())
	}
	// Blobs took seqs 3..7 from the shared counter; a status after them is not a gap.
	e.send(e.p.status(t, printing(5, 2)))
	v := e.view()
	inv := v["inventory"].(map[string]any)
	if inv["has_path"] != true || inv["has_camera"] != true || inv["lapse_frames"].(float64) != 3 {
		t.Fatalf("inventory %v", inv)
	}
	if v["lost"].(float64) != 0 {
		t.Fatalf("blob seqs counted as lost packets: %v", v["lost"])
	}

	// Replay of a blob (same seq as the one stored): 401; an older job's blob: dropped.
	hdr := wire.Header{Type: wire.TypeBlob, Channel: e.p.ch, Session: e.p.s, Seq: e.p.seq - 4} // the camera's seq
	sealed, _ := wire.SealBlob(e.p.ks, e.p.priv, hdr, wire.KindCamera, 0, 1, jpeg(500))
	if rec := e.putBlob(e.p, hdr, wire.KindCamera, 0, 1, wire.BlobID(jpeg(500)), sealed); rec.Code != 401 {
		t.Fatalf("replayed camera: %d", rec.Code)
	}

	// A new job clears everything of the old one.
	e.send(e.p.dgram(t, wire.TypeJobStart, wire.JobStart{Job: 2}))
	for _, p := range []string{"/path.bin", "/camera.jpg", "/lapse/0.jpg"} {
		if rec := e.get("/c/" + e.p.id + p); rec.Code != 404 {
			t.Fatalf("%s after job_start: %d", p, rec.Code)
		}
	}
	if rec := e.blob(wire.KindCamera, 0, 1, jpeg(400)); rec.Code != 204 {
		t.Fatalf("old-job camera: %d", rec.Code)
	}
	if rec := e.get("/c/" + e.p.id + "/camera.jpg"); rec.Code != 404 {
		t.Fatal("a blob for an older job was stored")
	}
	// A blob for a newer job than the relay knows (job_start lost) switches the job.
	if rec := e.blob(wire.KindCamera, 0, 3, jpeg(400)); rec.Code != 204 {
		t.Fatalf("newer-job camera: %d", rec.Code)
	}
	if v := e.view(); v["job"].(float64) != 3 || v["inventory"].(map[string]any)["has_camera"] != true {
		t.Fatalf("job from blob: %v", v)
	}
	// Non-JPEG caps: lapse index > 599 is refused.
	if rec := e.blob(wire.KindLapse, 600, 3, jpeg(10)); rec.Code != 400 {
		t.Fatalf("frame 600: %d", rec.Code)
	}
}

func TestLapseEviction(t *testing.T) {
	e := newEnv(t, false)
	e.store.MaxLapseFrames = 3
	e.send(e.p.hello(t))
	e.send(e.p.dgram(t, wire.TypeJobStart, wire.JobStart{Job: 1}))
	for i := uint32(0); i < 5; i++ {
		if rec := e.blob(wire.KindLapse, i, 1, jpeg(200)); rec.Code != 204 {
			t.Fatalf("frame %d: %d", i, rec.Code)
		}
	}
	rec := e.get("/c/" + e.p.id + "/lapse.json")
	var lj map[string]any
	json.Unmarshal(rec.Body.Bytes(), &lj)
	if lj["frames"].(float64) != 5 || lj["first"].(float64) != 2 {
		t.Fatalf("after eviction: %v", lj)
	}
	if rec := e.get("/c/" + e.p.id + "/lapse/0.jpg"); rec.Code != 404 {
		t.Fatal("frame 0 still served")
	}
	if ents, _ := os.ReadDir(filepath.Join(e.store.Dir, "channels", e.p.id, "lapse")); len(ents) != 6 { // 3 frames + 3 .sig
		t.Fatalf("%d files in lapse/", len(ents))
	}

	// Byte cap: frames go first; a path that cannot fit at all is 413.
	e.store.MaxLapseFrames = 600
	e.store.MaxBytes = 2000
	if rec := e.blob(wire.KindCamera, 0, 1, jpeg(1500)); rec.Code != 204 {
		t.Fatalf("camera under byte cap: %d %s", rec.Code, rec.Body)
	}
	rec = e.get("/c/" + e.p.id + "/lapse.json")
	json.Unmarshal(rec.Body.Bytes(), &lj)
	if lj["first"].(float64) != 3 { // 3 x 200 + 1500 > 2000: frame 2 goes, 3 and 4 stay
		t.Fatalf("byte eviction: %v", lj)
	}
	if rec := e.blob(wire.KindPath, 0, 1, append([]byte("K2TP"), make([]byte, 3000)...)); rec.Code != 413 {
		t.Fatalf("path over the channel cap: %d", rec.Code)
	}
}

// View side.

func TestViewKey(t *testing.T) {
	e := newEnv(t, true)
	if e.p.viewKey == "" || !strings.HasPrefix(e.p.viewKey, "v_") {
		t.Fatalf("view key %q", e.p.viewKey)
	}
	for _, p := range []string{"/status.json", "/camera.jpg", "/lapse.json", "/events", "/key"} {
		if rec := e.get("/c/" + e.p.id + p); rec.Code != 403 {
			t.Fatalf("%s without key: %d", p, rec.Code)
		}
	}
	if rec := e.get("/c/" + e.p.id + "/status.json?k=v_wrong"); rec.Code != 403 {
		t.Fatalf("wrong key: %d", rec.Code)
	}
	if rec := e.get("/c/" + e.p.id + "/status.json?k=" + e.p.viewKey); rec.Code != 200 {
		t.Fatalf("query key: %d", rec.Code)
	}
	if rec := e.get("/c/"+e.p.id+"/status.json", "X-View-Key", e.p.viewKey); rec.Code != 200 {
		t.Fatalf("header key: %d", rec.Code)
	}
	// The key never lands in channel.json in clear.
	b, _ := os.ReadFile(filepath.Join(e.store.Dir, "channels", e.p.id, "channel.json"))
	if strings.Contains(string(b), e.p.viewKey) {
		t.Fatal("view key stored in clear")
	}
	pub := newEnv(t, false)
	if rec := pub.get("/c/" + pub.p.id + "/status.json"); rec.Code != 200 {
		t.Fatalf("public channel: %d", rec.Code)
	}
}

func TestStatusETag(t *testing.T) {
	e := newEnv(t, false)
	rec := e.get("/c/" + e.p.id + "/status.json")
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("ETag") == "" {
		t.Fatalf("headers %v", rec.Header())
	}
	tag := rec.Header().Get("ETag")
	if rec := e.get("/c/"+e.p.id+"/status.json", "If-None-Match", tag); rec.Code != 304 {
		t.Fatalf("304: %d", rec.Code)
	}
	e.send(e.p.hello(t))
	e.send(e.p.status(t, printing(1, 1)))
	rec = e.get("/c/"+e.p.id+"/status.json", "If-None-Match", tag)
	if rec.Code != 200 || rec.Header().Get("ETag") == tag {
		t.Fatalf("ETag did not change: %d %s", rec.Code, rec.Header().Get("ETag"))
	}
	// The link state is part of the tag: a status that goes stale is a change.
	tag = rec.Header().Get("ETag")
	e.advance(20 * time.Second)
	if rec := e.get("/c/"+e.p.id+"/status.json", "If-None-Match", tag); rec.Code != 200 {
		t.Fatalf("stale transition hidden by 304")
	}
	if rec := e.get("/c/" + e.p.id + "/key"); rec.Code != 200 || !strings.Contains(rec.Body.String(), wire.B64.EncodeToString(e.p.pub)) {
		t.Fatalf("/key: %d %s", rec.Code, rec.Body)
	}
	if rec := e.get("/c/c_nope/status.json"); rec.Code != 404 {
		t.Fatalf("unknown channel: %d", rec.Code)
	}
}

func TestRateLimit(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &Limiter{Rate: 10, Burst: 30, Now: func() time.Time { return now }}
	for i := 0; i < 30; i++ {
		if !l.Allow("a") {
			t.Fatalf("request %d of the burst refused", i)
		}
	}
	if l.Allow("a") {
		t.Fatal("31st request allowed")
	}
	if !l.Allow("b") {
		t.Fatal("another client shares the bucket")
	}
	now = now.Add(time.Second)
	for i := 0; i < 10; i++ {
		if !l.Allow("a") {
			t.Fatalf("refill %d refused", i)
		}
	}
	if l.Allow("a") {
		t.Fatal("more than the refill allowed")
	}

	e := newEnv(t, false)
	e.srv.Limiter = &Limiter{Rate: 1, Burst: 2, Now: e.clock}
	codes := []int{}
	for i := 0; i < 3; i++ {
		codes = append(codes, e.get("/c/"+e.p.id+"/status.json").Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 {
		t.Fatalf("codes %v", codes)
	}
	// Behind a proxy with TrustProxy the forwarded address is the key.
	e.srv.TrustProxy = true
	if rec := e.get("/c/"+e.p.id+"/status.json", "X-Forwarded-For", "203.0.113.9, 10.0.0.1"); rec.Code != 200 {
		t.Fatalf("forwarded client refused: %d", rec.Code)
	}
}

func TestNoWritesOnTheWebSide(t *testing.T) {
	e := newEnv(t, false)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		for _, p := range []string{"/c/" + e.p.id + "/status.json", "/c/" + e.p.id + "/camera.jpg", "/widget/" + e.p.id, "/widget.js", "/p/" + e.p.id + "/blob/x"} {
			req := httptest.NewRequest(m, p, strings.NewReader("{}"))
			rec := httptest.NewRecorder()
			e.web.ServeHTTP(rec, req)
			if rec.Code != 405 && rec.Code != 404 {
				t.Fatalf("%s %s: %d", m, p, rec.Code)
			}
		}
	}
	// OPTIONS preflight works for the widget's cross-origin fetches.
	req := httptest.NewRequest("OPTIONS", "/c/"+e.p.id+"/status.json", nil)
	rec := httptest.NewRecorder()
	e.web.ServeHTTP(rec, req)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
}

func TestSSE(t *testing.T) {
	e := newEnv(t, false)
	ts := httptest.NewServer(e.web)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/c/"+e.p.id+"/events", nil)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	next := func() map[string]any {
		t.Helper()
		var data string
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("stream ended: %v", err)
			}
			line = strings.TrimRight(line, "\n")
			if strings.HasPrefix(line, "data: ") {
				data = line[6:]
			}
			if line == "" && data != "" {
				var v map[string]any
				json.Unmarshal([]byte(data), &v)
				return v
			}
		}
	}
	if v := next(); v["link"] != "off" {
		t.Fatalf("first event %v", v)
	}
	e.send(e.p.hello(t))
	if v := next(); v["link"] != "live" {
		t.Fatalf("hello event %v", v)
	}
	e.send(e.p.status(t, printing(33, 12)))
	if v := next(); v["progress"].(float64) != 33 {
		t.Fatalf("status event %v", v)
	}
}

func TestWidgetRoutes(t *testing.T) {
	e := newEnv(t, false)
	rec := e.get("/widget.js")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") || rec.Header().Get("Cache-Control") != "max-age=3600" || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("widget.js: %d %v", rec.Code, rec.Header())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("data-k2share")) || !bytes.Contains(rec.Body.Bytes(), []byte("Three.js")) {
		t.Fatal("widget.js is not the bundle")
	}
	gz := e.get("/widget.js", "Accept-Encoding", "gzip")
	if gz.Header().Get("Content-Encoding") != "gzip" || gz.Body.Len() >= rec.Body.Len()/2 {
		t.Fatalf("gzip: %s %d vs %d", gz.Header().Get("Content-Encoding"), gz.Body.Len(), rec.Body.Len())
	}
	if r := e.get("/widget.js", "If-None-Match", rec.Header().Get("ETag")); r.Code != 304 {
		t.Fatalf("widget.js 304: %d", r.Code)
	}
	page := e.get("/widget/" + e.p.id)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `data-k2share="https://status.example/c/`+e.p.id+`"`) || strings.Contains(page.Body.String(), "data-pubkey") {
		t.Fatalf("page: %d %s", page.Code, page.Body)
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("CSP %q", csp)
	}
	e.send(e.p.hello(t))
	if page := e.get("/widget/" + e.p.id); !strings.Contains(page.Body.String(), `data-pubkey="`+wire.B64.EncodeToString(e.p.pub)+`"`) {
		t.Fatal("page lacks the pinned key")
	}
	if rec := e.get("/widget/c_nope"); rec.Code != 404 {
		t.Fatalf("unknown widget page: %d", rec.Code)
	}
	// The app icon: the page's favicon and the widget's badge, from this origin.
	if !strings.Contains(page.Body.String(), `<link rel="icon" type="image/png" sizes="128x128" href="https://status.example/k2ctl-icon.png">`) {
		t.Fatalf("page lacks the icon link: %s", page.Body)
	}
	icon := e.get("/k2ctl-icon.png")
	if icon.Code != 200 || icon.Header().Get("Content-Type") != "image/png" || icon.Header().Get("Access-Control-Allow-Origin") != "*" || !bytes.HasPrefix(icon.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("icon: %d %v", icon.Code, icon.Header())
	}
	if r := e.get("/k2ctl-icon.png", "If-None-Match", icon.Header().Get("ETag")); r.Code != 304 {
		t.Fatalf("icon 304: %d", r.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("/k2ctl-icon.png")) {
		t.Fatal("widget.js does not load the badge")
	}
	if rec := e.get("/healthz"); rec.Code != 200 {
		t.Fatalf("healthz: %d", rec.Code)
	}
}

// Channel CLI.

func TestChannelCLI(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewChannel(store, "  ", "h:1", false); err == nil {
		t.Fatal("empty name accepted")
	}
	if _, err := NewChannel(store, "x", "https://h/", false); err == nil {
		t.Fatal("URL accepted as feed host")
	}
	p, err := NewChannel(store, "The Means", "status.example.com:8787", true)
	if err != nil {
		t.Fatal(err)
	}
	host, ch, key, err := wire.ParseLink(p.Link)
	if err != nil || host != "status.example.com:8787" || wire.FormatChannel(ch) != p.Channel.ID || wire.FormatKey(key) != p.Channel.Key {
		t.Fatalf("link %q: %v", p.Link, err)
	}
	if !strings.HasPrefix(p.ViewKey, "v_") || len(p.ViewKey) != 24 {
		t.Fatalf("view key %q", p.ViewKey)
	}
	if u := WidgetURL("https://status.example.com/", p.Channel.ID, p.ViewKey); u != "https://status.example.com/widget/"+p.Channel.ID+"#k="+p.ViewKey {
		t.Fatalf("widget url %q", u)
	}
	var out bytes.Buffer
	PrintPairing(&out, p, "https://status.example.com")
	if !strings.Contains(out.String(), p.Link) || !strings.Contains(out.String(), p.ViewKey) || !strings.Contains(out.String(), "widget.js") {
		t.Fatalf("pairing output:\n%s", out.String())
	}
	fi, err := os.Stat(filepath.Join(store.Dir, "channels", p.Channel.ID, "channel.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("channel.json mode %v %v", fi, err)
	}

	q, _ := NewChannel(store, "Public", "h:8787", false)
	out.Reset()
	ListChannels(&out, store, time.Now())
	if !strings.Contains(out.String(), p.Channel.ID) || !strings.Contains(out.String(), q.Channel.ID) || !strings.Contains(out.String(), "never") {
		t.Fatalf("list:\n%s", out.String())
	}
	if len(store.List()) != 2 {
		t.Fatalf("%d channels", len(store.List()))
	}
	if err := store.Revoke(p.Channel.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(p.Channel.ID); err != ErrNoChannel {
		t.Fatalf("second revoke: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "channels", p.Channel.ID)); !os.IsNotExist(err) {
		t.Fatal("revoked channel dir remains")
	}
	// A reopened store sees what is on disk.
	store2, _ := Open(store.Dir)
	if l := store2.List(); len(l) != 1 || l[0].ID != q.Channel.ID {
		t.Fatalf("after reopen: %v", l)
	}
	if err := store2.Clear(q.Channel.ID); err != nil {
		t.Fatal(err)
	}
}

// Invariants.

// TestNoOutboundCode scans the relay and its command for anything that could
// open a connection: the relay listens and answers, it never calls out.
func TestNoOutboundCode(t *testing.T) {
	forbidden := []string{"http.Get(", "http.Post(", "http.Head(", "http.Client", "http.DefaultClient", "http.NewRequest", "net.Dial", "net.DialUDP", "net.DialTCP", "tls.Dial", "websocket.Dial", "exec.Command"}
	dirs := []string{".", "widget", "../../../cmd/k2share"}
	for _, d := range dirs {
		ents, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			name := e.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := os.ReadFile(filepath.Join(d, name))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range forbidden {
				if bytes.Contains(src, []byte(f)) {
					t.Errorf("%s/%s contains %q", d, name, f)
				}
			}
		}
	}
	// And the widget never builds a URL from anything but its data-k2share origin.
	src, _ := os.ReadFile("widget/widget.src.js")
	for _, f := range []string{"https://", "http://", "cdn.", "googleapis"} {
		if bytes.Contains(bytes.ReplaceAll(src, []byte("https://relay/c/"), nil), []byte(f)) {
			t.Errorf("widget.src.js mentions %q", f)
		}
	}
}

func TestAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	if err := writeAtomic(p, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(p, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	ents, _ := os.ReadDir(dir)
	if string(b) != "two" || len(ents) != 1 {
		t.Fatalf("got %q, %d files", b, len(ents))
	}
	_ = io.EOF
}
