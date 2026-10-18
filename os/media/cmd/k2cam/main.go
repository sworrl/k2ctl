// k2cam: camera service for the Creality K2. Reads H.264 from the chamber camera (V4L2)
// and serves it over WebRTC (stock-compatible signaling on :8000), RTSP and HTTP, takes
// stills and records per-layer timelapses. Replaces cam_app, webrtc_local and the stock
// timelapse capture. See README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sworrl/k2ctl/os/media/internal/api"
	"github.com/sworrl/k2ctl/os/media/internal/camera"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/moonraker"
	"github.com/sworrl/k2ctl/os/media/internal/rtspsrv"
	"github.com/sworrl/k2ctl/os/media/internal/screen"
	"github.com/sworrl/k2ctl/os/media/internal/snapshot"
	"github.com/sworrl/k2ctl/os/media/internal/timelapse"
	"github.com/sworrl/k2ctl/os/media/internal/webrtcsrv"
)

var version = "dev"

// Config is the JSON config file (all fields optional).
type Config struct {
	Listen  string   `json:"listen"`
	Devices []string `json:"devices"`
	Width   int      `json:"width"`
	Height  int      `json:"height"`
	FPS     int      `json:"fps"`
	File    string   `json:"file"`

	StallTimeoutS int `json:"stall_timeout_s"`
	WedgeTimeoutS int `json:"wedge_timeout_s"`

	RTSP        string `json:"rtsp"`
	RTSPUDPRTP  string `json:"rtsp_udp_rtp"`
	RTSPUDPRTCP string `json:"rtsp_udp_rtcp"`

	WebRTCMaxSessions     int      `json:"webrtc_max_sessions"`
	WebRTCConnectTimeoutS int      `json:"webrtc_connect_timeout_s"`
	WebRTCUDPPorts        string   `json:"webrtc_udp_ports"`
	WebRTCMDNS            bool     `json:"webrtc_mdns"`
	WebRTCInterfaces      []string `json:"webrtc_interfaces"`
	WebRTCNATIPs          []string `json:"webrtc_nat_ips"`

	Allow      []string `json:"allow"`
	CORSOrigin string   `json:"cors_origin"`
	Token      string   `json:"token"`
	MaxStreams int      `json:"http_max_streams"`

	FFmpeg string `json:"ffmpeg"`

	Screen          *bool   `json:"screen"`                // local BGRA feed for k2screen
	ScreenSmoothCap float64 `json:"screen_smooth_cpu_cap"` // percent of one core, smooth mode

	TimelapseDir       string `json:"timelapse_dir"`
	TimelapseFPS       int    `json:"timelapse_fps"`
	TimelapseKeepRaw   bool   `json:"timelapse_keep_raw"`
	TimelapseMinFreeMB int    `json:"timelapse_min_free_mb"`

	MoonrakerURL    string `json:"moonraker_url"`
	MoonrakerAPIKey string `json:"moonraker_api_key"`
	AutoTimelapse   *bool  `json:"auto_timelapse"`
	LayerFrames     *bool  `json:"layer_frames"`
	RenderOnCancel  *bool  `json:"render_on_cancel"`

	PIDFile string `json:"pid_file"`
}

func defaults() Config {
	return Config{
		Listen:                ":8000",
		Devices:               []string{"/dev/v4l/by-id/main-video0", "/dev/video0"},
		Width:                 1280,
		Height:                720,
		FPS:                   15,
		StallTimeoutS:         5,
		WedgeTimeoutS:         30,
		RTSP:                  ":8554",
		RTSPUDPRTP:            ":8556",
		RTSPUDPRTCP:           ":8557",
		WebRTCMaxSessions:     8,
		WebRTCConnectTimeoutS: 15,
		Allow:                 []string{"private"},
		CORSOrigin:            "*",
		MaxStreams:            4,
		FFmpeg:                "auto",
		ScreenSmoothCap:       85,
		TimelapseDir:          "/mnt/UDISK/timelapse",
		TimelapseFPS:          30,
		TimelapseMinFreeMB:    200,
		MoonrakerURL:          "ws://127.0.0.1:7125/websocket",
	}
}

func boolOr(p *bool, d bool) bool {
	if p == nil {
		return d
	}
	return *p
}

func main() {
	cfgPath := flag.String("config", "/mnt/UDISK/openk2/etc/k2cam.json", "JSON config file (missing file = defaults)")
	listen := flag.String("listen", "", "HTTP address (default :8000)")
	file := flag.String("file", "", "play this Annex-B .h264 file instead of the camera (testing)")
	device := flag.String("device", "", "camera node, overrides the config list")
	rtsp := flag.String("rtsp", "", "RTSP address, \"off\" to disable")
	tlDir := flag.String("timelapse-dir", "", "timelapse output directory")
	moon := flag.String("moonraker", "", "Moonraker websocket URL, \"off\" to disable")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("k2cam", version)
		return
	}
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("k2cam: ")

	cfg := defaults()
	if b, err := os.ReadFile(*cfgPath); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			log.Fatalf("config %s: %v", *cfgPath, err)
		}
		log.Printf("config %s loaded", *cfgPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Fatalf("config %s: %v", *cfgPath, err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *file != "" {
		cfg.File = *file
	}
	if *device != "" {
		cfg.Devices = []string{*device}
	}
	if *rtsp != "" {
		cfg.RTSP = *rtsp
	}
	if *tlDir != "" {
		cfg.TimelapseDir = *tlDir
	}
	if *moon != "" {
		cfg.MoonrakerURL = *moon
	}
	if err := run(cfg); err != nil {
		log.Fatal(err)
	}
}

func run(cfg Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Printf("starting %s", version)

	if cfg.PIDFile != "" {
		_ = os.WriteFile(cfg.PIDFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
		defer os.Remove(cfg.PIDFile)
	}

	h := hub.New()
	cam := camera.New(camera.Config{
		Devices:      cfg.Devices,
		Width:        cfg.Width,
		Height:       cfg.Height,
		FPS:          cfg.FPS,
		File:         cfg.File,
		StallTimeout: time.Duration(cfg.StallTimeoutS) * time.Second,
		WedgeTimeout: time.Duration(cfg.WedgeTimeoutS) * time.Second,
		OnWedged: func() {
			// a driver stuck in an ioctl cannot be recovered in-process; exit and let
			// procd start a fresh process
			log.Printf("camera driver stuck, exiting for a clean restart")
			os.Exit(3)
		},
	}, h)
	go cam.Run(ctx)

	wcfg := webrtcsrv.Config{
		MaxSessions:    cfg.WebRTCMaxSessions,
		ConnectTimeout: time.Duration(cfg.WebRTCConnectTimeoutS) * time.Second,
		MDNS:           cfg.WebRTCMDNS,
		Interfaces:     cfg.WebRTCInterfaces,
		NAT1To1IPs:     cfg.WebRTCNATIPs,
	}
	if cfg.WebRTCUDPPorts != "" {
		var lo, hi uint16
		if _, err := fmt.Sscanf(cfg.WebRTCUDPPorts, "%d-%d", &lo, &hi); err != nil || lo == 0 || hi < lo {
			return fmt.Errorf("webrtc_udp_ports %q: want min-max", cfg.WebRTCUDPPorts)
		}
		wcfg.UDPPortMin, wcfg.UDPPortMax = lo, hi
	}
	wrtc, err := webrtcsrv.New(wcfg, h)
	if err != nil {
		return fmt.Errorf("webrtc: %w", err)
	}

	var rs *rtspsrv.Server
	rtspAddr := ""
	if cfg.RTSP != "" && cfg.RTSP != "off" {
		rs = rtspsrv.New(rtspsrv.Config{Address: cfg.RTSP, UDPRTPAddress: cfg.RTSPUDPRTP, UDPRTCPAddress: cfg.RTSPUDPRTCP}, h)
		if err := rs.Start(ctx); err != nil {
			log.Printf("rtsp disabled: %v", err)
			rs = nil
		} else {
			rtspAddr = cfg.RTSP
			log.Printf("rtsp on %s", cfg.RTSP)
		}
	}

	snap := snapshot.New(h, cfg.FFmpeg)
	go func() {
		ok, why := snap.JPEGAvailable()
		if ok {
			log.Printf("snapshot: JPEG via ffmpeg")
		} else {
			log.Printf("snapshot: JPEG unavailable (%s); /snapshot.h264 only", why)
		}
	}()

	var scr *screen.Feed
	if boolOr(cfg.Screen, true) {
		scr = screen.New(screen.Config{FFmpeg: snap.FFmpeg(), SmoothCap: cfg.ScreenSmoothCap, MaxW: cfg.Width, MaxH: cfg.Height}, h)
		defer scr.Close()
	}

	var tl *timelapse.Manager
	if cfg.TimelapseDir != "" && cfg.TimelapseDir != "off" {
		tl, err = timelapse.New(timelapse.Config{
			Dir: cfg.TimelapseDir, FPS: cfg.TimelapseFPS, KeepRaw: cfg.TimelapseKeepRaw, MinFreeMB: cfg.TimelapseMinFreeMB,
			Width: cfg.Width, Height: cfg.Height,
		}, h)
		if err != nil {
			log.Printf("timelapse disabled: %v", err)
			tl = nil
		}
	}

	var agent *moonraker.Agent
	if tl != nil && cfg.MoonrakerURL != "" && cfg.MoonrakerURL != "off" {
		agent = moonraker.New(moonraker.Config{
			URL: cfg.MoonrakerURL, APIKey: cfg.MoonrakerAPIKey, Version: version,
			AutoTimelapse:  boolOr(cfg.AutoTimelapse, true),
			LayerFrames:    boolOr(cfg.LayerFrames, true),
			RenderOnCancel: boolOr(cfg.RenderOnCancel, true),
		}, tl)
		go agent.Run(ctx)
	}

	allow, err := api.ParseAllow(cfg.Allow)
	if err != nil {
		return err
	}
	deps := &api.Deps{
		Version: version, Started: time.Now(), Hub: h, Camera: cam, WebRTC: wrtc,
		RTSP: rs, RTSPAddr: rtspAddr, Snap: snap, Timelapse: tl, Moonraker: agent, Screen: scr,
	}
	if agent != nil {
		deps.Event = agent.Event
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           api.Handler(deps, api.Options{Allow: allow, CORSOrigin: cfg.CORSOrigin, Token: cfg.Token, MaxStreams: cfg.MaxStreams}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		// requests (live streams) see the shutdown signal through their context
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	errc := make(chan error, 1)
	go func() {
		log.Printf("http on %s (allow %s)", cfg.Listen, strings.Join(cfg.Allow, ","))
		errc <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		log.Printf("stopping")
	case err := <-errc:
		wrtc.Close()
		return fmt.Errorf("http: %w", err)
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	wrtc.Close()
	// a running timelapse job stays on disk and resumes on the next start
	return nil
}
