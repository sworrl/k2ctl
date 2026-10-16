package rtspsrv

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
	"github.com/bluenviron/gortsplib/v4/pkg/description"
	"github.com/bluenviron/gortsplib/v4/pkg/format"
	"github.com/pion/rtp"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestRTSPPlay(t *testing.T) {
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testutil.Feed(ctx, t, h, 15)
	addr := freePort(t)
	s := New(Config{Address: addr}, h)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond) // first keyframe creates the stream

	tcp := gortsplib.TransportTCP
	c := gortsplib.Client{Transport: &tcp}
	u, err := base.ParseURL("rtsp://" + addr + "/live")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(u.Scheme, u.Host); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	desc, _, err := c.Describe(u)
	if err != nil {
		t.Fatal(err)
	}
	var forma *format.H264
	medi := desc.FindFormat(&forma)
	if medi == nil || len(forma.SPS) == 0 || len(forma.PPS) == 0 {
		t.Fatal("DESCRIBE lacks H264 with sprop-parameter-sets")
	}
	if err := c.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int64
	c.OnPacketRTPAny(func(_ *description.Media, _ format.Format, _ *rtp.Packet) { n.Add(1) })
	if _, err := c.Play(nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for n.Load() < 50 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d packets", n.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s.Readers() != 1 {
		t.Fatalf("readers %d", s.Readers())
	}
	c.Close()
	deadline = time.Now().Add(5 * time.Second)
	for s.Readers() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("reader not released")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
