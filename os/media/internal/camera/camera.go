// Package camera reads H.264 access units from the chamber camera (V4L2) or a test file
// and publishes them to the hub. It owns the camera lifecycle: wait for the node, open it,
// stream, and on unplug, stall or error close everything and start over. The stock
// cam_app had no supervisor (camera-ai.md section 9, bug 1); this loop is that supervisor.
package camera

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// DeviceInfo describes a V4L2 node.
type DeviceInfo struct {
	Path      string   `json:"path"`
	Driver    string   `json:"driver,omitempty"`
	Card      string   `json:"card,omitempty"`
	Bus       string   `json:"bus,omitempty"`
	Capture   bool     `json:"capture"`
	Streaming bool     `json:"streaming"`
	Formats   []string `json:"formats,omitempty"`
	H264      bool     `json:"h264"`
	MJPEG     bool     `json:"mjpeg"`
	Width     int      `json:"width,omitempty"`
	Height    int      `json:"height,omitempty"`
	FPS       float64  `json:"fps,omitempty"`
}

// Config for the capture loop.
type Config struct {
	// Devices are tried in order. A directory-free "auto" entry scans /dev/video*.
	Devices []string
	Width   int
	Height  int
	FPS     int
	// File, when set, replaces the camera with an Annex-B file played in a loop at FPS.
	File string
	// StallTimeout: no frame for this long restarts the camera.
	StallTimeout time.Duration
	// WedgeTimeout: if the capture loop makes no progress at all for this long (a driver
	// stuck inside an ioctl), OnWedged is called. main uses it to exit so procd respawns us.
	WedgeTimeout time.Duration
	OnWedged     func()
}

// State is a snapshot of the camera loop for /status.
type State struct {
	State      string      `json:"state"` // waiting, starting, streaming, error
	Source     string      `json:"source"`
	Device     *DeviceInfo `json:"device,omitempty"`
	LastError  string      `json:"last_error,omitempty"`
	Restarts   int         `json:"restarts"`
	Since      time.Time   `json:"since"`
	LastFrame  time.Time   `json:"last_frame,omitempty"`
	MeasuredFP float64     `json:"measured_fps"`
}

// Camera runs the capture loop.
type Camera struct {
	cfg Config
	hub *hub.Hub

	mu       sync.Mutex
	st       State
	progress time.Time
	fpsWin   []time.Time
}

// New returns a camera loop publishing into h.
func New(cfg Config, h *hub.Hub) *Camera {
	if cfg.StallTimeout == 0 {
		cfg.StallTimeout = 5 * time.Second
	}
	if cfg.FPS <= 0 {
		cfg.FPS = 30
	}
	src := "v4l2"
	if cfg.File != "" {
		src = "file:" + cfg.File
	}
	return &Camera{cfg: cfg, hub: h, st: State{State: "waiting", Source: src, Since: time.Now()}}
}

// State returns the current state.
func (c *Camera) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.st
	if s.Device != nil {
		d := *s.Device
		s.Device = &d
	}
	if len(c.fpsWin) > 1 {
		span := c.fpsWin[len(c.fpsWin)-1].Sub(c.fpsWin[0])
		if span > 0 && time.Since(c.fpsWin[len(c.fpsWin)-1]) < 2*time.Second {
			s.MeasuredFP = float64(len(c.fpsWin)-1) / span.Seconds()
		}
	}
	return s
}

func (c *Camera) set(state string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.State != state {
		c.st.Since = time.Now()
	}
	c.st.State = state
	if err != nil {
		c.st.LastError = err.Error()
	}
	c.progress = time.Now()
}

func (c *Camera) touch(now time.Time) {
	c.mu.Lock()
	c.progress = now
	c.st.LastFrame = now
	c.fpsWin = append(c.fpsWin, now)
	if len(c.fpsWin) > 31 {
		c.fpsWin = c.fpsWin[len(c.fpsWin)-31:]
	}
	c.mu.Unlock()
}

// Run blocks until ctx ends.
func (c *Camera) Run(ctx context.Context) {
	if c.cfg.WedgeTimeout > 0 && c.cfg.OnWedged != nil {
		go c.watchdog(ctx)
	}
	backoff := time.Second
	for ctx.Err() == nil {
		var err error
		if c.cfg.File != "" {
			err = c.runFile(ctx)
		} else {
			err = c.runV4L2(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("camera: %v", err)
			c.set("error", err)
		}
		c.mu.Lock()
		c.st.Restarts++
		c.st.Device = nil
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff += time.Second
		}
	}
}

func (c *Camera) watchdog(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c.mu.Lock()
		stuck := c.st.State == "streaming" || c.st.State == "starting"
		idle := time.Since(c.progress)
		c.mu.Unlock()
		if stuck && idle > c.cfg.WedgeTimeout {
			log.Printf("camera: capture loop stuck for %v", idle.Round(time.Second))
			c.cfg.OnWedged()
			return
		}
	}
}

// findDevice returns the first configured node that exists and streams H.264.
func (c *Camera) findDevice() (string, DeviceInfo, error) {
	var tried []string
	for _, p := range c.candidates() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		info, err := probeDevice(p)
		if err != nil {
			tried = append(tried, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		if info.Capture && info.Streaming && info.H264 {
			return p, info, nil
		}
		tried = append(tried, fmt.Sprintf("%s: formats %v", p, info.Formats))
	}
	if len(tried) == 0 {
		return "", DeviceInfo{}, errNoCamera
	}
	return "", DeviceInfo{}, fmt.Errorf("no H.264 camera node (%s)", strings.Join(tried, "; "))
}

var errNoCamera = errors.New("camera not present")

func (c *Camera) candidates() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, d := range c.cfg.Devices {
		if d == "auto" {
			m, _ := filepath.Glob("/dev/video*")
			sort.Strings(m)
			for _, p := range m {
				add(p)
			}
			continue
		}
		add(d)
	}
	return out
}

func (c *Camera) runV4L2(ctx context.Context) error {
	if !v4l2Supported() {
		_, err := probeDevice("")
		return err
	}
	// wait for the node (USB hotplug): poll, cheap and needs no hotplug hook
	var path string
	var probe DeviceInfo
	quiet := false
	for {
		p, info, err := c.findDevice()
		if err == nil {
			path, probe = p, info
			break
		}
		if !quiet || !errors.Is(err, errNoCamera) {
			log.Printf("camera: waiting: %v", err)
			quiet = true
		}
		c.set("waiting", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}

	c.set("starting", nil)
	dev, err := openDevice(path, c.cfg.Width, c.cfg.Height, c.cfg.FPS)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer dev.Close()
	info := dev.Info()
	info.Formats = probe.Formats
	info.MJPEG = probe.MJPEG
	c.mu.Lock()
	c.st.Device = &info
	c.mu.Unlock()
	log.Printf("camera: streaming %s (%s, %s) %dx%d formats %v", path, info.Card, info.Bus, info.Width, info.Height, info.Formats)

	c.hub.NewGeneration()
	c.set("streaming", nil)
	var split h264x.AUSplitter
	for ctx.Err() == nil {
		buf, err := dev.Read(c.cfg.StallTimeout)
		if err != nil {
			if errors.Is(err, errStall) {
				return fmt.Errorf("%s: no frame for %v", path, c.cfg.StallTimeout)
			}
			return fmt.Errorf("%s: %w", path, err)
		}
		now := time.Now()
		c.touch(now)
		// UVC H.264 delivers one access unit per buffer; the splitter also copes with a
		// buffer holding several.
		for _, n := range h264x.SplitAnnexB(buf) {
			if au := split.Push(n); au != nil {
				c.hub.Publish(au, now)
			}
		}
		if au := split.Flush(); au != nil {
			c.hub.Publish(au, now)
		}
	}
	return nil
}

// runFile plays an Annex-B file in a loop at the configured rate (development and tests).
func (c *Camera) runFile(ctx context.Context) error {
	data, err := os.ReadFile(c.cfg.File)
	if err != nil {
		return err
	}
	aus := h264x.SplitAUs(data)
	if len(aus) == 0 {
		return fmt.Errorf("%s: no access units", c.cfg.File)
	}
	c.mu.Lock()
	c.st.Device = &DeviceInfo{Path: c.cfg.File, Capture: true, Streaming: true, H264: true, Formats: []string{"H264"}, Width: c.cfg.Width, Height: c.cfg.Height, FPS: float64(c.cfg.FPS)}
	c.mu.Unlock()
	c.hub.NewGeneration()
	c.set("streaming", nil)
	tick := time.NewTicker(time.Second / time.Duration(c.cfg.FPS))
	defer tick.Stop()
	for i := 0; ; i = (i + 1) % len(aus) {
		select {
		case <-ctx.Done():
			return nil
		case now := <-tick.C:
			c.touch(now)
			c.hub.Publish(h264x.Clone(aus[i]), now)
		}
	}
}
