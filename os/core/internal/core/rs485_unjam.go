package core

import (
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
)

const (
	defaultKlippyLogPath = "/mnt/UDISK/printer_data/logs/klippy.log"
	defaultRS485TTYPath  = "/dev/ttyS5"
	ioctlTIOCSTI         = 0x5412
)

// crc8RS485 computes the K2 RS-485 frame CRC-8 (polynomial 0x07, initial value 0x00) over
// LEN, STATUS, FUNC and DATA (excluding HEAD 0xF7 and ADDR).
func crc8RS485(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&0x80 != 0 {
				crc = (crc << 1) ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// makeRS485BoxReply builds a valid K2 RS-485 response frame (HEAD=0xF7, ADDR, LEN, STATUS=0x00,
// FUNC, DATA, CRC) to satisfy a blocked Serialhdl_485.get_response wait for an unconnected CFS unit.
func makeRS485BoxReply(addr, fn byte) []byte {
	var payload []byte
	if fn == 0x03 {
		// GET_REMAIN_LEN expects 4 slot bytes; 0xFF means unavailable ("skip updating").
		payload = []byte{0xff, 0xff, 0xff, 0xff}
	}
	body := make([]byte, 0, 3+len(payload))
	body = append(body, byte(3+len(payload)), 0x00, fn)
	body = append(body, payload...)
	frame := make([]byte, 0, 2+len(body)+1)
	frame = append(frame, 0xf7, addr)
	frame = append(frame, body...)
	frame = append(frame, crc8RS485(body))
	return frame
}

// parsePendingRS485BoxCmd inspects the tail of klippy.log for an in-flight RS-485 CFS command
// (status 0xFF, unit addr 1..4) that is currently waiting for a response on an unconnected CFS unit.
func parsePendingRS485BoxCmd(logTail string, connected func(unit int) bool) (addr, fn byte, ok bool) {
	lines := strings.Split(logTail, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		// If a box command already finished (got response or final timeout), stop looking earlier.
		if strings.Contains(line, "[gcode:") && strings.Contains(line, "cmd_485_send_data_with_response") {
			return 0, 0, false
		}
		var hexPart string
		if idx := strings.Index(line, ", cmd = 0x"); idx >= 0 && strings.Contains(line, "retries =") {
			hexPart = strings.TrimSpace(line[idx+len(", cmd = "):])
		} else if idx := strings.Index(line, "data_send: 0x"); idx >= 0 {
			hexPart = strings.TrimSpace(line[idx+len("data_send: "):])
		}
		if hexPart == "" {
			continue
		}
		fields := strings.Fields(hexPart)
		if len(fields) < 4 {
			continue
		}
		b0, err0 := strconv.ParseUint(strings.TrimPrefix(fields[0], "0x"), 16, 8)
		b2, err2 := strconv.ParseUint(strings.TrimPrefix(fields[2], "0x"), 16, 8)
		b3, err3 := strconv.ParseUint(strings.TrimPrefix(fields[3], "0x"), 16, 8)
		if err0 != nil || err2 != nil || err3 != nil {
			continue
		}
		if b2 != 0xff {
			// Only CFS box commands use request STATUS = 0xFF (auto_addr uses 0x00).
			continue
		}
		if b0 < 1 || b0 > 4 {
			continue
		}
		if connected != nil && connected(int(b0)) {
			return 0, 0, false
		}
		return byte(b0), byte(b3), true
	}
	return 0, 0, false
}

func readFileTail(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := st.Size() - maxBytes
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func injectTTYBytes(ttyPath string, frame []byte) error {
	f, err := os.OpenFile(ttyPath, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fd := f.Fd()
	for i := range frame {
		b := frame[i]
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlTIOCSTI, uintptr(unsafe.Pointer(&b)))
		if errno != 0 {
			return errno
		}
	}
	return nil
}

// tryUnjamRS485 checks whether Klipper's G-code queue is blocked in serial_485_wrapper waiting on
// an unconnected CFS unit (T2..T4) and, if so, injects synthetic RS-485 ACK frames into /dev/ttyS5
// via TIOCSTI so Klipper's reactor immediately completes the wait without a Klipper restart.
func (s *Service) tryUnjamRS485() int {
	unjammed := 0
	for step := 0; step < 6; step++ {
		tail, err := readFileTail(defaultKlippyLogPath, 16384)
		if err != nil {
			return unjammed
		}
		sn := s.st.Snapshot()
		cv := cfs.FromSnapshot(sn)
		addr, fn, ok := parsePendingRS485BoxCmd(tail, func(unit int) bool {
			return cfsUnitConnected(cv, unit)
		})
		if !ok {
			return unjammed
		}
		frame := makeRS485BoxReply(addr, fn)
		if err := injectTTYBytes(defaultRS485TTYPath, frame); err != nil {
			s.log.Printf("rs485: TIOCSTI unjam for T%d (func 0x%02x) failed: %v", addr, fn, err)
			return unjammed
		}
		unjammed++
		s.log.Printf("rs485: injected synthetic ACK %x on %s to unblock unconnected CFS unit T%d (func 0x%02x)",
			frame, defaultRS485TTYPath, addr, fn)
		time.Sleep(250 * time.Millisecond)
	}
	return unjammed
}
