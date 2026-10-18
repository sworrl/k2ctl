// Package screen gives the local touchscreen (k2screen) camera pictures it can draw
// directly: raw BGRA frames, already scaled to the size it asks for.
//
// The camera stream is H.264, so frames are decoded by the printer's ffmpeg in a child
// process (H.264 in on stdin, scaled BGRA out on stdout). The decoder runs only while a
// client is reading (plus a short linger so a polling client doesn't restart it on every
// request), at low priority (nice 10, Klipper's host process must never wait for it), on
// one thread. There is no usable hardware decoder on the K2.
//
// Modes (measured on the K2's Cortex-A7, 2026-10-16):
//   - "key" (default): keyframes only, one picture a second. 108 ms CPU per keyframe,
//     about 11 % of one core.
//   - "smooth" (default on k2screen): every frame, up to 15 fps, with the deblocking filter
//     skipped and ffmpeg's fast decoding shortcuts. Every frame at 440x330 uses ~62 % of one
//     core (~31 % of the dual-core chip, running at nice 10 on one thread), so smooth runs
//     under a hard cap: if the decoder's measured CPU goes over SmoothCap (default 85 % of one
//     core) it drops to key mode for the rest of that decoder's life.
//
// P-frames depend on the frames before them, so there is nothing in between: more than one
// picture a second means decoding all of them.
package screen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// CPU sampling (variables so tests can drive the budget logic).
var (
	watchEvery = 2 * time.Second
	cpuTimeFn  = cpuTime
)

// Modes.
const (
	ModeKey    = "key"
	ModeSmooth = "smooth"
)

// Config for the feed.
type Config struct {
	FFmpeg      string        // path to ffmpeg
	SmoothCap   float64       // smooth mode: hard CPU cap, percent of one core (default 85)
	Linger      time.Duration // keep the decoder this long after the last client (default 5 s)
	MaxDecoders int           // distinct sizes decoded at once (default 2)
	MaxW, MaxH  int           // largest frame (default 1280x720)
}

// Feed owns the decoders.
type Feed struct {
	cfg Config
	hub *hub.Hub

	mu   sync.Mutex
	decs map[key]*Decoder
}

type key struct {
	w, h int
	mode string
}

// ErrBusy means MaxDecoders sizes are already being decoded.
var ErrBusy = errors.New("screen feed busy with other sizes")

// ErrNoDecoder means there is no ffmpeg to decode with.
var ErrNoDecoder = errors.New("no ffmpeg for the screen feed")

// New creates the feed.
func New(cfg Config, h *hub.Hub) *Feed {
	if cfg.SmoothCap <= 0 {
		cfg.SmoothCap = 85
	}
	if cfg.Linger <= 0 {
		cfg.Linger = 5 * time.Second
	}
	if cfg.MaxDecoders <= 0 {
		cfg.MaxDecoders = 2
	}
	if cfg.MaxW <= 0 {
		cfg.MaxW, cfg.MaxH = 1280, 720
	}
	return &Feed{cfg: cfg, hub: h, decs: map[key]*Decoder{}}
}

// Frame is one BGRA picture, w*h*4 bytes, top-down rows.
type Frame struct {
	W, H int
	Pix  []byte
	Seq  uint64
	Time time.Time // when the camera produced the frame's source
}

// DecoderInfo for /status.
type DecoderInfo struct {
	W          int       `json:"w"`
	H          int       `json:"h"`
	Requested  string    `json:"requested_mode"`
	Mode       string    `json:"mode"` // smooth or key
	Clients    int       `json:"clients"`
	Frames     uint64    `json:"frames"`
	CPUPercent float64   `json:"cpu_percent"` // of one core, -1 if not measurable here
	Started    time.Time `json:"started"`
	Note       string    `json:"note,omitempty"`
}

// Validate clamps a requested size and mode.
func (f *Feed) Validate(w, h int, mode string) (int, int, string, error) {
	if w == 0 && h == 0 {
		w, h = 440, 330
	}
	if w < 16 || h < 16 || w > f.cfg.MaxW || h > f.cfg.MaxH {
		return 0, 0, "", fmt.Errorf("size must be 16x16 to %dx%d", f.cfg.MaxW, f.cfg.MaxH)
	}
	switch mode {
	case "":
		mode = ModeKey
	case ModeKey, ModeSmooth:
	case "auto": // earlier name of the default
		mode = ModeKey
	case "full": // earlier name of smooth
		mode = ModeSmooth
	default:
		return 0, 0, "", fmt.Errorf("mode must be key or smooth")
	}
	return w, h, mode, nil
}

// Acquire returns a running decoder for the size, starting one if needed. Release it.
func (f *Feed) Acquire(w, h int, mode string) (*Decoder, error) {
	if f.cfg.FFmpeg == "" {
		return nil, ErrNoDecoder
	}
	k := key{w, h, mode}
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.decs[k]; d != nil {
		d.ref()
		return d, nil
	}
	if len(f.decs) >= f.cfg.MaxDecoders {
		// a lingering decoder nobody uses can make room
		for kk, d := range f.decs {
			if d.idle() {
				d.stop("replaced")
				delete(f.decs, kk)
				break
			}
		}
		if len(f.decs) >= f.cfg.MaxDecoders {
			return nil, ErrBusy
		}
	}
	d, err := f.start(k)
	if err != nil {
		return nil, err
	}
	f.decs[k] = d
	d.ref()
	return d, nil
}

// Release drops one reference; the decoder stops after Linger with no clients.
func (f *Feed) Release(d *Decoder) {
	if d.unref() {
		time.AfterFunc(f.cfg.Linger, func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if d.idleFor() >= f.cfg.Linger && f.decs[d.k] == d {
				d.stop("no clients")
				delete(f.decs, d.k)
			}
		})
	}
}

// Decoders lists running decoders.
func (f *Feed) Decoders() []DecoderInfo {
	f.mu.Lock()
	list := make([]*Decoder, 0, len(f.decs))
	for _, d := range f.decs {
		list = append(list, d)
	}
	f.mu.Unlock()
	out := make([]DecoderInfo, 0, len(list))
	for _, d := range list {
		out = append(out, d.info())
	}
	return out
}

// Close stops every decoder.
func (f *Feed) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, d := range f.decs {
		d.stop("shutdown")
		delete(f.decs, k)
	}
}

// Decoder is one running ffmpeg for one size and mode.
type Decoder struct {
	k    key
	feed *Feed

	cancel context.CancelFunc
	cmd    *exec.Cmd
	done   chan struct{}

	mu      sync.Mutex
	refs    int
	lastUse time.Time
	keyOnly bool
	note    string
	frame   *Frame
	frames  uint64
	notify  chan struct{} // closed and replaced on every new frame
	started time.Time
	cpu     float64
	err     error
	stopped bool
}

func (f *Feed) start(k key) (*Decoder, error) {
	ctx, cancel := context.WithCancel(context.Background())
	vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=fast_bilinear,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black", k.w, k.h, k.w, k.h)
	cmd := exec.CommandContext(ctx, f.cfg.FFmpeg,
		"-hide_banner", "-loglevel", "error",
		"-threads", "1", "-skip_loop_filter", "all", "-flags2", "+fast",
		"-probesize", "32", "-analyzeduration", "0",
		"-f", "h264", "-i", "pipe:0",
		"-vf", vf, "-pix_fmt", "bgra", "-vsync", "0", "-f", "rawvideo", "pipe:1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	lowPriority(cmd.Process.Pid)
	d := &Decoder{
		k: k, feed: f, cancel: cancel, cmd: cmd, done: make(chan struct{}),
		notify: make(chan struct{}), started: time.Now(), lastUse: time.Now(), cpu: -1,
		keyOnly: k.mode == ModeKey,
	}
	log.Printf("screen: decoder %dx%d (%s) started", k.w, k.h, k.mode)
	go d.feedLoop(ctx, stdin)
	go d.readLoop(stdout)
	go d.watch(ctx)
	return d, nil
}

// feedLoop writes camera frames to ffmpeg. A blocked pipe (decoder behind) backs up into
// the hub, which drops frames for us and resumes at the next keyframe.
func (d *Decoder) feedLoop(ctx context.Context, w io.WriteCloser) {
	defer w.Close()
	sub := d.feed.hub.Subscribe(30)
	defer d.feed.hub.Unsubscribe(sub)
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-sub.C:
			d.mu.Lock()
			keyOnly := d.keyOnly
			d.mu.Unlock()
			if keyOnly && !f.Key {
				continue
			}
			if _, err := w.Write(f.AnnexB()); err != nil {
				return
			}
		}
	}
}

func (d *Decoder) readLoop(r io.Reader) {
	defer close(d.done)
	size := d.k.w * d.k.h * 4
	for {
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			d.mu.Lock()
			if !d.stopped {
				d.err = err
			}
			d.mu.Unlock()
			_ = d.cmd.Wait()
			return
		}
		src := d.feed.hub.Last()
		d.mu.Lock()
		d.frames++
		fr := &Frame{W: d.k.w, H: d.k.h, Pix: buf, Seq: d.frames, Time: time.Now()}
		if src != nil {
			fr.Time = src.Time
		}
		d.frame = fr
		close(d.notify)
		d.notify = make(chan struct{})
		d.mu.Unlock()
	}
}

// watch samples the decoder's CPU use and, in smooth mode, falls back to keyframes only
// as soon as a sample is over the cap.
func (d *Decoder) watch(ctx context.Context) {
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	prev, ok := cpuTimeFn(d.cmd.Process.Pid)
	prevAt := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.done:
			return
		case <-t.C:
		}
		if !ok {
			continue
		}
		cur, ok2 := cpuTimeFn(d.cmd.Process.Pid)
		if !ok2 {
			continue
		}
		now := time.Now()
		pct := 100 * (cur - prev).Seconds() / now.Sub(prevAt).Seconds()
		prev, prevAt = cur, now
		d.mu.Lock()
		d.cpu = pct
		if d.k.mode == ModeSmooth && !d.keyOnly && pct > d.feed.cfg.SmoothCap {
			d.keyOnly = true
			d.note = fmt.Sprintf("smooth mode used %.0f%% of a core (cap %.0f%%): keyframes only, 1 fps", pct, d.feed.cfg.SmoothCap)
			log.Printf("screen: %s", d.note)
		}
		d.mu.Unlock()
	}
}

func (d *Decoder) ref() {
	d.mu.Lock()
	d.refs++
	d.lastUse = time.Now()
	d.mu.Unlock()
}

// unref reports whether the decoder has no clients left.
func (d *Decoder) unref() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refs--
	d.lastUse = time.Now()
	return d.refs <= 0
}

func (d *Decoder) idle() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.refs <= 0
}

func (d *Decoder) idleFor() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refs > 0 {
		return 0
	}
	return time.Since(d.lastUse)
}

func (d *Decoder) stop(why string) {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	d.stopped = true
	d.mu.Unlock()
	d.cancel() // kills ffmpeg, closes stdin
	select {
	case <-d.done:
	case <-time.After(3 * time.Second):
	}
	log.Printf("screen: decoder %dx%d stopped (%s)", d.k.w, d.k.h, why)
}

func (d *Decoder) info() DecoderInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	mode := ModeSmooth
	if d.keyOnly {
		mode = ModeKey
	}
	return DecoderInfo{W: d.k.w, H: d.k.h, Requested: d.k.mode, Mode: mode, Clients: d.refs, Frames: d.frames, CPUPercent: d.cpu, Started: d.started, Note: d.note}
}

// Next returns the first frame newer than seq, waiting up to the context's deadline.
func (d *Decoder) Next(ctx context.Context, seq uint64) (*Frame, error) {
	for {
		d.mu.Lock()
		fr, ch, err := d.frame, d.notify, d.err
		d.mu.Unlock()
		if fr != nil && fr.Seq > seq {
			return fr, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decoder stopped: %w", err)
		}
		select {
		case <-ch:
		case <-d.done:
			d.mu.Lock()
			err := d.err
			d.mu.Unlock()
			if err == nil {
				err = errors.New("decoder stopped")
			}
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Latest returns the newest frame, or nil.
func (d *Decoder) Latest() *Frame {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.frame
}
