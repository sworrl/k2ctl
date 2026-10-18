package webrtcsrv

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"github.com/sworrl/k2ctl/os/media/internal/hub"
	"github.com/sworrl/k2ctl/os/media/internal/testutil"
)

func TestNormalizeOffer(t *testing.T) {
	sparse := "v=0\no=- 1 1 IN IP4 0.0.0.0\ns=-\nt=0 0\nm=video 9 UDP/TLS/RTP/SAVPF 96 97\nc=IN IP4 0.0.0.0\na=rtpmap:96 H264/90000\na=rtpmap:97 H264/90000\na=fmtp:97 profile-level-id=4d001f\na=recvonly\n"
	out, err := normalizeOffer(sparse)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"a=fmtp:96 packetization-mode=0;profile-level-id=42001f\r\n",
		"a=fmtp:97 profile-level-id=4d001f;packetization-mode=0\r\n",
		"a=mid:0\r\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Fatal("bare LF left")
	}
	if _, err := normalizeOffer("v=0\r\nm=audio 9 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n"); err != errNoH264 {
		t.Fatalf("audio-only offer: %v", err)
	}
	if _, err := normalizeOffer("v=0\r\nm=video 9 RTP/AVP 100\r\na=rtpmap:100 VP8/90000\r\n"); err != errNoH264 {
		t.Fatalf("VP8-only offer: %v", err)
	}
	// Creality Print 7.3 strips non-H264 a=rtpmap/fmtp/rtcp-fb lines from its WebKit offer
	// but leaves every original payload type number on the m=video line.
	mangled := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 96 97 98 100 101\r\n" +
		"c=IN IP4 0.0.0.0\r\n" +
		"a=rtpmap:100 H264/90000\r\n" +
		"a=fmtp:100 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n" +
		"a=rtcp-fb:96 nack\r\n" +
		"a=rtcp-fb:100 nack\r\n"
	norm, err := normalizeOffer(mangled)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(norm, "m=video 9 UDP/TLS/RTP/SAVPF 100\r\n") || strings.Contains(norm, "a=rtcp-fb:96") {
		t.Fatalf("mangled m=video not cleaned:\n%s", norm)
	}
}

// --- integration with a pion client over loopback ---

type rig struct {
	srv  *Server
	http *httptest.Server
	stop context.CancelFunc
}

func newRig(t *testing.T, cfg Config) *rig {
	t.Helper()
	h := hub.New()
	ctx, cancel := context.WithCancel(context.Background())
	testutil.Feed(ctx, t, h, 15)
	cfg.IncludeLoopback = true
	s, err := New(cfg, h)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/call/webrtc_local", s.HandleCompat)
	mux.HandleFunc("/whep", s.HandleWHEP)
	mux.HandleFunc("/whep/", s.HandleWHEP)
	r := &rig{srv: s, http: httptest.NewServer(mux), stop: cancel}
	t.Cleanup(func() {
		r.http.Close()
		s.Close()
		cancel()
	})
	return r
}

type client struct {
	pc      *webrtc.PeerConnection
	packets atomic.Int64
	offer   string
}

func newClient(t *testing.T) *client {
	t.Helper()
	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	c := &client{pc: pc}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
			c.packets.Add(1)
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-g
	c.offer = pc.LocalDescription().SDP
	return c
}

func postCompat(t *testing.T, url, sdp string) (int, string) {
	t.Helper()
	body, _ := json.Marshal(sdpJSON{Type: "offer", SDP: sdp})
	resp, err := http.Post(url+"/call/webrtc_local", "text/plain", strings.NewReader(base64.StdEncoding.EncodeToString(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, string(b)
	}
	js, err := base64.StdEncoding.DecodeString(string(b))
	if err != nil {
		t.Fatalf("answer not base64: %v", err)
	}
	var ans sdpJSON
	if err := json.Unmarshal(js, &ans); err != nil || ans.Type != "answer" {
		t.Fatalf("answer JSON: %v %q", err, ans.Type)
	}
	return resp.StatusCode, ans.SDP
}

func (c *client) connect(t *testing.T, answer string) {
	t.Helper()
	if err := c.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
}

func (c *client) waitPackets(t *testing.T, n int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for c.packets.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("only %d RTP packets received", c.packets.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitSessions(t *testing.T, s *Server, n int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for s.Stats().Active != n {
		if time.Now().After(deadline) {
			t.Fatalf("active sessions %d, want %d", s.Stats().Active, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCompatEndToEnd(t *testing.T) {
	r := newRig(t, Config{ConnectTimeout: 5 * time.Second})
	c := newClient(t)
	code, answer := postCompat(t, r.http.URL, c.offer)
	if code != 200 {
		t.Fatalf("status %d: %s", code, answer)
	}
	if !strings.Contains(answer, "a=candidate:") {
		t.Fatal("answer must carry its candidates (no trickle)")
	}
	if !strings.Contains(answer, "profile-level-id=4d001f") {
		t.Fatalf("offer had Main profile, answer should use it:\n%s", answer)
	}
	c.connect(t, answer)
	c.waitPackets(t, 100)
	ss := r.srv.Sessions()
	if len(ss) != 1 || !ss[0].Connected || ss[0].Kind != "compat" {
		t.Fatalf("sessions: %+v", ss)
	}
	_ = c.pc.Close()
	waitSessions(t, r.srv, 0, 20*time.Second)
}

// Browser offers often hide their address behind an unresolvable .local name (the stock
// streamer never connects those, camera-ai.md section 4). We must still connect, learning
// the peer's address from its connectivity checks.
func TestMDNSOnlyOfferConnects(t *testing.T) {
	r := newRig(t, Config{ConnectTimeout: 5 * time.Second})
	c := newClient(t)
	re := regexp.MustCompile(`(a=candidate:\S+ \d+ udp \d+ )(\S+)( \d+ typ host)`)
	n := 0
	offer := re.ReplaceAllStringFunc(c.offer, func(m string) string {
		n++
		p := re.FindStringSubmatch(m)
		return p[1] + "1f0c3c7e-58a1-4f43-9e1b-2c5d3a7b9e0" + string(rune('a'+n%6)) + ".local" + p[3]
	})
	if n == 0 {
		t.Fatal("no host candidates to rewrite")
	}
	code, answer := postCompat(t, r.http.URL, offer)
	if code != 200 {
		t.Fatalf("status %d: %s", code, answer)
	}
	c.connect(t, answer)
	c.waitPackets(t, 50)
	_ = c.pc.Close()
	waitSessions(t, r.srv, 0, 20*time.Second)
}

func TestSparseOfferIsAnswered(t *testing.T) {
	r := newRig(t, Config{ConnectTimeout: time.Second})
	c := newClient(t)
	defer c.pc.Close()
	var keep []string
	for _, l := range strings.Split(c.offer, "\r\n") {
		if strings.HasPrefix(l, "a=fmtp:") || strings.HasPrefix(l, "a=ice-options") {
			continue
		}
		keep = append(keep, l)
	}
	code, answer := postCompat(t, r.http.URL, strings.Join(keep, "\n"))
	if code != 200 || !strings.Contains(answer, "H264/90000") {
		t.Fatalf("status %d: %s", code, answer)
	}
	waitSessions(t, r.srv, 0, 5*time.Second)
}

func TestBadRequests(t *testing.T) {
	r := newRig(t, Config{})
	cases := []struct {
		body string
		want int
	}{
		{"not base64 !!!", 400},
		{base64.StdEncoding.EncodeToString([]byte("not json")), 400},
		{base64.StdEncoding.EncodeToString([]byte(`{"type":"answer","sdp":"v=0"}`)), 400},
		{base64.StdEncoding.EncodeToString([]byte(`{"type":"offer","sdp":"v=0\r\nm=audio 9 RTP/AVP 0\r\n"}`)), 400},
	}
	for _, tc := range cases {
		resp, err := http.Post(r.http.URL+"/call/webrtc_local", "text/plain", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%q: status %d want %d", tc.body, resp.StatusCode, tc.want)
		}
	}
	resp, _ := http.Get(r.http.URL + "/call/webrtc_local")
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET: %d", resp.StatusCode)
	}
	if r.srv.Stats().Active != 0 {
		t.Fatal("bad requests left sessions")
	}
}

func TestRawJSONBody(t *testing.T) {
	r := newRig(t, Config{ConnectTimeout: time.Second})
	c := newClient(t)
	defer c.pc.Close()
	body, _ := json.Marshal(sdpJSON{Type: "offer", SDP: c.offer})
	resp, err := http.Post(r.http.URL+"/call/webrtc_local", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ans sdpJSON
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil || ans.Type != "answer" {
		t.Fatalf("raw JSON reply: %v", err)
	}
}

func TestWHEP(t *testing.T) {
	r := newRig(t, Config{ConnectTimeout: 5 * time.Second})
	c := newClient(t)
	defer c.pc.Close()
	resp, err := http.Post(r.http.URL+"/whep", "application/sdp", strings.NewReader(c.offer))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 201 || resp.Header.Get("Location") == "" {
		t.Fatalf("status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	c.connect(t, string(b))
	c.waitPackets(t, 30)
	req, _ := http.NewRequest(http.MethodDelete, r.http.URL+resp.Header.Get("Location"), nil)
	dresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	dresp.Body.Close()
	if dresp.StatusCode != 200 {
		t.Fatalf("delete: %d", dresp.StatusCode)
	}
	waitSessions(t, r.srv, 0, 5*time.Second)
}

func TestLimitAndEviction(t *testing.T) {
	r := newRig(t, Config{MaxSessions: 2, ConnectTimeout: 10 * time.Second})
	// two offers that never connect fill the table; a third evicts the oldest
	for i := 0; i < 3; i++ {
		c := newClient(t)
		code, _ := postCompat(t, r.http.URL, c.offer)
		_ = c.pc.Close()
		if code != 200 {
			t.Fatalf("offer %d: %d", i, code)
		}
	}
	if a := r.srv.Stats().Active; a != 2 {
		t.Fatalf("active %d", a)
	}
}

func openFDs() int {
	for _, d := range []string{"/proc/self/fd", "/dev/fd"} {
		f, err := os.Open(d)
		if err != nil {
			continue
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err == nil {
			return len(names) - 1 // minus the descriptor used to list
		}
	}
	return -1
}

// 30 connect/disconnect cycles plus 10 offers that never connect: every session must be
// freed and sockets and goroutines must return to the baseline (camera-ai.md section 10,
// test 3).
func TestNoLeaks(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	r := newRig(t, Config{MaxSessions: 64, ConnectTimeout: 4 * time.Second})
	cycle := func() {
		c := newClient(t)
		code, ans := postCompat(t, r.http.URL, c.offer)
		if code != 200 {
			t.Fatalf("status %d", code)
		}
		c.connect(t, ans)
		c.waitPackets(t, 5)
		_ = c.pc.Close()
	}
	cycle() // warm up pion's lazy globals
	waitSessions(t, r.srv, 0, 20*time.Second)
	time.Sleep(500 * time.Millisecond)
	baseFD, baseG := openFDs(), runtime.NumGoroutine()

	for i := 0; i < 30; i++ {
		cycle()
	}
	for i := 0; i < 10; i++ {
		c := newClient(t)
		if code, _ := postCompat(t, r.http.URL, c.offer); code != 200 {
			t.Fatalf("status %d", code)
		}
		_ = c.pc.Close() // never applies the answer
	}
	waitSessions(t, r.srv, 0, 30*time.Second)
	st := r.srv.Stats()
	if st.Total != 41 || st.Closed != 41 || st.TimedOut < 10 {
		t.Fatalf("stats %+v", st)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		fd, g := openFDs(), runtime.NumGoroutine()
		if fd <= baseFD+2 && g <= baseG+4 {
			t.Logf("fds %d (base %d), goroutines %d (base %d)", fd, baseFD, g, baseG)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("leak: fds %d (base %d), goroutines %d (base %d)", fd, baseFD, g, baseG)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
