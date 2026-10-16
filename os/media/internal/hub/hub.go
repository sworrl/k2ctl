// Package hub fans camera access units out to every consumer (WebRTC sessions, RTSP,
// HTTP stream, snapshot, timelapse). Slow consumers never stall the camera: a full
// subscriber queue drops frames and that subscriber then waits for the next keyframe.
package hub

import (
	"context"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
)

// Frame is one H.264 access unit. Keyframes always carry SPS and PPS.
type Frame struct {
	NALUs    [][]byte
	Key      bool
	Time     time.Time     // when it was dequeued from the camera
	Duration time.Duration // time since the previous frame (clamped)
	Seq      uint64
	Gen      uint64 // camera generation: bumps every time the camera (re)starts
}

// Size returns the payload size in bytes.
func (f *Frame) Size() int {
	n := 0
	for _, u := range f.NALUs {
		n += len(u)
	}
	return n
}

// AnnexB returns the frame as an Annex-B byte stream.
func (f *Frame) AnnexB() []byte { return h264x.JoinAnnexB(f.NALUs) }

const (
	maxGOPFrames = 120
	maxGOPBytes  = 4 << 20
)

// Sub is one consumer.
type Sub struct {
	C       chan *Frame
	waitKey bool
	dropped uint64
}

// Dropped returns how many frames this subscriber lost to a full queue.
func (s *Sub) Dropped() uint64 { return s.dropped }

// Hub is safe for concurrent use.
type Hub struct {
	mu       sync.Mutex
	subs     map[*Sub]struct{}
	gop      []*Frame // frames since the last keyframe, keyframe first
	gopBytes int
	sps, pps []byte
	lastKey  *Frame
	last     *Frame
	seq      uint64
	gen      uint64
	lastTime time.Time
	frames   uint64
	bytes    uint64
	keyWait  []chan *Frame
}

// New returns an empty hub.
func New() *Hub { return &Hub{subs: map[*Sub]struct{}{}} }

// NewGeneration marks a camera (re)start. Cached frames from the old run are dropped,
// because their parameter sets may not match the new stream.
func (h *Hub) NewGeneration() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gen++
	h.gop = nil
	h.gopBytes = 0
	h.lastKey = nil
	h.last = nil
	h.lastTime = time.Time{}
	for s := range h.subs {
		s.waitKey = true
	}
	return h.gen
}

// Publish hands one access unit to the hub. The NAL slices must not be reused by the
// caller afterwards (copy capture buffers first). Units without picture data only update
// the cached parameter sets.
func (h *Hub) Publish(au [][]byte, now time.Time) *Frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sps, pps := h264x.ParamSets(au); sps != nil || pps != nil {
		if sps != nil {
			h.sps = sps
		}
		if pps != nil {
			h.pps = pps
		}
	}
	if !h264x.HasVCL(au) {
		return nil
	}
	key := h264x.HasIDR(au)
	if key {
		au = h264x.WithParamSets(au, h.sps, h.pps)
	}
	dur := time.Second / 15
	if !h.lastTime.IsZero() {
		dur = now.Sub(h.lastTime)
		if dur < time.Second/120 {
			dur = time.Second / 120
		}
		if dur > time.Second {
			dur = time.Second
		}
	}
	h.lastTime = now
	h.seq++
	f := &Frame{NALUs: au, Key: key, Time: now, Duration: dur, Seq: h.seq, Gen: h.gen}
	h.frames++
	h.bytes += uint64(f.Size())
	h.last = f

	if key {
		h.lastKey = f
		h.gop = h.gop[:0]
		h.gopBytes = 0
		for _, w := range h.keyWait {
			w <- f
			close(w)
		}
		h.keyWait = nil
	}
	if h.lastKey != nil && len(h.gop) < maxGOPFrames && h.gopBytes+f.Size() <= maxGOPBytes {
		h.gop = append(h.gop, f)
		h.gopBytes += f.Size()
	}

	for s := range h.subs {
		h.deliver(s, f)
	}
	return f
}

func (h *Hub) deliver(s *Sub, f *Frame) {
	if s.waitKey {
		if !f.Key {
			return
		}
		s.waitKey = false
	}
	select {
	case s.C <- f:
	default:
		s.dropped++
		s.waitKey = true
	}
}

// Subscribe adds a consumer with a queue of n frames. If a keyframe is cached, the frames
// since it are queued first, so a new viewer gets a picture at once instead of waiting up
// to a GOP. Otherwise the subscriber starts at the next keyframe.
func (h *Hub) Subscribe(n int) *Sub {
	if n < 2 {
		n = 2
	}
	s := &Sub{C: make(chan *Frame, n), waitKey: true}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.gop) > 0 && len(h.gop) <= n {
		for _, f := range h.gop {
			s.C <- f
		}
		s.waitKey = false
	}
	h.subs[s] = struct{}{}
	return s
}

// Unsubscribe removes a consumer. The channel is not closed (a racing Publish may still
// hold it); consumers stop reading on their own signal.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
}

// Subscribers returns the number of current consumers.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// LastKey returns the most recent keyframe of the current camera generation, or nil.
func (h *Hub) LastKey() *Frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastKey
}

// Last returns the most recent frame, or nil.
func (h *Hub) Last() *Frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

// ParamSets returns the cached SPS and PPS.
func (h *Hub) ParamSets() (sps, pps []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sps, h.pps
}

// Stats returns totals since start.
func (h *Hub) Stats() (frames, bytes uint64, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.frames, h.bytes, h.gen
}

// NextKey waits for the next keyframe published after the call.
func (h *Hub) NextKey(ctx context.Context) (*Frame, error) {
	w := make(chan *Frame, 1)
	h.mu.Lock()
	h.keyWait = append(h.keyWait, w)
	h.mu.Unlock()
	select {
	case f := <-w:
		return f, nil
	case <-ctx.Done():
		h.mu.Lock()
		for i, x := range h.keyWait {
			if x == w {
				h.keyWait = append(h.keyWait[:i], h.keyWait[i+1:]...)
				break
			}
		}
		h.mu.Unlock()
		// a keyframe may have landed between the timeout and the lock
		select {
		case f := <-w:
			return f, nil
		default:
		}
		return nil, ctx.Err()
	}
}
