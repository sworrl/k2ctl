package wifi

import (
	"context"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

func TestPBKDF2Vector(t *testing.T) {
	// IEEE 802.11i-2004 Annex H.4 test vector.
	got := hex.EncodeToString(pbkdf2SHA1([]byte("password"), []byte("IEEE"), 4096, 32))
	if got != "f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e" {
		t.Fatal(got)
	}
}

func TestParseScan(t *testing.T) {
	out := "bssid / frequency / signal level / flags / ssid\n" +
		"aa:bb:cc:dd:ee:01\t2412\t-70\t[WPA2-PSK-CCMP][ESS]\thome\n" +
		"aa:bb:cc:dd:ee:02\t5180\t-50\t[WPA2-PSK-CCMP][ESS]\thome\n" +
		"aa:bb:cc:dd:ee:03\t2437\t-60\t[ESS]\tcafe\n" +
		"aa:bb:cc:dd:ee:04\t2437\t-40\t[ESS]\t\n"
	n := ParseScan(out)
	if len(n) != 2 || n[0].SSID != "home" || n[0].Signal != -50 || !n[0].Secure || n[1].Secure {
		t.Fatalf("%+v", n)
	}
}

// fakeSupplicant serves wpa_supplicant's control protocol on a unix datagram socket.
type fakeSupplicant struct {
	mu       sync.Mutex
	cmds     []string
	networks map[int]map[string]string
	nextID   int
	saved    int
}

func startFake(t *testing.T) (dir string, f *fakeSupplicant) {
	dir, err := os.MkdirTemp("", "wpa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "wlan0"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f = &fakeSupplicant{networks: map[int]map[string]string{0: {"ssid": "other"}}, nextID: 1}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			// An unsolicited event first: the client must skip it.
			conn.WriteToUnix([]byte("<3>CTRL-EVENT-SCAN-STARTED "), from)
			conn.WriteToUnix([]byte(f.handle(string(buf[:n]))), from)
		}
	}()
	return dir, f
}

func (f *fakeSupplicant) handle(cmd string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	w := strings.Fields(cmd)
	switch w[0] {
	case "STATUS":
		return "bssid=aa:bb:cc:dd:ee:02\nfreq=5180\nssid=home\nwpa_state=COMPLETED\nip_address=192.168.1.50\n"
	case "SIGNAL_POLL":
		return "RSSI=-52\nLINKSPEED=150\n"
	case "SCAN":
		return "FAIL-BUSY\n"
	case "SCAN_RESULTS":
		return "bssid / frequency / signal level / flags / ssid\naa:bb:cc:dd:ee:02\t5180\t-50\t[WPA2-PSK-CCMP][ESS]\thome\n"
	case "LIST_NETWORKS":
		var b strings.Builder
		b.WriteString("network id / ssid / bssid / flags\n")
		for id := 0; id < f.nextID; id++ {
			if n, ok := f.networks[id]; ok {
				b.WriteString(strings.Join([]string{itoa(id), n["ssid"], "any", ""}, "\t") + "\n")
			}
		}
		return b.String()
	case "ADD_NETWORK":
		id := f.nextID
		f.nextID++
		f.networks[id] = map[string]string{}
		return itoa(id) + "\n"
	case "SET_NETWORK":
		n := f.networks[atoi(w[1])]
		if n == nil || len(w) != 4 {
			return "FAIL\n"
		}
		v := w[3]
		if w[2] == "ssid" {
			b, _ := hex.DecodeString(v)
			v = string(b)
		}
		n[w[2]] = v
		return "OK\n"
	case "REMOVE_NETWORK":
		delete(f.networks, atoi(w[1]))
		return "OK\n"
	case "ENABLE_NETWORK", "SELECT_NETWORK":
		return "OK\n"
	case "SAVE_CONFIG":
		f.saved++
		return "OK\n"
	}
	return "UNKNOWN COMMAND\n"
}

func itoa(i int) string { return string(rune('0' + i)) }
func atoi(s string) int { return int(s[0] - '0') }

func manager(t *testing.T) (*Manager, *fakeSupplicant) {
	dir, f := startFake(t)
	cfg := config.Default().Wifi
	cfg.CtrlDir = dir
	cfg.LocalDir = dir
	m := New(cfg)
	m.ScanWait = 10 * time.Millisecond
	return m, f
}

func TestStatusAndScan(t *testing.T) {
	m, _ := manager(t)
	st, err := m.Status(context.Background())
	if err != nil || st.SSID != "home" || st.State != "COMPLETED" || st.IP != "192.168.1.50" || st.Signal != -52 || st.Freq != 5180 {
		t.Fatalf("%+v %v", st, err)
	}
	nets, err := m.Scan(context.Background())
	if err != nil || len(nets) != 1 || nets[0].SSID != "home" {
		t.Fatalf("%+v %v", nets, err)
	}
}

func TestConnectForget(t *testing.T) {
	m, f := manager(t)
	id, err := m.Connect(context.Background(), "home", "password1", false)
	if err != nil || id != 1 {
		t.Fatal(id, err)
	}
	f.mu.Lock()
	n := map[string]string{}
	for k, v := range f.networks[1] {
		n[k] = v
	}
	cmds := strings.Join(f.cmds, "\n")
	saved := f.saved
	f.mu.Unlock()
	want := hex.EncodeToString(pbkdf2SHA1([]byte("password1"), []byte("home"), 4096, 32))
	if n["ssid"] != "home" || n["psk"] != want || n["key_mgmt"] != "WPA-PSK" || saved != 1 {
		t.Fatalf("network %v saved %d", n, saved)
	}
	if strings.Contains(cmds, "password1") {
		t.Fatal("passphrase sent in clear")
	}
	for _, w := range []string{"ENABLE_NETWORK 1", "SELECT_NETWORK 1", "SAVE_CONFIG"} {
		if !strings.Contains(cmds, w) {
			t.Errorf("missing %s", w)
		}
	}
	// Connecting again reuses the saved network.
	if id, _ := m.Connect(context.Background(), "home", "", false); id != 1 {
		t.Fatalf("reuse id %d", id)
	}
	if n, err := m.Forget(context.Background(), "home"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := m.Connect(context.Background(), "home", "short", false); err == nil {
		t.Error("short passphrase accepted")
	}
}

func TestNoSocket(t *testing.T) {
	cfg := config.Default().Wifi
	cfg.CtrlDir = t.TempDir()
	cfg.LocalDir = cfg.CtrlDir
	if _, err := New(cfg).Status(context.Background()); err == nil {
		t.Fatal("want error without a supplicant socket")
	}
}
