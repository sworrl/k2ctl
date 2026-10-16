// Package camera pulls still frames out of the K2's WebRTC camera.
//
// The printer only offers H.264 over WebRTC (video service on :8000, one HTTP round trip,
// non-trickle). There is no snapshot URL. So this package keeps a WebRTC session open,
// buffers the current group of pictures (everything since the last IDR frame), and on
// request hands that GOP to ffmpeg, which decodes it and encodes the newest frame as JPEG.
package camera

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/samplebuilder"
)

// Frame is one decoded still.
type Frame struct {
	JPEG   []byte    `json:"-"`
	At     time.Time `json:"at"`     // when the newest access unit in it arrived
	Width  int       `json:"width"`  // 0 if unknown
	Height int       `json:"height"` // 0 if unknown
	Bytes  int       `json:"bytes"`  // JPEG size
	Frames int       `json:"frames"` // access units decoded to reach it (GOP length)
	Stale  bool      `json:"stale"`  // stream not live, frame is from the last good GOP
	Source string    `json:"source"` // "webrtc"
}

// Grabber holds one WebRTC session to the printer and the current GOP.
type Grabber struct {
	SignalURL string // http://<printer>:8000/call/webrtc_local
	FFmpeg    string // ffmpeg binary; "" means look it up on PATH
	MaxWidth  int    // scale stills down to this width (0 = native 1280)
	Quality   int    // ffmpeg -q:v, 2 (best) .. 31; 0 means 4
	Log       *log.Logger

	mu        sync.Mutex
	sps, pps  []byte   // latest parameter sets, Annex-B with start code
	gop       [][]byte // access units since the last IDR, Annex-B
	gopBytes  int
	lastAU    time.Time
	connected bool
	pli       func() // asks the printer for a fresh keyframe

	cacheMu sync.Mutex
	cache   *Frame
}

const maxGOPBytes = 16 << 20

// Run keeps a session up until ctx ends, reconnecting with backoff.
func (g *Grabber) Run(ctx context.Context) {
	delay := 2 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := g.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			delay = 2 * time.Second
		}
		g.logf("camera: session ended: %v (retry in %s)", err, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}

func (g *Grabber) logf(f string, a ...any) {
	if g.Log != nil {
		g.Log.Printf(f, a...)
	}
}

// Live reports whether access units arrived in the last few seconds.
func (g *Grabber) Live() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.connected && time.Since(g.lastAU) < 5*time.Second
}

func (g *Grabber) session(ctx context.Context) error {
	me := &webrtc.MediaEngine{}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
			SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
			RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}},
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return err
	}
	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICECredentials(randToken(4), randToken(24))
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{BundlePolicy: webrtc.BundlePolicyMaxBundle})
	if err != nil {
		return err
	}
	defer pc.Close()
	// One receive-only H.264 video transceiver, IPv4 UDP only, Chrome-sized ICE credentials.
	// The offer itself is reshaped for the printer in browserish().
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return err
	}

	done := make(chan error, 1)
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateConnected:
			g.logf("camera: connected")
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected:
			select {
			case done <- fmt.Errorf("peer connection %s", s):
			default:
			}
		}
	})
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		g.mu.Lock()
		g.connected = true
		g.pli = func() {
			_ = pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(tr.SSRC())}})
		}
		g.mu.Unlock()
		g.pli()
		err := g.readTrack(tr)
		select {
		case done <- fmt.Errorf("track: %w", err):
		default:
		}
	})
	defer func() {
		g.mu.Lock()
		g.connected, g.pli = false, nil
		g.mu.Unlock()
	}()

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	answer, err := g.signal(ctx, *pc.LocalDescription())
	if err != nil {
		return err
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// signal does the printer's one-shot exchange: base64(JSON offer) as text/plain in,
// base64(JSON answer) out.
func (g *Grabber) signal(ctx context.Context, offer webrtc.SessionDescription) (webrtc.SessionDescription, error) {
	raw, _ := json.Marshal(map[string]string{"type": "offer", "sdp": browserish(offer.SDP)})
	req, _ := http.NewRequestWithContext(ctx, "POST", g.SignalURL, bytes.NewBufferString(base64.StdEncoding.EncodeToString(raw)))
	req.Header.Set("Content-Type", "text/plain")
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return webrtc.SessionDescription{}, fmt.Errorf("signaling: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	dec, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(b)))
	if err != nil {
		return webrtc.SessionDescription{}, fmt.Errorf("signaling: reply is not base64 (%d bytes)", len(b))
	}
	var ans webrtc.SessionDescription
	if err := json.Unmarshal(dec, &ans); err != nil || ans.SDP == "" {
		return webrtc.SessionDescription{}, errors.New("signaling: no answer in reply")
	}
	ans.Type = webrtc.SDPTypeAnswer
	return ans, nil
}

func (g *Grabber) readTrack(tr *webrtc.TrackRemote) error {
	sb := samplebuilder.New(256, &codecs.H264Packet{}, tr.Codec().ClockRate)
	for {
		pkt, _, err := tr.ReadRTP()
		if err != nil {
			return err
		}
		sb.Push(pkt)
		for s := sb.Pop(); s != nil; s = sb.Pop() {
			g.addAU(s.Data)
		}
	}
}

// addAU files one Annex-B access unit: parameter sets are remembered, an IDR starts a
// new GOP, anything else is appended to the current one.
func (g *Grabber) addAU(au []byte) {
	idr := false
	var sps, pps []byte
	forEachNAL(au, func(nal []byte) {
		if len(nal) == 0 {
			return
		}
		switch nal[0] & 0x1f {
		case 5:
			idr = true
		case 7:
			sps = withStart(nal)
		case 8:
			pps = withStart(nal)
		}
	})
	g.mu.Lock()
	defer g.mu.Unlock()
	if sps != nil {
		g.sps = sps
	}
	if pps != nil {
		g.pps = pps
	}
	if idr {
		g.gop, g.gopBytes = nil, 0
	} else if len(g.gop) == 0 {
		return // no keyframe yet, nothing decodable
	}
	if g.gopBytes+len(au) > maxGOPBytes {
		// Very long GOP: ask for a fresh keyframe and stop growing until it lands.
		if g.pli != nil {
			go g.pli()
		}
		return
	}
	g.gop = append(g.gop, append([]byte(nil), au...))
	g.gopBytes += len(au)
	g.lastAU = time.Now()
}

func withStart(nal []byte) []byte {
	return append([]byte{0, 0, 0, 1}, nal...)
}

// forEachNAL walks the NAL units of an Annex-B buffer.
func forEachNAL(b []byte, fn func([]byte)) {
	i, start := 0, -1
	for i+3 <= len(b) {
		sc := 0
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			sc = 3
		} else if i+4 <= len(b) && b[i] == 0 && b[i+1] == 0 && b[i+2] == 0 && b[i+3] == 1 {
			sc = 4
		}
		if sc == 0 {
			i++
			continue
		}
		if start >= 0 {
			fn(b[start:i])
		}
		i += sc
		start = i
	}
	if start >= 0 && start < len(b) {
		fn(b[start:])
	}
}

// Snapshot returns the newest frame as JPEG. Frames younger than maxAge are served
// from cache, so several clients polling at once cost one decode.
func (g *Grabber) Snapshot(ctx context.Context, maxAge time.Duration) (*Frame, error) {
	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	if c := g.cache; c != nil && time.Since(c.At) < maxAge {
		return c, nil
	}
	g.mu.Lock()
	gop := g.gop
	sps, pps, at := g.sps, g.pps, g.lastAU
	live := g.connected && time.Since(g.lastAU) < 5*time.Second
	g.mu.Unlock()
	if len(gop) == 0 {
		if c := g.cache; c != nil {
			s := *c
			s.Stale = true
			return &s, nil
		}
		return nil, errors.New("camera: no keyframe received yet")
	}
	var es bytes.Buffer
	es.Write(sps)
	es.Write(pps)
	for _, au := range gop {
		es.Write(au)
	}
	jpg, err := g.decodeLast(ctx, es.Bytes(), len(gop))
	if err != nil {
		return nil, err
	}
	f := &Frame{JPEG: jpg, At: at, Bytes: len(jpg), Frames: len(gop), Stale: !live, Source: "webrtc"}
	f.Width, f.Height = jpegSize(jpg)
	g.cache = f
	return f, nil
}

func (g *Grabber) decodeLast(ctx context.Context, es []byte, n int) ([]byte, error) {
	bin := g.FFmpeg
	if bin == "" {
		p, err := exec.LookPath("ffmpeg")
		if err != nil {
			return nil, errors.New("camera: ffmpeg not found (install it or pass -ffmpeg)")
		}
		bin = p
	}
	q := g.Quality
	if q == 0 {
		q = 4
	}
	vf := "select=gte(n\\," + strconv.Itoa(n-1) + ")"
	if g.MaxWidth > 0 {
		vf += ",scale='min(" + strconv.Itoa(g.MaxWidth) + "\\,iw)':-2"
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "-hide_banner", "-loglevel", "error",
		"-f", "h264", "-i", "pipe:0", "-vf", vf, "-frames:v", "1", "-q:v", strconv.Itoa(q),
		"-f", "image2", "-c:v", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(es)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("camera: ffmpeg: %v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	if out.Len() < 100 {
		return nil, fmt.Errorf("camera: ffmpeg produced no frame: %s", bytes.TrimSpace(stderr.Bytes()))
	}
	return out.Bytes(), nil
}

// jpegSize reads width and height from the first SOF marker.
func jpegSize(b []byte) (int, int) {
	for i := 2; i+9 < len(b); {
		if b[i] != 0xff {
			return 0, 0
		}
		m := b[i+1]
		l := int(b[i+2])<<8 | int(b[i+3])
		if m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc {
			return int(b[i+7])<<8 | int(b[i+8]), int(b[i+5])<<8 | int(b[i+6])
		}
		i += 2 + l
	}
	return 0, 0
}

// randToken returns n ICE-safe random characters.
func randToken(n int) string {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alpha[int(b[i])%len(alpha)]
	}
	return string(b)
}

// browserish rewrites pion's offer into the shape Chrome sends. The printer's WebRTC stack
// (libpeer, "cname:pear") answers pion's own offer but then never runs its side of ICE, so
// DTLS never starts (checked 2026-10-15). With component-1 candidates only, Chrome's
// trailing candidate fields and ice-options it connects at once.
func browserish(sdp string) string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(sdp, "\r\n"), "\r\n") {
		if strings.HasPrefix(l, "a=candidate:") {
			f := strings.Fields(l)
			if len(f) < 8 || f[1] != "1" {
				continue
			}
			l += " generation 0 network-cost 999"
		}
		if l == "a=end-of-candidates" {
			continue
		}
		out = append(out, l)
		if strings.HasPrefix(l, "a=ice-pwd:") {
			out = append(out, "a=ice-options:trickle")
		}
	}
	return strings.Join(out, "\r\n") + "\r\n"
}
