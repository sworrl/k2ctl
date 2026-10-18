package publish

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
	"github.com/sworrl/k2ctl/internal/state"
	"github.com/sworrl/k2ctl/internal/toolpath"
)

// Sources is what the publisher reads from k2ctl: the status snapshot, the gcode of the
// running file, and k2cam. Interfaces keep the tests off the network.
type Sources struct {
	Snapshot func() state.Status
	// OpenGcode streams the job's gcode (Moonraker's /server/files/gcodes/<path>).
	OpenGcode func(path string) (io.ReadCloser, error)
	// CamHost is k2cam's host:port (127.0.0.1:8000 on the printer).
	CamHost string
	Log     *log.Logger
}

const (
	helloEvery   = 60 * time.Second
	ackWait      = 30 * time.Second
	idleFactor   = 10
	lapseGap     = 2 * time.Second
	udpRetryGap  = 60 * time.Second
	maxLapse     = 600
	pathMaxSegs  = 300000
	blobTimeout  = 60 * time.Second
	camWidth     = 640
	backoffSteps = 3
)

var backoff = [backoffSteps]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// Publisher runs the feed. One goroutine; everything it sends goes through send().
type Publisher struct {
	store *Store
	src   Sources

	mu        sync.Mutex
	running   bool
	transport string
	lastPub   time.Time
	lastAck   time.Time
	lastErr   string
	seq       uint64
	lost      int
	job       uint32
	sent      Sent

	// session
	priv    ed25519.PrivateKey
	key     [32]byte
	channel [16]byte
	session [16]byte
	ks      [32]byte
	udp     *net.UDPConn
	hc      *http.Client
	ackSeq  uint64
	acks    int

	// job state
	jobFile   string
	jobState  string
	status    Status
	hasPath   bool
	hasCamera bool
	lapseSent int
	filament  []Filament
	model     *Model
	lastCam   time.Time
	lastLapse time.Time
	lastHello time.Time
	nextTry   time.Time
	fails     int
	udpDown   bool
	udpSince  time.Time
}

func New(store *Store, src Sources) *Publisher {
	if src.Log == nil {
		src.Log = log.Default()
	}
	return &Publisher{store: store, src: src, hc: &http.Client{Timeout: blobTimeout}}
}

// Public is the state for GET /api/share.
func (p *Publisher) Public() Public {
	c := p.store.Get()
	p.mu.Lock()
	defer p.mu.Unlock()
	return Public{
		Enabled: c.Enabled, RelayHost: c.RelayHost, ChannelID: c.ChannelID, HasKey: c.Key != "",
		Pubkey: p.store.Pubkey(), IncludeCamera: c.IncludeCamera, IncludeLapse: c.IncludeLapse,
		IncludeModel: c.IncludeModel, StatusIntervalS: c.StatusIntervalS, CameraIntervalS: c.CameraIntervalS,
		Running: p.running, Transport: p.transport, LastPublish: p.lastPub, LastAck: p.lastAck,
		LastError: p.lastErr, Seq: p.seq, Lost: p.lost, Job: p.job, Sent: p.sent,
	}
}

func (p *Publisher) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.lastErr = ""
		return
	}
	p.lastErr = err.Error()
}

// Run is the loop: it wakes every second, and does whatever is due.
func (p *Publisher) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	defer p.closeSession(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p.step(ctx)
	}
}

// Publish sends a status now (POST /api/share/test) and returns what happened. A test also
// ends any back-off, so a fixed relay is picked up at once instead of ten minutes later.
func (p *Publisher) Publish(ctx context.Context) error {
	p.mu.Lock()
	p.fails = 0
	p.nextTry = time.Time{}
	p.mu.Unlock()
	if err := p.ensureSession(ctx); err != nil {
		return err
	}
	snap := p.src.Snapshot()
	st := p.buildStatus(snap)
	return p.sendStatus(ctx, st)
}

func (p *Publisher) step(ctx context.Context) {
	c := p.store.Get()
	if !c.Enabled || c.RelayHost == "" || c.ChannelID == "" || c.Key == "" {
		p.closeSession(false)
		return
	}
	now := time.Now()
	p.mu.Lock()
	wait := now.Before(p.nextTry)
	p.mu.Unlock()
	if wait {
		return
	}
	if err := p.ensureSession(ctx); err != nil {
		p.fail(err)
		return
	}
	snap := p.src.Snapshot()
	p.trackJob(ctx, snap)
	st := p.buildStatus(snap)
	p.mu.Lock()
	interval := time.Duration(c.StatusIntervalS) * time.Second
	if st.State != "printing" && st.State != "paused" {
		interval *= idleFactor
	}
	due := now.Sub(p.lastPub) >= interval
	changed := Changed(st, p.status)
	hello := now.Sub(p.lastHello) >= helloEvery
	p.mu.Unlock()
	if hello {
		if err := p.sendHello(ctx); err != nil {
			p.fail(err)
			return
		}
	}
	if due || changed {
		if err := p.sendStatus(ctx, st); err != nil {
			p.fail(err)
			return
		}
	}
	p.checkUDP(now)
	if st.State == "printing" || st.State == "paused" {
		if c.IncludeCamera && now.Sub(p.lastCam) >= time.Duration(c.CameraIntervalS)*time.Second {
			p.lastCam = now
			if err := p.sendCamera(ctx); err != nil {
				p.src.Log.Printf("share: camera: %v", err)
			}
		}
		if c.IncludeLapse && now.Sub(p.lastLapse) >= lapseGap {
			p.lastLapse = now
			if err := p.sendLapse(ctx); err != nil {
				p.src.Log.Printf("share: lapse: %v", err)
			}
		}
	}
	p.setErr(nil)
	p.mu.Lock()
	p.fails = 0
	p.mu.Unlock()
}

// fail backs off: 30 s, 2 min, then 10 min between tries, and says why in the API.
func (p *Publisher) fail(err error) {
	p.setErr(err)
	p.mu.Lock()
	defer p.mu.Unlock()
	d := backoff[min(p.fails, backoffSteps-1)]
	p.fails++
	p.nextTry = time.Now().Add(d)
	p.src.Log.Printf("share: %v (next try in %s)", err, d)
}

// ---- session ----

func (p *Publisher) ensureSession(ctx context.Context) error {
	p.mu.Lock()
	open := p.running
	p.mu.Unlock()
	if open {
		return nil
	}
	c := p.store.Get()
	ch, err := wire.ParseChannel(c.ChannelID)
	if err != nil {
		return err
	}
	key, err := wire.ParseKey(c.Key)
	if err != nil {
		return err
	}
	priv, err := p.store.signingKey()
	if err != nil {
		return err
	}
	var s [16]byte
	if _, err := rand.Read(s[:]); err != nil {
		return err
	}
	addr, err := net.ResolveUDPAddr("udp", c.RelayHost)
	if err != nil {
		return fmt.Errorf("relay %q: %w", c.RelayHost, err)
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.priv, p.key, p.channel, p.session = priv, key, ch, s
	p.ks = wire.SessionKey(key, s)
	p.udp = conn
	p.seq = 0
	p.ackSeq, p.acks, p.lost = 0, 0, 0
	p.running = true
	p.transport = ""
	p.udpDown = false
	p.udpSince = time.Now()
	p.status = Status{}
	p.mu.Unlock()
	go p.readAcks(conn, s)
	if err := p.sendHello(ctx); err != nil {
		p.closeSession(false)
		return err
	}
	p.src.Log.Printf("share: session to %s open (udp)", c.RelayHost)
	return nil
}

func (p *Publisher) closeSession(bye bool) {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	conn := p.udp
	p.mu.Unlock()
	if bye {
		_ = p.sendDatagram(context.Background(), wire.TypeBye, []byte("{}"))
	}
	p.mu.Lock()
	p.running = false
	p.udp = nil
	p.transport = ""
	p.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// readAcks reads the relay's acks (type 7, sealed with the session key, unsigned) until
// the socket closes.
func (p *Publisher) readAcks(conn *net.UDPConn, s [16]byte) {
	buf := make([]byte, 1500)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		p.mu.Lock()
		ks := p.ks
		same := p.session == s
		p.mu.Unlock()
		if !same {
			return
		}
		hdr, body, err := wire.OpenAck(ks, buf[:n])
		if err != nil || hdr.Type != wire.TypeAck || hdr.Session != s {
			continue
		}
		var a wire.Ack
		if json.Unmarshal(body, &a) != nil {
			continue
		}
		p.mu.Lock()
		p.lastAck = time.Now()
		p.ackSeq = uint64(a.Seq)
		p.lost = int(a.Lost)
		p.acks++
		p.transport = "udp"
		p.udpDown = false
		// the relay is there and talking: whatever failed before, stop backing off
		p.fails = 0
		p.nextTry = time.Time{}
		p.lastErr = ""
		p.mu.Unlock()
	}
}

// checkUDP falls back to TCP when no ack arrived for two hello periods, and tries UDP
// again once a minute.
func (p *Publisher) checkUDP(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.udpDown {
		if now.Sub(p.udpSince) >= udpRetryGap {
			p.udpDown = false
			p.udpSince = now
			p.transport = ""
		}
		return
	}
	if p.lastAck.IsZero() && now.Sub(p.udpSince) >= 2*ackWait {
		p.udpDown = true
		p.udpSince = now
		p.transport = "tcp"
		p.src.Log.Printf("share: no acks over UDP in %s, sending status over TCP", 2*ackWait)
	}
}

func (p *Publisher) nextSeq() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	return p.seq
}

func (p *Publisher) header(t uint8, seq uint64) wire.Header {
	return wire.Header{Ver: wire.Version, Type: t, Channel: p.channel, Session: p.session, Seq: seq}
}

// sendDatagram seals and sends one UDP datagram, or the same body as a status blob over
// TCP while UDP is down.
func (p *Publisher) sendDatagram(ctx context.Context, t uint8, body []byte) error {
	p.mu.Lock()
	down, conn := p.udpDown, p.udp
	p.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("no session")
	}
	seq := p.nextSeq()
	if down && t != wire.TypeHello {
		return p.sendBlob(ctx, seq, wire.KindStatus, 0, strconv.Itoa(int(t)), body)
	}
	pkt, err := wire.SealDatagram(p.ks, p.priv, p.header(t, seq), body)
	if err != nil {
		return err
	}
	if len(pkt) > wire.MaxDatagram {
		return fmt.Errorf("datagram type %d is %d bytes, over %d", t, len(pkt), wire.MaxDatagram)
	}
	_, err = conn.Write(pkt)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.lastPub = time.Now()
	p.mu.Unlock()
	return nil
}

func (p *Publisher) sendHello(ctx context.Context) error {
	body, _ := json.Marshal(map[string]any{
		"pubkey":  p.store.Pubkey(),
		"printer": "k2ctl",
		"version": "2",
		"caps":    []string{"udp", "tcp"},
	})
	// hello always goes over UDP (it is how UDP is probed); while UDP is down it also goes
	// as a blob so the relay keeps the session
	p.mu.Lock()
	down := p.udpDown
	p.mu.Unlock()
	if err := p.sendDatagram(ctx, wire.TypeHello, body); err != nil {
		return err
	}
	if down {
		if err := p.sendBlob(ctx, p.nextSeq(), wire.KindStatus, 0, strconv.Itoa(int(wire.TypeHello)), body); err != nil {
			return err
		}
	}
	p.mu.Lock()
	p.lastHello = time.Now()
	p.mu.Unlock()
	return nil
}

func (p *Publisher) sendStatus(ctx context.Context, st Status) error {
	p.mu.Lock()
	st.Seq = int64(p.seq + 1)
	p.mu.Unlock()
	st.Updated = time.Now().UTC().Format(time.RFC3339)
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := p.sendDatagram(ctx, wire.TypeStatus, body); err != nil {
		return err
	}
	p.mu.Lock()
	p.status = st
	p.sent.Status++
	p.mu.Unlock()
	return nil
}

// sendBlob PUTs one sealed blob over TCP. kind is path, camera, lapse or status; index
// is the lapse frame (or the datagram type for a status blob).
func (p *Publisher) sendBlob(ctx context.Context, seq uint64, kind string, index uint32, extra string, data []byte) error {
	c := p.store.Get()
	p.mu.Lock()
	job := p.job
	hdr := p.header(wire.TypeBlob, seq)
	p.mu.Unlock()
	if kind == wire.KindStatus && extra != "" {
		v, _ := strconv.Atoi(extra)
		index = uint32(v)
	}
	sealed, err := wire.SealBlob(p.ks, p.priv, hdr, kind, index, job, data)
	if err != nil {
		return err
	}
	id := wire.BlobID(data)
	u := url.URL{Scheme: "http", Host: c.RelayHost, Path: "/p/" + c.ChannelID + "/blob/" + id}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(sealed))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-K2S2-Session", wire.FormatSession(p.session))
	req.Header.Set("X-K2S2-Seq", strconv.FormatUint(seq, 10))
	req.Header.Set("X-K2S2-Kind", kind)
	req.Header.Set("X-K2S2-Index", strconv.FormatUint(uint64(index), 10))
	req.Header.Set("X-K2S2-Job", strconv.FormatUint(uint64(job), 10))
	resp, err := p.hc.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode == 409 {
		// the relay forgot the session (restarted): say hello again, then retry once
		if err := p.sendHello(ctx); err != nil {
			return err
		}
		return fmt.Errorf("relay had no session; hello sent, blob will be retried")
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("relay answered %s for %s blob", resp.Status, kind)
	}
	p.mu.Lock()
	p.lastPub = time.Now()
	if p.transport == "" {
		p.transport = "tcp"
	}
	p.mu.Unlock()
	return nil
}

// ---- the job ----

// trackJob notices a print starting or ending: a new job seq, job_start with what the
// file's header says, the toolpath once, job_end with the outcome.
func (p *Publisher) trackJob(ctx context.Context, snap state.Status) {
	file, st := snap.Job.File, stateName(snap.Job.State)
	p.mu.Lock()
	prevFile, prevState := p.jobFile, p.jobState
	p.jobFile, p.jobState = file, st
	p.mu.Unlock()
	starting := (st == "printing" || st == "paused") && (prevState != "printing" && prevState != "paused" || file != prevFile)
	ending := (prevState == "printing" || prevState == "paused") && st != "printing" && st != "paused"
	if ending && !starting {
		body, _ := json.Marshal(map[string]any{"job": p.job, "state": st})
		if err := p.sendDatagram(ctx, wire.TypeJobEnd, body); err != nil {
			p.src.Log.Printf("share: job_end: %v", err)
		}
		return
	}
	if !starting {
		return
	}
	p.mu.Lock()
	p.job++
	p.hasPath, p.hasCamera, p.lapseSent = false, false, 0
	p.filament, p.model = nil, nil
	p.sent = Sent{}
	p.lastCam, p.lastLapse = time.Time{}, time.Time{}
	c := p.store.Get()
	p.mu.Unlock()
	var path *toolpath.Path
	if file != "" {
		if rc, err := p.src.OpenGcode(file); err == nil {
			path, err = toolpath.Parse(rc, toolpath.Options{MaxSegments: pathMaxSegs})
			rc.Close()
			if err != nil {
				p.src.Log.Printf("share: toolpath: %v", err)
				path = nil
			}
		} else {
			p.src.Log.Printf("share: gcode: %v", err)
		}
	}
	if path != nil {
		fil := make([]Filament, 0, len(path.Colors))
		for i := range path.Colors {
			t := ""
			if i < len(path.Materials) {
				t = path.Materials[i]
			}
			fil = append(fil, Filament{Type: t, Color: path.Colors[i]})
		}
		m := &Model{Layers: path.Layers, HeightMM: float64(path.BBox[5])}
		p.mu.Lock()
		p.filament, p.model = fil, m
		p.mu.Unlock()
	}
	body, _ := json.Marshal(map[string]any{"job": p.job, "model": p.model, "filament": p.filament})
	if err := p.sendDatagram(ctx, wire.TypeJobStart, body); err != nil {
		p.src.Log.Printf("share: job_start: %v", err)
	}
	if path != nil && c.IncludeModel {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if err := path.Encode(gz); err == nil && gz.Close() == nil {
			if err := p.sendBlob(ctx, p.nextSeq(), wire.KindPath, 0, "", buf.Bytes()); err != nil {
				p.src.Log.Printf("share: path blob: %v", err)
			} else {
				p.mu.Lock()
				p.hasPath = true
				p.sent.Path++
				p.mu.Unlock()
				p.announce(ctx, wire.KindPath, 0, buf.Len())
			}
		}
	}
}

func (p *Publisher) announce(ctx context.Context, kind string, n int, size int) {
	body, _ := json.Marshal(map[string]any{"job": p.job, "kind": kind, "n": n, "size": size})
	_ = p.sendDatagram(ctx, wire.TypeBlobReady, body)
}

func (p *Publisher) buildStatus(snap state.Status) Status {
	p.mu.Lock()
	fil, model, hasPath, hasCam, lapse := p.filament, p.model, p.hasPath, p.hasCamera, p.lapseSent
	p.mu.Unlock()
	return Sanitize(snap, fil, model, hasPath, hasCam, lapse)
}

// ---- pictures ----

func (p *Publisher) camGet(ctx context.Context, path string, max int64) ([]byte, int, error) {
	u := "http://" + p.src.CamHost + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, max))
	return b, resp.StatusCode, err
}

func (p *Publisher) sendCamera(ctx context.Context) error {
	b, code, err := p.camGet(ctx, "/snapshot.jpg?w="+strconv.Itoa(camWidth), 400<<10)
	if err != nil {
		return err
	}
	if code != 200 || len(b) < 100 {
		return fmt.Errorf("k2cam snapshot: %d", code)
	}
	if err := p.sendBlob(ctx, p.nextSeq(), wire.KindCamera, 0, "", b); err != nil {
		return err
	}
	p.mu.Lock()
	p.hasCamera = true
	p.sent.Camera++
	p.mu.Unlock()
	return nil
}

// sendLapse asks k2cam how many frames it has and sends the next one not yet sent.
func (p *Publisher) sendLapse(ctx context.Context) error {
	b, code, err := p.camGet(ctx, "/timelapse/frames", 4096)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("k2cam timelapse: %d", code)
	}
	var f struct {
		Frames int `json:"frames"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	p.mu.Lock()
	n := p.lapseSent
	p.mu.Unlock()
	if n >= f.Frames || n >= maxLapse {
		return nil
	}
	img, code, err := p.camGet(ctx, "/timelapse/frame/"+strconv.Itoa(n)+".jpg?w="+strconv.Itoa(camWidth), 400<<10)
	if err != nil {
		return err
	}
	if code != 200 || len(img) < 100 {
		return fmt.Errorf("k2cam frame %d: %d", n, code)
	}
	if err := p.sendBlob(ctx, p.nextSeq(), wire.KindLapse, uint32(n), "", img); err != nil {
		return err
	}
	p.mu.Lock()
	p.lapseSent = n + 1
	p.sent.Lapse++
	p.mu.Unlock()
	p.announce(ctx, wire.KindLapse, n, len(img))
	return nil
}
