// Package rtspsrv serves the camera over RTSP (RFC 2326 / RFC 6184) for recorders, VLC,
// Home Assistant, OrcaSlicer and ffmpeg. Any path works (rtsp://printer:8554/live).
package rtspsrv

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"log"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
	"github.com/bluenviron/gortsplib/v4/pkg/description"
	"github.com/bluenviron/gortsplib/v4/pkg/format"
	"github.com/bluenviron/gortsplib/v4/pkg/format/rtph264"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// Config for the RTSP server.
type Config struct {
	Address        string // ":8554"
	UDPRTPAddress  string // "" disables UDP transport (TCP interleaved only)
	UDPRTCPAddress string
}

// Server publishes hub frames to RTSP readers.
type Server struct {
	cfg Config
	hub *hub.Hub
	srv *gortsplib.Server

	mu      sync.RWMutex
	stream  *gortsplib.ServerStream
	media   *description.Media
	enc     *rtph264.Encoder
	sps     []byte
	pps     []byte
	rmu     sync.Mutex // readers only; never held with mu
	readers map[*gortsplib.ServerSession]struct{}
	base    time.Time
	rtpBase uint32
}

// New creates the server; Start opens the ports.
func New(cfg Config, h *hub.Hub) *Server {
	return &Server{cfg: cfg, hub: h, readers: map[*gortsplib.ServerSession]struct{}{}}
}

// Start listens and runs until ctx ends.
func (s *Server) Start(ctx context.Context) error {
	s.srv = &gortsplib.Server{
		Handler:        s,
		RTSPAddress:    s.cfg.Address,
		UDPRTPAddress:  s.cfg.UDPRTPAddress,
		UDPRTCPAddress: s.cfg.UDPRTCPAddress,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
	}
	if err := s.srv.Start(); err != nil {
		return err
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	s.rtpBase = binary.BigEndian.Uint32(b[:])
	s.base = time.Now()
	go s.run(ctx)
	return nil
}

// Readers returns the number of playing sessions.
func (s *Server) Readers() int {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return len(s.readers)
}

func (s *Server) run(ctx context.Context) {
	sub := s.hub.Subscribe(60)
	defer s.hub.Unsubscribe(sub)
	defer func() {
		s.mu.Lock()
		if s.stream != nil {
			s.stream.Close()
			s.stream = nil
		}
		s.mu.Unlock()
		s.srv.Close()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-sub.C:
			s.write(f)
		}
	}
}

// ensureStream (re)creates the stream when the parameter sets change, so DESCRIBE always
// carries the current sprop-parameter-sets.
// The old stream is returned for the caller to close after releasing mu.
func (s *Server) ensureStream(sps, pps []byte) (old *gortsplib.ServerStream) {
	if s.stream != nil && string(sps) == string(s.sps) && string(pps) == string(s.pps) {
		return nil
	}
	old, s.stream = s.stream, nil // readers of the old stream reconnect
	forma := &format.H264{PayloadTyp: 96, PacketizationMode: 1, SPS: sps, PPS: pps}
	media := &description.Media{Type: description.MediaTypeVideo, Formats: []format.Format{forma}}
	st := &gortsplib.ServerStream{Server: s.srv, Desc: &description.Session{Medias: []*description.Media{media}}}
	if err := st.Initialize(); err != nil {
		log.Printf("rtsp: stream: %v", err)
		return old
	}
	enc, err := forma.CreateEncoder()
	if err != nil {
		st.Close()
		log.Printf("rtsp: encoder: %v", err)
		return old
	}
	s.stream, s.media, s.enc = st, media, enc
	s.sps, s.pps = append([]byte(nil), sps...), append([]byte(nil), pps...)
	return old
}

func (s *Server) write(f *hub.Frame) {
	var old *gortsplib.ServerStream
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if old != nil {
			old.Close()
		}
	}()
	if f.Key {
		if sps, pps := h264x.ParamSets(f.NALUs); sps != nil && pps != nil {
			old = s.ensureStream(sps, pps)
		}
	}
	if s.stream == nil {
		return
	}
	pkts, err := s.enc.Encode(f.NALUs)
	if err != nil {
		return
	}
	ts := s.rtpBase + uint32(f.Time.Sub(s.base).Seconds()*90000)
	for _, p := range pkts {
		p.Timestamp = ts
		_ = s.stream.WritePacketRTPWithNTP(s.media, p, f.Time)
	}
}

func (s *Server) current() *gortsplib.ServerStream {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stream
}

// OnDescribe implements gortsplib.ServerHandlerOnDescribe.
func (s *Server) OnDescribe(_ *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	st := s.current()
	if st == nil {
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, st, nil
}

// OnSetup implements gortsplib.ServerHandlerOnSetup.
func (s *Server) OnSetup(_ *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	st := s.current()
	if st == nil {
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, st, nil
}

// OnPlay implements gortsplib.ServerHandlerOnPlay.
func (s *Server) OnPlay(ctx *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	s.rmu.Lock()
	s.readers[ctx.Session] = struct{}{}
	s.rmu.Unlock()
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// OnSessionClose implements gortsplib.ServerHandlerOnSessionClose.
func (s *Server) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	s.rmu.Lock()
	delete(s.readers, ctx.Session)
	s.rmu.Unlock()
}
