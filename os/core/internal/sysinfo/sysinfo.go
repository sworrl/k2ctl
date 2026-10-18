// Package sysinfo reads system facts, collects logs into a local archive, and wraps the few
// system actions k2core offers (reboot, local update, NTP servers). Nothing here talks to the
// network.
package sysinfo

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/wifi"
)

type Disk struct {
	Path    string `json:"path"`
	TotalMB int64  `json:"total_mb"`
	FreeMB  int64  `json:"free_mb"`
}

type Info struct {
	Hostname         string          `json:"hostname"`
	UptimeS          int64           `json:"uptime_s"`
	Load             string          `json:"load"`
	MemTotalKB       int64           `json:"mem_total_kb"`
	MemAvailKB       int64           `json:"mem_avail_kb"`
	Disk             Disk            `json:"disk"`
	OS               string          `json:"os"`
	Kernel           string          `json:"kernel"`
	K2coreVersion    string          `json:"k2core_version"`
	KlipperVersion   string          `json:"klipper_version"`
	MoonrakerVersion string          `json:"moonraker_version"`
	MCUVersions      json.RawMessage `json:"mcu_versions"`
	IPs              []string        `json:"ips"`
}

// Short is the subset k2core_status carries.
type Short struct {
	Hostname string   `json:"hostname"`
	UptimeS  int64    `json:"uptime_s"`
	IPs      []string `json:"ips"`
}

type Manager struct {
	cfg     *config.Config
	Run     wifi.Runner
	Version string
}

func New(cfg *config.Config, version string) *Manager {
	return &Manager{cfg: cfg, Run: wifi.ExecRunner, Version: version}
}

func (m *Manager) Short() Short {
	h, _ := os.Hostname()
	return Short{Hostname: h, UptimeS: uptime(), IPs: IPs()}
}

func (m *Manager) Info() Info {
	in := Info{K2coreVersion: m.Version, MCUVersions: json.RawMessage("null")}
	in.Hostname, _ = os.Hostname()
	in.UptimeS = uptime()
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 3 {
			in.Load = strings.Join(f[:3], " ")
		}
	}
	mem := readKV("/proc/meminfo", ":")
	in.MemTotalKB = kb(mem["MemTotal"])
	in.MemAvailKB = kb(mem["MemAvailable"])
	in.Disk = DiskUsage(filepath.Dir(m.cfg.Paths.Gcodes))
	rel := readKV("/etc/openwrt_release", "=")
	in.OS = strings.Trim(rel["DISTRIB_DESCRIPTION"], "'\"")
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		in.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(m.cfg.Paths.MCUVersion); err == nil && json.Valid(b) {
		in.MCUVersions = json.RawMessage(b)
	}
	in.IPs = IPs()
	return in
}

// SystemVersionPath is the stock file with the printer's hardware and software versions.
var SystemVersionPath = "/mnt/UDISK/creality/userdata/config/system_version.json"

// ModelVersion builds the device-socket modelVersion string in the stock shape
// ("printer hw ver:...;printer sw ver:...;DWIN hw ver:<board>;DWIN sw ver:<version>;",
// network-cloud.md appendix A) from system_version.json and the U-Boot environment
// (fw_printenv board / version, which is what the stock OTA scripts read). A field that
// cannot be read is left empty, so all four fields are always present. On the K2 all of
// these are "CR0CN200400C10" and "1.1.7.0" style strings.
func (m *Manager) ModelVersion(ctx context.Context) string {
	var sv struct {
		Sys string `json:"sys_version"`
		HW  string `json:"hw_version"`
	}
	if b, err := os.ReadFile(SystemVersionPath); err == nil {
		json.Unmarshal(b, &sv)
	}
	board, version := sv.HW, sv.Sys
	if out, err := m.Run(ctx, "fw_printenv", "board"); err == nil {
		if v := envValue(out); v != "" {
			board = v
		}
	}
	if out, err := m.Run(ctx, "fw_printenv", "version"); err == nil {
		if v := envValue(out); v != "" {
			version = v
		}
	}
	return fmt.Sprintf("printer hw ver:%s;printer sw ver:%s;DWIN hw ver:%s;DWIN sw ver:%s;", sv.HW, sv.Sys, board, version)
}

// envValue takes the value out of one fw_printenv line ("version=1.1.7.0").
func envValue(out string) string {
	out = strings.TrimSpace(out)
	if i := strings.Index(out, "="); i >= 0 {
		return strings.TrimSpace(out[i+1:])
	}
	return out
}

// DiskUsage returns size and free space of the filesystem holding path.
func DiskUsage(path string) Disk {
	d := Disk{Path: path}
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) == nil {
		bs := int64(st.Bsize)
		d.TotalMB = int64(st.Blocks) * bs >> 20
		d.FreeMB = int64(st.Bavail) * bs >> 20
	}
	return d
}

// IPs lists non-loopback IPv4 addresses.
func IPs() []string {
	out := []string{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && ipn.IP.To4() != nil {
			out = append(out, ipn.IP.String())
		}
	}
	return out
}

func uptime() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return int64(v)
}

func readKV(path, sep string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), sep); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func kb(s string) int64 {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseInt(f[0], 10, 64)
	return v
}

// CollectLogs writes a tar.gz of the local logs to the log dir and returns its path and
// size. Big logs are cut to their last 2 MiB. Old archives beyond the keep count are removed.
func (m *Manager) CollectLogs(ctx context.Context, now time.Time) (string, int64, error) {
	dir := m.cfg.Paths.LogDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, "k2core-logs-"+now.Format("20060102-150405")+".tar.gz")
	f, err := os.Create(path)
	if err != nil {
		return "", 0, err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	const tail = 2 << 20
	files := map[string]string{
		"k2core.log":     m.cfg.Log.File,
		"k2core.log.1":   m.cfg.Log.File + ".1",
		"klippy.log":     filepath.Join(m.cfg.Paths.PrinterLogs, "klippy.log"),
		"moonraker.log":  filepath.Join(m.cfg.Paths.PrinterLogs, "moonraker.log"),
		"faults.json":    filepath.Join(m.cfg.Paths.StateDir, "faults.json"),
		"mcu_update.log": "/tmp/mcu_update.log",
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if b, err := readTail(files[n], tail); err == nil {
			addFile(tw, n, b, now)
		}
	}
	for name, cmd := range map[string][]string{"logread.txt": {"logread"}, "dmesg.txt": {"dmesg"}} {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out, err := m.Run(cctx, cmd[0], cmd[1:]...)
		cancel()
		if err == nil {
			addFile(tw, name, []byte(out), now)
		}
	}
	cfg, _ := json.MarshalIndent(m.cfg.Redacted(), "", "  ")
	addFile(tw, "core.json", cfg, now)
	tw.Close()
	gz.Close()
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	m.pruneArchives()
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	return path, st.Size(), nil
}

func (m *Manager) pruneArchives() {
	keep := m.cfg.System.LogArchivesKeep
	if keep <= 0 {
		keep = 5
	}
	matches, _ := filepath.Glob(filepath.Join(m.cfg.Paths.LogDir, "k2core-logs-*.tar.gz"))
	sort.Strings(matches)
	for len(matches) > keep {
		os.Remove(matches[0])
		matches = matches[1:]
	}
}

func readTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > n {
		f.Seek(st.Size()-n, io.SeekStart)
	}
	return io.ReadAll(f)
}

func addFile(tw *tar.Writer, name string, b []byte, now time.Time) {
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: now})
	tw.Write(b)
}

// Reboot runs "reboot" after a short delay so the reply can go out first.
func (m *Manager) Reboot() {
	go func() {
		time.Sleep(2 * time.Second)
		m.Run(context.Background(), "reboot")
	}()
}

// CheckUpdatePath validates a local update image path against the allowed folders.
func (m *Manager) CheckUpdatePath(p string) (string, error) {
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) || !strings.HasSuffix(clean, ".img") {
		return "", fmt.Errorf("path must be an absolute .img file")
	}
	ok := false
	for _, d := range m.cfg.System.UpdateDirs {
		if strings.HasPrefix(clean, filepath.Clean(d)+string(filepath.Separator)) {
			ok = true
		}
	}
	if !ok {
		return "", fmt.Errorf("update images must be under %s", strings.Join(m.cfg.System.UpdateDirs, " or "))
	}
	st, err := os.Stat(clean)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", clean)
	}
	return clean, nil
}

// StartUpdate runs the stock local update script on the image, detached.
func (m *Manager) StartUpdate(path string) error {
	go m.Run(context.Background(), m.cfg.System.UpdateScript, path)
	return nil
}

// ApplyNTP sets OpenWrt's ntpd servers through uci when they differ, turns off DHCP-provided
// servers, and restarts sysntpd. Returns true when it changed something.
func (m *Manager) ApplyNTP(ctx context.Context) (bool, error) {
	if !m.cfg.NTP.Manage || len(m.cfg.NTP.Servers) == 0 {
		return false, nil
	}
	cur, _ := m.Run(ctx, "uci", "-q", "get", "system.ntp.server")
	dhcp, _ := m.Run(ctx, "uci", "-q", "get", "system.ntp.use_dhcp")
	want := strings.Join(m.cfg.NTP.Servers, " ")
	if strings.Join(strings.Fields(cur), " ") == want && strings.TrimSpace(dhcp) == "0" {
		return false, nil
	}
	cmds := [][]string{{"uci", "-q", "delete", "system.ntp.server"}}
	for _, s := range m.cfg.NTP.Servers {
		if strings.ContainsAny(s, " '\";\n") {
			return false, fmt.Errorf("bad ntp server %q", s)
		}
		cmds = append(cmds, []string{"uci", "add_list", "system.ntp.server=" + s})
	}
	cmds = append(cmds, []string{"uci", "set", "system.ntp.use_dhcp=0"}, []string{"uci", "commit", "system"},
		[]string{"/etc/init.d/sysntpd", "restart"})
	for i, c := range cmds {
		if _, err := m.Run(ctx, c[0], c[1:]...); err != nil && i > 0 {
			return false, err
		}
	}
	return true, nil
}

// Beep runs the beep script for the given seconds.
func Beep(cfg config.SoundConfig, run wifi.Runner, seconds float64) error {
	if !cfg.Enabled {
		return nil
	}
	if seconds < 0.05 {
		seconds = 0.05
	}
	if seconds > 2 {
		seconds = 2
	}
	// beep.sh exports the GPIO, which would cut a playing tune short: wait for it
	tuneMu.Lock()
	defer tuneMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := run(ctx, cfg.BeepScript, strconv.FormatFloat(seconds, 'f', 2, 64))
	return err
}
