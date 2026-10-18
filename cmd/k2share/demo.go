package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/sworrl/k2ctl/internal/share/relay"
	"github.com/sworrl/k2ctl/internal/share/wire"
	"github.com/sworrl/k2ctl/internal/toolpath"
)

// demo runs the relay with one sample channel and a fake printer in the same
// process, so the widget can be looked at without a printer. The fake printer
// uses the real wire format: datagrams go over a UDP socket to the feed port
// (acks come back the same way) and blobs go through the feed's HTTP handler
// in-process, so the seal/open path is the one a real publisher exercises.
func demo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ExitOnError)
	feed := fs.String("feed", "127.0.0.1:8787", "feed address (UDP + TCP)")
	listen := fs.String("listen", "127.0.0.1:8788", "web address")
	fs.Parse(args)

	logger := log.New(os.Stderr, "k2share-demo ", log.Ltime)
	dir, err := os.MkdirTemp("", "k2share-demo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	store, err := relay.Open(dir)
	if err != nil {
		return err
	}
	store.Log = logger
	pairing, err := relay.NewChannel(store, "Demo print", *feed, false)
	if err != nil {
		return err
	}
	public := "http://" + *listen

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	f := &relay.Feed{Store: store, Log: logger}
	errc := make(chan error, 2)
	go func() { errc <- f.ListenAndServe(ctx, *feed) }()
	web := &http.Server{Addr: *listen, Handler: (&relay.Server{Store: store, Log: logger, PublicURL: public}).Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = web.Shutdown(shutdown)
	}()
	go func() {
		if err := web.ListenAndServe(); err != http.ErrServerClosed {
			errc <- err
		}
	}()

	fmt.Printf("\n  widget page:  %s\n  status json:  %s/c/%s/status.json\n  pairing link: %s\n\n", relay.WidgetURL(public, pairing.Channel.ID, ""), public, pairing.Channel.ID, pairing.Link)
	time.Sleep(200 * time.Millisecond) // let the listener bind before the first hello
	go fakePrinter(ctx, logger, f, pairing, *feed)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		return nil
	}
}

// fakePrinter is a publisher that prints the same cup over and over.
func fakePrinter(ctx context.Context, logger *log.Logger, f *relay.Feed, p *relay.Pairing, feedAddr string) {
	ch, _ := wire.ParseChannel(p.Channel.ID)
	key, _ := wire.ParseKey(p.Channel.Key)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var session [16]byte
	rand.Read(session[:])
	ks := wire.SessionKey(key, session)
	var seq uint64

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		logger.Printf("demo printer: %v", err)
		return
	}
	defer conn.Close()
	dst, err := net.ResolveUDPAddr("udp", feedAddr)
	if err != nil {
		logger.Printf("demo printer: %v", err)
		return
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, _, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if _, body, err := wire.OpenAck(ks, buf[:n]); err == nil {
				var a wire.Ack
				json.Unmarshal(body, &a)
				logger.Printf("ack: relay saw seq %d, %d lost", a.Seq, a.Lost)
			}
		}
	}()
	hdr := func(t uint8) wire.Header {
		seq++
		return wire.Header{Type: t, Channel: ch, Session: session, Seq: seq}
	}
	send := func(t uint8, v any) {
		body, _ := json.Marshal(v)
		pkt, err := wire.SealDatagram(ks, priv, hdr(t), body)
		if err != nil {
			logger.Printf("seal %s: %v", wire.TypeName(t), err)
			return
		}
		conn.WriteTo(pkt, dst)
	}
	handler := f.Handler()
	putBlob := func(kind string, index, job uint32, data []byte) {
		h := hdr(wire.TypeBlob)
		body, err := wire.SealBlob(ks, priv, h, kind, index, job, data)
		if err != nil {
			logger.Printf("seal blob %s: %v", kind, err)
			return
		}
		req := httptest.NewRequest("PUT", "/p/"+p.Channel.ID+"/blob/"+wire.BlobID(data), bytes.NewReader(body))
		req.Header.Set(wire.HeaderSession, wire.FormatSession(session))
		req.Header.Set(wire.HeaderSeq, strconv.FormatUint(h.Seq, 10))
		req.Header.Set(wire.HeaderKind, kind)
		req.Header.Set(wire.HeaderIndex, strconv.FormatUint(uint64(index), 10))
		req.Header.Set(wire.HeaderJob, strconv.FormatUint(uint64(job), 10))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 204 {
			logger.Printf("blob %s/%d: %d %s", kind, index, rec.Code, rec.Body.String())
		}
	}

	hello := wire.Hello{PubKey: wire.B64.EncodeToString(pub), Printer: "k2share demo", Version: version, Caps: []string{"udp", "tcp"}}
	send(wire.TypeHello, hello)
	lastHello := time.Now()

	const layers = 120
	const jobLen = 3 * time.Minute
	filament := []wire.Filament{{Type: "PLA", Color: "#22d3ee"}, {Type: "PETG", Color: "#f472b6"}}
	path, height := cupPath(layers)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	path.Encode(zw)
	zw.Close()

	job := uint32(0)
	for ctx.Err() == nil {
		job++
		send(wire.TypeJobStart, wire.JobStart{Job: job, Model: &wire.Model{Layers: layers, HeightMM: height}, Filament: filament})
		putBlob(wire.KindPath, 0, job, gz.Bytes())
		start := time.Now()
		var frame uint32
		lastCam, lastFrame := time.Time{}, time.Time{}
		for ctx.Err() == nil {
			el := time.Since(start)
			prog := math.Min(100, 100*float64(el)/float64(jobLen))
			layer := int(math.Ceil(prog / 100 * layers))
			st := wire.Status{
				Seq: int64(seq), Updated: time.Now().UTC().Format(time.RFC3339), State: "printing", Progress: prog,
				Layer: layer, TotalLayers: layers, ElapsedS: int64(el.Seconds()), TimeLeftS: int64((jobLen - el).Seconds()),
				NozzleC: 218 + int(3*math.Sin(float64(el)/4e9)), BedC: 60, ChamberC: 34,
				Filament: filament, Model: &wire.Model{Layers: layers, HeightMM: height},
				HasPath: true, HasCamera: true, LapseFrames: int(frame),
			}
			send(wire.TypeStatus, st)
			if time.Since(lastCam) > 5*time.Second {
				putBlob(wire.KindCamera, 0, job, cameraJPEG(640, 360, prog, int(el.Seconds())))
				lastCam = time.Now()
			}
			if time.Since(lastFrame) > 3*time.Second && frame <= relay.MaxLapseIndex {
				putBlob(wire.KindLapse, frame, job, cameraJPEG(320, 180, prog, int(frame)))
				frame++
				lastFrame = time.Now()
			}
			if time.Since(lastHello) > time.Minute {
				send(wire.TypeHello, hello)
				lastHello = time.Now()
			}
			if prog >= 100 {
				break
			}
			sleep(ctx, 2*time.Second)
		}
		send(wire.TypeJobEnd, wire.JobEnd{Job: job, State: "complete"})
		done := wire.Status{Seq: int64(seq), Updated: time.Now().UTC().Format(time.RFC3339), State: "complete", Progress: 100, Layer: layers, TotalLayers: layers, ElapsedS: int64(jobLen.Seconds()), NozzleC: 150, BedC: 45, Filament: filament, HasPath: true, HasCamera: true, LapseFrames: int(frame)}
		for i := 0; i < 8 && ctx.Err() == nil; i++ {
			send(wire.TypeStatus, done)
			sleep(ctx, 2*time.Second)
		}
		idle := wire.Status{Seq: int64(seq), Updated: time.Now().UTC().Format(time.RFC3339), State: "idle", NozzleC: 32, BedC: 28, ChamberC: 27}
		for i := 0; i < 2 && ctx.Err() == nil; i++ {
			send(wire.TypeStatus, idle)
			sleep(ctx, 5*time.Second)
		}
	}
	send(wire.TypeBye, struct{}{})
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// cupPath is a twisted rounded-square cup, two walls per layer, a lined bottom,
// alternating tools every 20 layers: enough variety to see the renderer work.
func cupPath(layers int) (*toolpath.Path, float64) {
	const lh = 0.25
	p := &toolpath.Path{
		Layers: layers, Tools: 2,
		Colors: []string{"#22d3ee", "#f472b6"},
		Types:  []string{"", "Outer wall", "Inner wall", "Sparse infill"},
	}
	cx, cy := float32(130), float32(130)
	var off int64
	ring := func(layer int, r float32, typ uint8) {
		const n = 72
		z := float32(lh) * float32(layer+1)
		twist := float32(layer) * 0.012
		pt := func(i int) (float32, float32) {
			a := float64(twist) + 2*math.Pi*float64(i)/n
			// A superellipse (rounded square) that breathes with height.
			k := 1 + 0.15*math.Sin(float64(layer)/float64(layers)*2*math.Pi)
			c, s := math.Cos(a), math.Sin(a)
			rr := float64(r) * k / math.Pow(math.Pow(math.Abs(c), 4)+math.Pow(math.Abs(s), 4), 0.25)
			return cx + float32(rr*c), cy + float32(rr*s)
		}
		x0, y0 := pt(0)
		for i := 1; i <= n; i++ {
			x1, y1 := pt(i)
			p.Segments = append(p.Segments, toolpath.Segment{X1: x0, Y1: y0, Z1: z, X2: x1, Y2: y1, Z2: z, Layer: uint16(layer), Tool: uint8(layer / 20 % 2), Type: typ, Offset: off})
			off += 30
			x0, y0 = x1, y1
		}
	}
	for layer := 0; layer < layers; layer++ {
		if layer < 3 {
			z := float32(lh) * float32(layer+1)
			for y := float32(-34); y <= 34; y += 2.4 {
				w := float32(math.Sqrt(math.Max(0, float64(36*36-y*y))))
				x1, x2 := cx-w, cx+w
				if int(y/2.4)%2 == 0 {
					x1, x2 = x2, x1
				}
				p.Segments = append(p.Segments, toolpath.Segment{X1: x1, Y1: cy + y, Z1: z, X2: x2, Y2: cy + y, Z2: z, Layer: uint16(layer), Tool: 0, Type: 3, Offset: off})
				off += 30
			}
		}
		ring(layer, 38, 1)
		ring(layer, 37.2, 2)
	}
	p.BBox = [6]float32{cx - 45, cy - 45, lh, cx + 45, cy + 45, float32(lh) * float32(layers)}
	return p, float64(lh) * float64(layers)
}

// cameraJPEG is a stand-in for the camera: a gradient room with a block that
// grows with progress and a tick that moves so the picture changes every time.
func cameraJPEG(w, h int, progress float64, t int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fy := float64(y) / float64(h)
			r := uint8(8 + 30*fy)
			g := uint8(12 + 40*fy)
			b := uint8(28 + 70*fy)
			img.SetRGBA(x, y, color.RGBA{r, g, b, 255})
		}
	}
	// The bed.
	bedY := h * 3 / 4
	for y := bedY; y < bedY+h/40+1; y++ {
		for x := w / 5; x < w*4/5; x++ {
			img.SetRGBA(x, y, color.RGBA{40, 48, 60, 255})
		}
	}
	// The print growing on it.
	ph := int(float64(h) * 0.45 * progress / 100)
	for y := bedY - ph; y < bedY; y++ {
		for x := w*2/5 + (y%7)/3; x < w*3/5-(y%5)/3; x++ {
			shade := uint8(140 + 60*float64(x-w*2/5)/float64(w/5))
			img.SetRGBA(x, y, color.RGBA{shade / 4, shade, uint8(math.Min(255, float64(shade)+40)), 255})
		}
	}
	// Something that moves: a light sweeping along the top.
	lx := (t * 13) % w
	for y := 0; y < h/30; y++ {
		for x := lx; x < lx+w/20 && x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{251, 191, 36, 255})
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
	return buf.Bytes()
}
