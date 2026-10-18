package relay

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
)

// Feed is the ingress: UDP datagrams and TCP blob PUTs on one port. It is the
// only writer of the store. Everything it cannot decrypt, verify or that replays
// an old seq is dropped and counted, never stored.
type Feed struct {
	Store  *Store
	Log    *log.Logger
	LogIPs bool

	udp     net.PacketConn
	Dropped atomic.Uint64 // datagrams and blobs refused, for the health line
}

// ListenAndServe binds UDP and TCP on addr and runs until ctx ends.
func (f *Feed) ListenAndServe(ctx context.Context, addr string) error {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return fmt.Errorf("feed udp: %w", err)
	}
	f.udp = pc
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		pc.Close()
		return fmt.Errorf("feed tcp: %w", err)
	}
	srv := &http.Server{
		Handler:           f.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute, // an 8 MB path over a slow uplink
		IdleTimeout:       30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		pc.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	go f.readUDP(ctx, pc)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (f *Feed) readUDP(ctx context.Context, pc net.PacketConn) {
	buf := make([]byte, 2048)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if n > wire.MaxDatagram {
			f.Dropped.Add(1)
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		f.HandleDatagram(pkt, func(ack []byte) { _, _ = pc.WriteTo(ack, from) })
	}
}

func (f *Feed) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log.Printf(format, args...)
	}
}

// HandleDatagram processes one datagram. reply, when non-nil, sends an ack back
// to whoever sent it; it is called at most once, after the channel lock is
// released. Exported so the demo and tests can feed the listener without a socket.
func (f *Feed) HandleDatagram(pkt []byte, reply func([]byte)) {
	ack, ok := f.datagram(pkt)
	if !ok {
		f.Dropped.Add(1)
	}
	if ack != nil && reply != nil {
		reply(ack)
	}
}

// datagram does the work; it returns an ack to send, if any, and whether the
// packet was accepted.
func (f *Feed) datagram(pkt []byte) ([]byte, bool) {
	hdr, err := wire.ParseHeader(pkt)
	if err != nil || hdr.Type == wire.TypeAck {
		return nil, false
	}
	c := f.Store.get(wire.FormatChannel(hdr.Channel))
	if c == nil {
		return nil, false
	}
	now := f.Store.Now()
	c.mu.Lock()
	defer c.mu.Unlock()

	session := wire.B64.EncodeToString(hdr.Session[:])
	var body, sig []byte
	switch {
	case session == c.Session:
		if hdr.Seq <= c.LastSeq {
			return nil, false // replay
		}
		if _, body, sig, err = wire.OpenDatagram(c.ks, c.pub, pkt); err != nil {
			return nil, false
		}
		c.advance(hdr.Seq)
	case hdr.Type == wire.TypeHello:
		// A new session starts only with a hello whose signature checks out: with
		// the pinned key, or for a channel that has none yet, with the key it carries.
		ks := wire.SessionKey(c.key, hdr.Session)
		if _, body, sig, err = wire.OpenDatagram(ks, c.pub, pkt); err != nil {
			return nil, false
		}
		var hello wire.Hello
		if json.Unmarshal(body, &hello) != nil {
			return nil, false
		}
		pub, err := hello.PublicKey()
		if err != nil {
			return nil, false
		}
		if c.pub == nil {
			if !wire.VerifyDatagram(pub, hdr, body, sig) {
				return nil, false
			}
			c.pub, c.PubKey = pub, hello.PubKey
			f.logf("channel %s: pinned printer key %s", c.ID, hello.PubKey)
		} else if !pub.Equal(c.pub) {
			return nil, false // signed by the pinned key but claims another: refuse
		}
		c.Session, c.ks = session, ks
		c.LastSeq, c.Lost, c.dgrams, c.blobSeqs = hdr.Seq, 0, 0, nil
	default:
		return nil, false // not our session and not a hello
	}

	c.LastSeen = now
	c.Bye = false
	switch hdr.Type {
	case wire.TypeHello:
		// Pinning and the session switch happened above; the repeat every 60 s is
		// just a heartbeat for a listener that restarted.
	case wire.TypeStatus:
		if err := f.acceptStatus(c, body, sig, wire.SignedDatagram(hdr, body)); err != nil {
			return nil, false
		}
	case wire.TypeJobStart:
		var js wire.JobStart
		if json.Unmarshal(body, &js) != nil {
			return nil, false
		}
		f.startJob(c, js.Job)
	case wire.TypeJobEnd:
		var je wire.JobEnd
		if json.Unmarshal(body, &je) != nil || !wire.ValidState(je.State) {
			return nil, false
		}
		c.Ended = je.State
	case wire.TypeBye:
		c.Bye = true
	case wire.TypeBlobReady:
		// Informational: the TCP side already stored it, or will. Nothing to do
		// but note it; a future listener could ask for a resend here.
	default:
		return nil, false
	}
	c.dgrams++
	if err := c.save(); err != nil {
		f.logf("channel %s: save: %v", c.ID, err)
	}
	c.poke()

	var ack []byte
	if hdr.Type == wire.TypeHello || c.dgrams%10 == 0 {
		body, _ := json.Marshal(wire.Ack{Seq: c.LastSeq, Lost: c.Lost})
		ack, _ = wire.SealAck(c.ks, wire.Header{Type: wire.TypeAck, Channel: hdr.Channel, Session: hdr.Session, Seq: c.LastSeq}, body)
	}
	return ack, true
}

// acceptStatus re-applies the allow-list and stores the status. Caller holds c.mu.
func (f *Feed) acceptStatus(c *channel, body, sig, signed []byte) error {
	if len(body) > MaxStatusBytes {
		return wire.ErrTooLarge
	}
	st, err := wire.ParseStatus(body)
	if err != nil {
		return err
	}
	if st.State == "printing" || st.State == "paused" {
		c.Ended = ""
	}
	return c.putStatus(st, sig, signed)
}

// startJob switches the channel to job and clears the previous job's blobs.
// Caller holds c.mu.
func (f *Feed) startJob(c *channel, job uint32) {
	if job != c.Job {
		c.clearJob()
	}
	c.Job = job
	c.Ended = ""
}

// Handler serves PUT /p/{id}/blob/{bid} on the feed port. Nothing else lives there.
func (f *Feed) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /p/{id}/blob/{bid}", f.putBlob)
	return mux
}

func (f *Feed) putBlob(w http.ResponseWriter, r *http.Request) {
	id, bid := r.PathValue("id"), r.PathValue("bid")
	c := f.Store.get(id)
	if c == nil {
		http.Error(w, "no such channel", http.StatusNotFound)
		return
	}
	var hdr wire.Header
	var err error
	if hdr.Channel, err = wire.ParseChannel(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sb, err := wire.B64.DecodeString(r.Header.Get(wire.HeaderSession))
	if err != nil || len(sb) != 16 {
		http.Error(w, "bad "+wire.HeaderSession, http.StatusBadRequest)
		return
	}
	copy(hdr.Session[:], sb)
	if hdr.Seq, err = strconv.ParseUint(r.Header.Get(wire.HeaderSeq), 10, 64); err != nil {
		http.Error(w, "bad "+wire.HeaderSeq, http.StatusBadRequest)
		return
	}
	kind := r.Header.Get(wire.HeaderKind)
	cap, ok := wire.BlobCaps[kind]
	if !ok {
		http.Error(w, "bad "+wire.HeaderKind, http.StatusBadRequest)
		return
	}
	var index, job uint64
	if v := r.Header.Get(wire.HeaderIndex); v != "" {
		if index, err = strconv.ParseUint(v, 10, 32); err != nil || (kind == wire.KindLapse && index > MaxLapseIndex) {
			http.Error(w, "bad "+wire.HeaderIndex, http.StatusBadRequest)
			return
		}
	}
	if job, err = strconv.ParseUint(r.Header.Get(wire.HeaderJob), 10, 32); err != nil {
		http.Error(w, "bad "+wire.HeaderJob, http.StatusBadRequest)
		return
	}
	limit := cap + wire.SigLen + wire.Overhead
	if r.ContentLength > limit {
		http.Error(w, "over the cap", http.StatusRequestEntityTooLarge)
		return
	}

	// Session and key checks first, without the body: a stranger costs one lookup.
	c.mu.Lock()
	session := wire.B64.EncodeToString(hdr.Session[:])
	ks, pub := c.ks, c.pub
	known := session == c.Session && pub != nil
	c.mu.Unlock()
	if !known {
		http.Error(w, "unknown session: send a hello first", http.StatusConflict)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "over the cap", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "read: "+err.Error(), http.StatusBadRequest)
		}
		return
	}
	data, sig, err := wire.OpenBlob(ks, pub, hdr, kind, uint32(index), uint32(job), body)
	if err != nil {
		f.Dropped.Add(1)
		http.Error(w, "bad seal or signature", http.StatusUnauthorized)
		return
	}
	if wire.BlobID(data) != bid {
		http.Error(w, "blob id does not match the content", http.StatusBadRequest)
		return
	}
	if kind == wire.KindStatus {
		if err := f.statusBlob(c, hdr, kind, uint32(index), uint32(job), data, sig, session); err != nil {
			f.Dropped.Add(1)
			http.Error(w, err.Error(), statusCode(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := f.storeBlob(c, hdr, kind, uint32(index), uint32(job), data, sig, session); err != nil {
		f.Dropped.Add(1)
		http.Error(w, err.Error(), statusCode(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errReplay = errors.New("replay")

func statusCode(err error) int {
	switch {
	case errors.Is(err, ErrTooLarge), errors.Is(err, wire.ErrTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, errReplay), errors.Is(err, wire.ErrSeal), errors.Is(err, wire.ErrSignature):
		return http.StatusUnauthorized
	case errors.Is(err, errSession):
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

var errSession = errors.New("unknown session: send a hello first")

// statusBlob is the TCP fallback for a status datagram: same body, same rules,
// counted on the shared seq like a datagram.
func (f *Feed) statusBlob(c *channel, hdr wire.Header, kind string, index, job uint32, data, sig []byte, session string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session != c.Session {
		return errSession
	}
	if hdr.Seq <= c.LastSeq {
		return errReplay
	}
	if err := f.acceptStatus(c, data, sig, wire.SignedBlob(hdr, kind, index, job, data)); err != nil {
		return err
	}
	c.advance(hdr.Seq)
	c.LastSeen = f.Store.Now()
	c.Bye = false
	if err := c.save(); err != nil {
		f.logf("channel %s: save: %v", c.ID, err)
	}
	c.poke()
	return nil
}

// storeBlob files a picture or the path. Blobs share the seq counter with the
// datagrams but arrive later (an 8 MB path takes a while), so "seq <= last" would
// refuse most of them: the replay rule for a blob is instead that it must be newer
// than the blob it replaces, which is exactly what a replay would violate.
func (f *Feed) storeBlob(c *channel, hdr wire.Header, kind string, index, job uint32, data, sig []byte, session string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session != c.Session {
		return errSession
	}
	switch {
	case job < c.Job:
		return nil // an older job's picture: dropped, and the sender need not retry
	case job > c.Job:
		f.startJob(c, job) // the job_start datagram was lost; the blob says what it is
	}
	if old, ok := c.readMeta(kind, index); ok && old.Session == session && hdr.Seq <= old.Seq {
		return errReplay
	}
	m := blobMeta{
		Sig:     wire.B64.EncodeToString(sig),
		Session: session,
		Seq:     hdr.Seq,
		Kind:    kind,
		Index:   index,
		Job:     job,
		Size:    int64(len(data)),
		ETag:    etagOf(data),
		Gzip:    len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b,
	}
	if err := f.Store.putBlob(c, kind, index, m, data); err != nil {
		return err
	}
	c.sawBlob(hdr.Seq)
	c.LastSeen = f.Store.Now()
	if err := c.save(); err != nil {
		f.logf("channel %s: save: %v", c.ID, err)
	}
	c.poke()
	return nil
}

// pinnedKey is for the demo and tests.
func (f *Feed) pinnedKey(id string) ed25519.PublicKey {
	c := f.Store.get(id)
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pub
}
