// Package webrtcsrv serves the camera over WebRTC: the stock-compatible signaling
// (POST /call/webrtc_local, base64 JSON offer/answer, camera-ai.md section 4) and WHEP.
//
// Every session is owned by the server and is closed on any of: ICE/DTLS failure, peer
// close, no connection within ConnectTimeout, the HTTP client asking (WHEP DELETE), or
// shutdown. That is the fix for the stock streamer's leak of sessions whose ICE never
// started (camera-ai.md section 9, bug 2).
package webrtcsrv

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// Config for the WebRTC side.
type Config struct {
	MaxSessions    int
	ConnectTimeout time.Duration // offer answered -> connected, else the session is freed
	UDPPortMin     uint16        // 0 = any ephemeral port
	UDPPortMax     uint16
	// MDNS lets the ICE agent resolve remote .local candidates. Off by default: binding
	// multicast port 5353 next to the stock mdns daemon is not needed, because a browser
	// that hides its address behind .local still reaches our real host candidates and we
	// learn its address from its checks (peer-reflexive).
	MDNS bool
	// Interfaces, when set, limits host candidates to these interface names.
	Interfaces []string
	// IncludeLoopback adds 127.0.0.1 candidates (tests).
	IncludeLoopback bool
	// NAT1To1IPs, when set, replaces host candidate addresses (port-forward setups).
	NAT1To1IPs []string
}

// SessionInfo is one session for /status.
type SessionInfo struct {
	ID        uint64    `json:"id"`
	Kind      string    `json:"kind"` // compat or whep
	Remote    string    `json:"remote"`
	State     string    `json:"state"`
	Created   time.Time `json:"created"`
	Connected bool      `json:"connected"`
	Codec     string    `json:"codec,omitempty"`
	Frames    uint64    `json:"frames"`
	Dropped   uint64    `json:"dropped"`
}

// Stats are totals since start.
type Stats struct {
	Active    int    `json:"active"`
	Total     uint64 `json:"total"`
	Closed    uint64 `json:"closed"`
	TimedOut  uint64 `json:"timed_out"`
	Failed    uint64 `json:"failed"`
	Rejected  uint64 `json:"rejected"`
	BadOffers uint64 `json:"bad_offers"`
}

// Server owns all WebRTC sessions.
type Server struct {
	cfg Config
	hub *hub.Hub
	api *webrtc.API

	mu       sync.Mutex
	sessions map[uint64]*session
	nextID   uint64
	stats    Stats
	closed   bool
	wg       sync.WaitGroup
}

type session struct {
	id      uint64
	kind    string
	remote  string
	created time.Time
	pc      *webrtc.PeerConnection
	track   *webrtc.TrackLocalStaticSample
	srv     *Server

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
	timer  *time.Timer

	mu        sync.Mutex
	state     string
	connected bool
	codec     string
	frames    uint64
	sub       *hub.Sub
}

// H.264 variants we answer to. The camera sends Main profile; Main is preferred when the
// offer has it. Offers that only list Baseline/High still get the stream (every common
// decoder plays Main), with the offer's own profile echoed (RFC 6184 symmetric use).
var h264Variants = []struct {
	pt   webrtc.PayloadType
	fmtp string
}{
	{102, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f"},
	{96, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"},
	{97, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f"},
	{98, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640c1f"},
	{99, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f"},
	{103, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=4d001f"},
	{104, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42e01f"},
	{105, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42001f"},
	{106, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=640c1f"},
	{107, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=64001f"},
}

// New builds the server. h is the frame source.
func New(cfg Config, h *hub.Hub) (*Server, error) {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 8
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 15 * time.Second
	}
	me := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	for _, v := range h264Variants {
		err := me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: v.fmtp, RTCPFeedback: fb},
			PayloadType:        v.pt,
		}, webrtc.RTPCodecTypeVideo)
		if err != nil {
			return nil, err
		}
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}

	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICETimeouts(5*time.Second, 10*time.Second, 2*time.Second)
	if cfg.MDNS {
		se.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	} else {
		se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	}
	if cfg.UDPPortMin > 0 && cfg.UDPPortMax >= cfg.UDPPortMin {
		if err := se.SetEphemeralUDPPortRange(cfg.UDPPortMin, cfg.UDPPortMax); err != nil {
			return nil, err
		}
	}
	if len(cfg.Interfaces) > 0 {
		allow := map[string]bool{}
		for _, n := range cfg.Interfaces {
			allow[n] = true
		}
		se.SetInterfaceFilter(func(name string) bool { return allow[name] })
	}
	if cfg.IncludeLoopback {
		se.SetIncludeLoopbackCandidate(true)
	}
	if len(cfg.NAT1To1IPs) > 0 {
		se.SetNAT1To1IPs(cfg.NAT1To1IPs, webrtc.ICECandidateTypeHost)
	}

	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	return &Server{cfg: cfg, hub: h, api: api, sessions: map[uint64]*session{}}, nil
}

// ErrBusy means MaxSessions are connected.
var ErrBusy = errors.New("too many camera sessions")

// Answer creates a session for offer and returns the complete answer (all candidates
// included, no trickle).
func (s *Server) Answer(ctx context.Context, kind, remote, offer string) (uint64, string, error) {
	if ip := net.ParseIP(remote); ip != nil && !ip.IsLoopback() {
		offer = rewriteMDNSCandidates(offer, remote)
	}
	norm, err := normalizeOffer(offer)
	if err != nil {
		s.count(func(st *Stats) { st.BadOffers++ })
		return 0, "", err
	}
	if err := s.makeRoom(); err != nil {
		s.count(func(st *Stats) { st.Rejected++ })
		return 0, "", err
	}

	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return 0, "", err
	}
	sess := &session{kind: kind, remote: remote, created: time.Now(), pc: pc, srv: s, state: "new"}
	sess.ctx, sess.cancel = context.WithCancel(context.Background())

	// register first, so every exit path below frees it through close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		sess.cancel()
		_ = pc.Close()
		return 0, "", errors.New("shutting down")
	}
	s.nextID++
	sess.id = s.nextID
	s.sessions[sess.id] = sess
	s.stats.Total++
	s.wg.Add(1)
	s.mu.Unlock()

	sess.timer = time.AfterFunc(s.cfg.ConnectTimeout, func() {
		sess.mu.Lock()
		c := sess.connected
		sess.mu.Unlock()
		if !c {
			s.count(func(st *Stats) { st.TimedOut++ })
			sess.close("connect timeout")
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		sess.mu.Lock()
		sess.state = st.String()
		first := st == webrtc.PeerConnectionStateConnected && !sess.connected
		if first {
			sess.connected = true
		}
		sess.mu.Unlock()
		switch st {
		case webrtc.PeerConnectionStateConnected:
			if first {
				sess.timer.Stop()
				go sess.pump()
			}
		case webrtc.PeerConnectionStateFailed:
			s.count(func(st *Stats) { st.Failed++ })
			go sess.close("failed")
		case webrtc.PeerConnectionStateClosed:
			go sess.close("closed")
		}
		// Disconnected: ICE may still recover; if not it reports Failed after its
		// failed timeout (10 s), which closes the session.
	})

	fail := func(e error) (uint64, string, error) {
		s.count(func(st *Stats) { st.BadOffers++ })
		sess.close("setup error: " + e.Error())
		return 0, "", e
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: norm}); err != nil {
		return fail(fmt.Errorf("offer rejected: %w", err))
	}
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Variants[0].fmtp,
	}, "video", "k2cam")
	if err != nil {
		return fail(err)
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return fail(fmt.Errorf("offer has no usable video: %w", err))
	}
	sess.track = track
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(fmt.Errorf("no common H.264 format: %w", err))
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	local := pc.LocalDescription()
	if local == nil {
		return fail(errors.New("no local description"))
	}
	if p := sender.GetParameters(); len(p.Codecs) > 0 {
		sess.mu.Lock()
		sess.codec = p.Codecs[0].MimeType + " " + p.Codecs[0].SDPFmtpLine
		sess.mu.Unlock()
	}

	// RTCP (NACK, PLI, receiver reports) must be read for the interceptors to work.
	// Read fails once the peer connection is closed, which ends this goroutine.
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	log.Printf("webrtc: session %d (%s) from %s answered", sess.id, kind, remote)
	return sess.id, local.SDP, nil
}

// makeRoom frees the oldest never-connected session when at the limit; if all are
// connected viewers, the new one is refused.
func (s *Server) makeRoom() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("shutting down")
	}
	if len(s.sessions) < s.cfg.MaxSessions {
		s.mu.Unlock()
		return nil
	}
	var victim *session
	for _, x := range s.sessions {
		x.mu.Lock()
		c := x.connected
		x.mu.Unlock()
		if !c && (victim == nil || x.created.Before(victim.created)) {
			victim = x
		}
	}
	s.mu.Unlock()
	if victim == nil {
		return ErrBusy
	}
	victim.close("evicted")
	return nil
}

func (s *Server) count(f func(*Stats)) {
	s.mu.Lock()
	f(&s.stats)
	s.mu.Unlock()
}

// pump sends camera frames to the peer until the session ends.
func (sess *session) pump() {
	sub := sess.srv.hub.Subscribe(60)
	sess.mu.Lock()
	sess.sub = sub
	sess.mu.Unlock()
	defer sess.srv.hub.Unsubscribe(sub)
	for {
		select {
		case <-sess.ctx.Done():
			return
		case f := <-sub.C:
			if err := sess.track.WriteSample(media.Sample{Data: f.AnnexB(), Duration: f.Duration}); err != nil {
				if errors.Is(err, io.ErrClosedPipe) {
					return
				}
			}
			sess.mu.Lock()
			sess.frames++
			sess.mu.Unlock()
		}
	}
}

func (sess *session) close(reason string) {
	sess.once.Do(func() {
		if sess.timer != nil {
			sess.timer.Stop()
		}
		sess.cancel()
		_ = sess.pc.Close()
		s := sess.srv
		s.mu.Lock()
		if _, ok := s.sessions[sess.id]; ok {
			delete(s.sessions, sess.id)
			s.stats.Closed++
			s.wg.Done()
		}
		s.mu.Unlock()
		log.Printf("webrtc: session %d closed (%s)", sess.id, reason)
	})
}

// CloseSession ends one session (WHEP DELETE). It reports whether it existed.
func (s *Server) CloseSession(id uint64) bool {
	s.mu.Lock()
	sess := s.sessions[id]
	s.mu.Unlock()
	if sess == nil {
		return false
	}
	sess.close("closed by client")
	return true
}

// Sessions lists live sessions.
func (s *Server) Sessions() []SessionInfo {
	s.mu.Lock()
	list := make([]*session, 0, len(s.sessions))
	for _, x := range s.sessions {
		list = append(list, x)
	}
	s.mu.Unlock()
	out := make([]SessionInfo, 0, len(list))
	for _, x := range list {
		x.mu.Lock()
		si := SessionInfo{ID: x.id, Kind: x.kind, Remote: x.remote, State: x.state, Created: x.created, Connected: x.connected, Codec: x.codec, Frames: x.frames}
		if x.sub != nil {
			si.Dropped = x.sub.Dropped()
		}
		x.mu.Unlock()
		out = append(out, si)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Stats returns counters.
func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats
	st.Active = len(s.sessions)
	return st
}

// Close ends every session and waits for them.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	list := make([]*session, 0, len(s.sessions))
	for _, x := range s.sessions {
		list = append(list, x)
	}
	s.mu.Unlock()
	for _, x := range list {
		x.close("shutdown")
	}
	s.wg.Wait()
}

// --- HTTP handlers ---

const maxOfferBytes = 128 << 10

type sdpJSON struct {
	Type string `json:"type"`
	SDP  string `json:"sdp"`
}

// HandleCompat serves POST /call/webrtc_local: body is base64 of {"type":"offer","sdp":...},
// reply is base64 of {"type":"answer","sdp":...} (text/plain). A raw JSON body is also
// accepted and answered with raw JSON.
func (s *Server) HandleCompat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
		http.Error(w, "POST an offer", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxOfferBytes+1))
	if err != nil || len(body) > maxOfferBytes {
		http.Error(w, "offer too large or unreadable", http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(string(body))
	jsonMode := strings.HasPrefix(raw, "{")
	var js []byte
	if jsonMode {
		js = []byte(raw)
	} else {
		js, err = decodeB64(raw)
		if err != nil {
			s.count(func(st *Stats) { st.BadOffers++ })
			http.Error(w, "body is not base64", http.StatusBadRequest)
			return
		}
	}
	var offer sdpJSON
	if err := json.Unmarshal(js, &offer); err != nil || offer.SDP == "" {
		s.count(func(st *Stats) { st.BadOffers++ })
		http.Error(w, `body must be {"type":"offer","sdp":"..."}`, http.StatusBadRequest)
		return
	}
	if offer.Type != "" && offer.Type != "offer" {
		s.count(func(st *Stats) { st.BadOffers++ })
		http.Error(w, "type must be offer", http.StatusBadRequest)
		return
	}
	_, answer, err := s.Answer(r.Context(), "compat", remoteHost(r), offer.SDP)
	if err != nil {
		writeAnswerErr(w, err)
		return
	}
	out, _ := json.Marshal(sdpJSON{Type: "answer", SDP: answer})
	if jsonMode {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString(out))
}

// HandleWHEP serves POST /whep (application/sdp offer -> 201 answer) and
// DELETE /whep/<id> (draft-ietf-wish-whep).
func (s *Server) HandleWHEP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, maxOfferBytes+1))
		if err != nil || len(body) > maxOfferBytes {
			http.Error(w, "offer too large or unreadable", http.StatusBadRequest)
			return
		}
		id, answer, err := s.Answer(r.Context(), "whep", remoteHost(r), string(body))
		if err != nil {
			writeAnswerErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/sdp")
		w.Header().Set("Location", fmt.Sprintf("/whep/%d", id))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, answer)
	case http.MethodDelete:
		var id uint64
		if _, err := fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/whep/"), "%d", &id); err != nil || !s.CloseSession(id) {
			http.Error(w, "no such session", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func writeAnswerErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBusy):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, errNoH264), strings.HasPrefix(err.Error(), "offer"), strings.HasPrefix(err.Error(), "no common"):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func decodeB64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("bad base64")
}

func remoteHost(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
