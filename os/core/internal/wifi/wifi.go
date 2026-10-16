// Package wifi drives wpa_supplicant through its control interface (hostap's documented
// text protocol over a unix datagram socket). wpa_cli is not on the K2 image. On the K2
// wpa_supplicant runs with -iwlan0 -Dnl80211 -c /etc/wifi/wpa_supplicant/wpa_supplicant.conf
// (system-boot.md 6.5), whose ctrl_interface is /etc/wifi/wpa_supplicant/sockets and which has
// update_config=1, so SAVE_CONFIG works.
package wifi

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// Runner runs a command and returns stdout. Swapped in tests.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner runs real commands with no shell.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return string(out), fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(string(ee.Stderr)))
		}
		return string(out), fmt.Errorf("%s: %v", name, err)
	}
	return string(out), nil
}

type Manager struct {
	cfg config.WifiConfig
	// Run starts wpa_supplicant and udhcpc. Ctrl talks to the control socket.
	Run  Runner
	Ctrl Ctrl
	// ScanWait is how long to wait between "scan" and "scan_results".
	ScanWait time.Duration
}

func New(cfg config.WifiConfig) *Manager {
	return &Manager{cfg: cfg, Run: ExecRunner, Ctrl: SocketCtrl(cfg.CtrlDir, cfg.Iface, cfg.LocalDir),
		ScanWait: 3 * time.Second}
}

type Status struct {
	Iface  string `json:"iface"`
	State  string `json:"state"`
	SSID   string `json:"ssid"`
	BSSID  string `json:"bssid"`
	IP     string `json:"ip"`
	Freq   int    `json:"freq"`
	Signal int    `json:"signal"`
}

type Network struct {
	SSID   string `json:"ssid"`
	BSSID  string `json:"bssid"`
	Freq   int    `json:"freq"`
	Signal int    `json:"signal"`
	Secure bool   `json:"secure"`
}

// cli sends one control command. The first word is the command name, sent upper case.
// Replies starting with FAIL become errors (the command name only, never the arguments, which
// can hold the key).
func (m *Manager) cli(ctx context.Context, args ...string) (string, error) {
	args = append([]string{strings.ToUpper(args[0])}, args[1:]...)
	out, err := m.Ctrl(ctx, strings.Join(args, " "))
	if err != nil {
		return out, err
	}
	if t := strings.TrimSpace(out); strings.HasPrefix(t, "FAIL") {
		return out, fmt.Errorf("wpa_supplicant %s: %s", args[0], t)
	}
	return out, nil
}

// Status reads STATUS and SIGNAL_POLL.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	st := Status{Iface: m.cfg.Iface}
	out, err := m.cli(ctx, "status")
	if err != nil {
		return st, err
	}
	kv := parseKV(out)
	st.State = kv["wpa_state"]
	st.SSID = kv["ssid"]
	st.BSSID = kv["bssid"]
	st.IP = kv["ip_address"]
	st.Freq, _ = strconv.Atoi(kv["freq"])
	if st.IP == "" {
		st.IP = ifaceIP(m.cfg.Iface)
	}
	if sig, err := m.cli(ctx, "signal_poll"); err == nil {
		st.Signal, _ = strconv.Atoi(parseKV(sig)["RSSI"])
	}
	return st, nil
}

// Scan triggers a scan and returns one entry per SSID, strongest first.
func (m *Manager) Scan(ctx context.Context) ([]Network, error) {
	// FAIL-BUSY means a scan is already running; its results are fine too.
	if _, err := m.cli(ctx, "scan"); err != nil && !strings.Contains(err.Error(), "FAIL-BUSY") {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(m.ScanWait):
	}
	out, err := m.cli(ctx, "scan_results")
	if err != nil {
		return nil, err
	}
	return ParseScan(out), nil
}

// ParseScan reads "bssid / frequency / signal level / flags / ssid" rows.
func ParseScan(out string) []Network {
	best := map[string]Network{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 5 || strings.Count(f[0], ":") != 5 {
			continue
		}
		n := Network{BSSID: f[0], SSID: f[4]}
		n.Freq, _ = strconv.Atoi(f[1])
		n.Signal, _ = strconv.Atoi(f[2])
		n.Secure = strings.Contains(f[3], "WPA") || strings.Contains(f[3], "RSN") || strings.Contains(f[3], "WEP") || strings.Contains(f[3], "SAE")
		if n.SSID == "" {
			continue
		}
		if cur, ok := best[n.SSID]; !ok || n.Signal > cur.Signal {
			best[n.SSID] = n
		}
	}
	out2 := make([]Network, 0, len(best))
	for _, n := range best {
		out2 = append(out2, n)
	}
	sort.Slice(out2, func(i, j int) bool { return out2[i].Signal > out2[j].Signal })
	return out2
}

// Connect adds or updates a network and selects it. An empty psk means an open network.
// The passphrase is turned into the 64-hex WPA key here, so it is never written in clear.
func (m *Manager) Connect(ctx context.Context, ssid, psk string, hidden bool) (int, error) {
	if l := len(ssid); l < 1 || l > 32 {
		return 0, errors.New("ssid must be 1 to 32 bytes")
	}
	key := ""
	switch l := len(psk); {
	case l == 0:
	case l == 64 && isHex(psk):
		key = strings.ToLower(psk)
	case l >= 8 && l <= 63:
		key = hex.EncodeToString(pbkdf2SHA1([]byte(psk), []byte(ssid), 4096, 32))
	default:
		return 0, errors.New("passphrase must be 8 to 63 characters, or 64 hex digits")
	}
	id, err := m.find(ctx, ssid)
	if err != nil {
		return 0, err
	}
	if id < 0 {
		out, err := m.cli(ctx, "add_network")
		if err != nil {
			return 0, err
		}
		id, err = strconv.Atoi(lastLine(out))
		if err != nil {
			return 0, fmt.Errorf("add_network: %q", out)
		}
	}
	sid := strconv.Itoa(id)
	steps := [][]string{{"set_network", sid, "ssid", hex.EncodeToString([]byte(ssid))}}
	if key == "" {
		steps = append(steps, []string{"set_network", sid, "key_mgmt", "NONE"})
	} else {
		steps = append(steps, []string{"set_network", sid, "key_mgmt", "WPA-PSK"}, []string{"set_network", sid, "psk", key})
	}
	if hidden {
		steps = append(steps, []string{"set_network", sid, "scan_ssid", "1"})
	}
	steps = append(steps, []string{"enable_network", sid}, []string{"select_network", sid}, []string{"save_config"})
	for _, s := range steps {
		if _, err := m.cli(ctx, s...); err != nil {
			return id, err
		}
	}
	return id, nil
}

// Forget removes every saved network with this SSID.
func (m *Manager) Forget(ctx context.Context, ssid string) (int, error) {
	n := 0
	for {
		id, err := m.find(ctx, ssid)
		if err != nil {
			return n, err
		}
		if id < 0 {
			break
		}
		if _, err := m.cli(ctx, "remove_network", strconv.Itoa(id)); err != nil {
			return n, err
		}
		n++
	}
	if n > 0 {
		if _, err := m.cli(ctx, "save_config"); err != nil {
			return n, err
		}
	}
	return n, nil
}

// find returns the saved network id for ssid, or -1.
func (m *Manager) find(ctx context.Context, ssid string) (int, error) {
	out, err := m.cli(ctx, "list_networks")
	if err != nil {
		return -1, err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 2 {
			continue
		}
		id, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		if f[1] == ssid {
			return id, nil
		}
	}
	return -1, nil
}

// EnsureSupplicant starts wpa_supplicant and udhcpc when wpa_supplicant isn't running. The
// stock wifi-server used to start them. It never stops or restarts a running supplicant.
func (m *Manager) EnsureSupplicant(ctx context.Context) (bool, error) {
	if !m.cfg.StartSupplicant || processRunning("wpa_supplicant") {
		return false, nil
	}
	if _, err := os.Stat(m.cfg.SupplicantConf); err != nil {
		return false, fmt.Errorf("supplicant config: %w", err)
	}
	if _, err := m.Run(ctx, m.cfg.WpaSupplicant, "-B", "-i"+m.cfg.Iface, "-Dnl80211", "-c", m.cfg.SupplicantConf); err != nil {
		return false, err
	}
	if !processRunning("udhcpc") {
		if _, err := m.Run(ctx, m.cfg.Udhcpc, "-b", "-i", m.cfg.Iface); err != nil {
			return true, err
		}
	}
	return true, nil
}

// processRunning scans /proc for a process with this name.
func processRunning(name string) bool {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
		if err == nil && strings.TrimSpace(string(b)) == name {
			return true
		}
	}
	return false
}

func ifaceIP(name string) string {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
			return ipn.IP.String()
		}
	}
	return ""
}

func parseKV(out string) map[string]string {
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			kv[k] = v
		}
	}
	return kv
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// pbkdf2SHA1 is PBKDF2 (RFC 8018) with HMAC-SHA1, as WPA uses to derive the PSK.
func pbkdf2SHA1(pass, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha1.New, pass)
	hLen := prf.Size()
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	buf := make([]byte, 4)
	for b := 1; b <= blocks; b++ {
		prf.Reset()
		prf.Write(salt)
		buf[0], buf[1], buf[2], buf[3] = byte(b>>24), byte(b>>16), byte(b>>8), byte(b)
		prf.Write(buf)
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
