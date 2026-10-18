// Package snapshot gives clients a still picture.
//
// The camera node offers H264, MJPG and YUYV but only one format at a time, and k2cam
// streams H.264. So a JPEG means decoding one H.264 keyframe. k2cam offers:
//
//   - /snapshot.h264: the newest keyframe (SPS + PPS + IDR) as a tiny Annex-B file. Any
//     decoder turns it into a picture (ffmpeg, PyAV, browsers via WebCodecs, k2eye).
//   - /snapshot.jpg: through an ffmpeg with an H.264 decoder and an MJPEG encoder (the K2
//     has /usr/bin/ffmpeg with both). It decodes one keyframe per request (cached per
//     keyframe), never the stream, so the CPU cost is one 720p I-frame decode at most once
//     a second.
package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// ErrNoJPEG means no JPEG encoder is available on this machine.
var ErrNoJPEG = errors.New("no JPEG encoder on the printer: the camera only sends H.264; fetch /snapshot.h264 and decode it on the client")

// Snapshotter serves stills from the hub.
type Snapshotter struct {
	hub     *hub.Hub
	cmd     string // ffmpeg path, "" = none
	maxAge  time.Duration
	timeout time.Duration

	once    sync.Once
	ok      bool
	why     string
	mu      sync.Mutex // one decode at a time
	cacheID [2]uint64
	cache   []byte
}

// New: ffmpeg is "auto" (look in PATH), "off", or a path.
func New(h *hub.Hub, ffmpeg string) *Snapshotter {
	s := &Snapshotter{hub: h, maxAge: 1500 * time.Millisecond, timeout: 4 * time.Second}
	switch ffmpeg {
	case "", "off", "none":
	case "auto":
		if p, err := exec.LookPath("ffmpeg"); err == nil {
			s.cmd = p
		} else if _, err := os.Stat("/usr/bin/ffmpeg"); err == nil {
			s.cmd = "/usr/bin/ffmpeg" // the K2 ships one (h264 decoder, mjpeg encoder)
		}
	default:
		s.cmd = ffmpeg
	}
	return s
}

// FFmpeg returns the ffmpeg path in use, "" if none.
func (s *Snapshotter) FFmpeg() string { return s.cmd }

// JPEGAvailable checks once whether the ffmpeg found can decode H.264 and encode MJPEG.
func (s *Snapshotter) JPEGAvailable() (bool, string) {
	s.once.Do(func() {
		if s.cmd == "" {
			s.why = "no ffmpeg configured or found in PATH"
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		dec, err := exec.CommandContext(ctx, s.cmd, "-hide_banner", "-decoders").Output()
		if err != nil {
			s.why = fmt.Sprintf("%s -decoders: %v", s.cmd, err)
			return
		}
		enc, err := exec.CommandContext(ctx, s.cmd, "-hide_banner", "-encoders").Output()
		if err != nil {
			s.why = fmt.Sprintf("%s -encoders: %v", s.cmd, err)
			return
		}
		if !hasCodec(dec, "h264") {
			s.why = s.cmd + " has no h264 decoder"
			return
		}
		if !hasCodec(enc, "mjpeg") {
			s.why = s.cmd + " has no mjpeg encoder"
			return
		}
		s.ok = true
	})
	return s.ok, s.why
}

func hasCodec(list []byte, name string) bool {
	for _, l := range strings.Split(string(list), "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && f[1] == name {
			return true
		}
	}
	return false
}

// Keyframe returns a keyframe no older than maxAge, waiting for the next one if needed.
func (s *Snapshotter) Keyframe(ctx context.Context) (*hub.Frame, error) {
	if k := s.hub.LastKey(); k != nil && time.Since(k.Time) <= s.maxAge {
		return k, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	f, err := s.hub.NextKey(ctx)
	if err != nil {
		return nil, errors.New("camera is not sending video")
	}
	return f, nil
}

// JPEG returns a JPEG of a fresh keyframe.
func (s *Snapshotter) JPEG(ctx context.Context) ([]byte, *hub.Frame, error) {
	if ok, _ := s.JPEGAvailable(); !ok {
		return nil, nil, ErrNoJPEG
	}
	f, err := s.Keyframe(ctx)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cacheID == [2]uint64{f.Gen, f.Seq} && s.cache != nil {
		return s.cache, f, nil
	}
	jpg, err := s.decode(ctx, f.AnnexB(), 0)
	if err != nil {
		return nil, nil, err
	}
	s.cacheID = [2]uint64{f.Gen, f.Seq}
	s.cache = jpg
	return s.cache, f, nil
}

// DecodeJPEG turns one self-contained Annex-B keyframe (SPS + PPS + IDR, such as a stored
// timelapse frame) into a JPEG with the same ffmpeg call as /snapshot.jpg. With maxW > 0
// the picture is scaled to that width (height follows, kept even); it is never upscaled by
// the caller's contract, only here if asked. Decodes are serialised with the snapshot's
// own, so the printer runs one ffmpeg at a time. ErrNoJPEG when there is no usable ffmpeg.
func (s *Snapshotter) DecodeJPEG(ctx context.Context, annexB []byte, maxW int) ([]byte, error) {
	if ok, _ := s.JPEGAvailable(); !ok {
		return nil, ErrNoJPEG
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decode(ctx, annexB, maxW)
}

// decode runs ffmpeg on one keyframe. Caller holds s.mu.
func (s *Snapshotter) decode(ctx context.Context, annexB []byte, maxW int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	args := []string{"-hide_banner", "-loglevel", "error", "-f", "h264", "-i", "pipe:0", "-frames:v", "1"}
	if maxW > 0 {
		args = append(args, "-vf", fmt.Sprintf("scale=%d:-2", maxW))
	}
	args = append(args, "-q:v", "4", "-f", "image2", "-c:v", "mjpeg", "pipe:1")
	cmd := exec.CommandContext(ctx, s.cmd, args...)
	cmd.Stdin = bytes.NewReader(annexB)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("decode keyframe: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	if out.Len() < 4 || out.Bytes()[0] != 0xff || out.Bytes()[1] != 0xd8 {
		return nil, errors.New("decoder gave no JPEG")
	}
	return out.Bytes(), nil
}
