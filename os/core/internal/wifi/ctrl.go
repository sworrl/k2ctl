package wifi

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Ctrl sends one command on wpa_supplicant's control interface and returns the reply.
// Swapped in tests.
type Ctrl func(ctx context.Context, cmd string) (string, error)

var ctrlSeq atomic.Int64

// SocketCtrl talks to wpa_supplicant's control interface: a unix datagram socket at
// <ctrlDir>/<iface>. The client binds its own socket in localDir so replies can come back,
// sends the text command, and reads one reply. Unsolicited event messages start with "<" and
// are skipped (they only arrive after ATTACH, which k2core never sends).
func SocketCtrl(ctrlDir, iface, localDir string) Ctrl {
	return func(ctx context.Context, cmd string) (string, error) {
		local := filepath.Join(localDir, fmt.Sprintf("k2core-wpa-%d-%d", os.Getpid(), ctrlSeq.Add(1)))
		os.Remove(local)
		laddr := &net.UnixAddr{Name: local, Net: "unixgram"}
		raddr := &net.UnixAddr{Name: filepath.Join(ctrlDir, iface), Net: "unixgram"}
		conn, err := net.DialUnix("unixgram", laddr, raddr)
		if err != nil {
			return "", fmt.Errorf("wpa_supplicant control socket %s: %w", raddr.Name, err)
		}
		defer os.Remove(local)
		defer conn.Close()
		dl := time.Now().Add(10 * time.Second)
		if d, ok := ctx.Deadline(); ok && d.Before(dl) {
			dl = d
		}
		conn.SetDeadline(dl)
		if _, err := conn.Write([]byte(cmd)); err != nil {
			return "", fmt.Errorf("wpa_supplicant %s: %w", firstWord(cmd), err)
		}
		buf := make([]byte, 64*1024)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return "", fmt.Errorf("wpa_supplicant %s: %w", firstWord(cmd), err)
			}
			reply := string(buf[:n])
			if strings.HasPrefix(reply, "<") {
				continue
			}
			return reply, nil
		}
	}
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i]
	}
	return s
}
