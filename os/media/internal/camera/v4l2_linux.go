//go:build linux

package camera

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		if e == unix.EINTR {
			continue
		}
		if e != 0 {
			return e
		}
		return nil
	}
}

// v4l2Device is an open V4L2 capture node streaming with mmap buffers.
type v4l2Device struct {
	path    string
	fd      int
	bufs    [][]byte
	info    DeviceInfo
	started bool
}

// probeDevice opens path and reports what it can do, without streaming.
func probeDevice(path string) (DeviceInfo, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return DeviceInfo{}, err
	}
	defer unix.Close(fd)
	return queryInfo(fd, path)
}

func queryInfo(fd int, path string) (DeviceInfo, error) {
	var c v4l2Capability
	if err := ioctl(fd, vidiocQueryCap, unsafe.Pointer(&c)); err != nil {
		return DeviceInfo{}, fmt.Errorf("QUERYCAP: %w", err)
	}
	caps := c.Capabilities
	if caps&capDeviceCaps != 0 {
		caps = c.DeviceCaps
	}
	info := DeviceInfo{
		Path:      path,
		Driver:    cstr(c.Driver[:]),
		Card:      cstr(c.Card[:]),
		Bus:       cstr(c.BusInfo[:]),
		Capture:   caps&capVideoCapture != 0,
		Streaming: caps&capStreaming != 0,
	}
	if !info.Capture {
		return info, nil
	}
	for i := uint32(0); i < 32; i++ {
		d := v4l2FmtDesc{Index: i, Type: bufTypeVideoCapture}
		if err := ioctl(fd, vidiocEnumFmt, unsafe.Pointer(&d)); err != nil {
			break
		}
		info.Formats = append(info.Formats, FourCC(d.PixelFormat))
		switch d.PixelFormat {
		case fmtH264:
			info.H264 = true
		case fmtMJPEG:
			info.MJPEG = true
		}
	}
	return info, nil
}

// openDevice opens path and starts H.264 streaming at the requested mode.
func openDevice(path string, width, height, fps int) (*v4l2Device, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	d := &v4l2Device{path: path, fd: fd}
	if err := d.setup(width, height, fps); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *v4l2Device) setup(width, height, fps int) error {
	info, err := queryInfo(d.fd, d.path)
	if err != nil {
		return err
	}
	if !info.Capture || !info.Streaming {
		return fmt.Errorf("%s is not a streaming capture node", d.path)
	}
	if !info.H264 {
		return fmt.Errorf("%s offers no H.264 (formats %v)", d.path, info.Formats)
	}

	var f v4l2Format
	f.Type = bufTypeVideoCapture
	pix := (*v4l2PixFormat)(unsafe.Pointer(&f.Union[0]))
	pix.Width = uint32(width)
	pix.Height = uint32(height)
	pix.PixelFormat = fmtH264
	pix.Field = fieldAny
	if err := ioctl(d.fd, vidiocSFmt, unsafe.Pointer(&f)); err != nil {
		return fmt.Errorf("S_FMT H264 %dx%d: %w", width, height, err)
	}
	if pix.PixelFormat != fmtH264 {
		return fmt.Errorf("driver switched format to %s", FourCC(pix.PixelFormat))
	}
	info.Width, info.Height = int(pix.Width), int(pix.Height)

	if fps > 0 {
		p := v4l2StreamParm{Type: bufTypeVideoCapture, TPFNum: 1, TPFDen: uint32(fps)}
		if err := ioctl(d.fd, vidiocSParm, unsafe.Pointer(&p)); err == nil && p.TPFNum > 0 {
			info.FPS = float64(p.TPFDen) / float64(p.TPFNum)
		}
	}

	rb := v4l2RequestBuffers{Count: 4, Type: bufTypeVideoCapture, Memory: memoryMmap}
	if err := ioctl(d.fd, vidiocReqBufs, unsafe.Pointer(&rb)); err != nil {
		return fmt.Errorf("REQBUFS: %w", err)
	}
	if rb.Count < 2 {
		return fmt.Errorf("driver gave %d buffers", rb.Count)
	}
	for i := uint32(0); i < rb.Count; i++ {
		b := v4l2Buffer{Index: i, Type: bufTypeVideoCapture, Memory: memoryMmap}
		if err := ioctl(d.fd, vidiocQueryBuf, unsafe.Pointer(&b)); err != nil {
			return fmt.Errorf("QUERYBUF %d: %w", i, err)
		}
		m, err := unix.Mmap(d.fd, int64(uint32(b.M)), int(b.Length), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			return fmt.Errorf("mmap %d: %w", i, err)
		}
		d.bufs = append(d.bufs, m)
	}
	for i := range d.bufs {
		b := v4l2Buffer{Index: uint32(i), Type: bufTypeVideoCapture, Memory: memoryMmap}
		if err := ioctl(d.fd, vidiocQBuf, unsafe.Pointer(&b)); err != nil {
			return fmt.Errorf("QBUF %d: %w", i, err)
		}
	}
	t := int32(bufTypeVideoCapture)
	if err := ioctl(d.fd, vidiocStreamOn, unsafe.Pointer(&t)); err != nil {
		return fmt.Errorf("STREAMON: %w", err)
	}
	d.started = true
	d.info = info
	return nil
}

// errStall means no frame arrived within the read timeout.
var errStall = errors.New("no frame from camera")

// Read waits up to timeout for one buffer and copies it out.
func (d *v4l2Device) Read(timeout time.Duration) ([]byte, error) {
	fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil, errStall
		}
		n, err := unix.Poll(fds, int(left/time.Millisecond)+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("poll: %w", err)
		}
		if n == 0 {
			return nil, errStall
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 && fds[0].Revents&unix.POLLIN == 0 {
			return nil, fmt.Errorf("camera gone (poll revents %#x)", fds[0].Revents)
		}
		b := v4l2Buffer{Type: bufTypeVideoCapture, Memory: memoryMmap}
		if err := ioctl(d.fd, vidiocDQBuf, unsafe.Pointer(&b)); err != nil {
			if err == unix.EAGAIN {
				continue
			}
			return nil, fmt.Errorf("DQBUF: %w", err)
		}
		var out []byte
		const flagError = 0x40 // V4L2_BUF_FLAG_ERROR
		if int(b.Index) < len(d.bufs) && b.Flags&flagError == 0 {
			n := int(b.BytesUsed)
			if n > len(d.bufs[b.Index]) {
				n = len(d.bufs[b.Index])
			}
			out = make([]byte, n)
			copy(out, d.bufs[b.Index][:n])
		}
		if err := ioctl(d.fd, vidiocQBuf, unsafe.Pointer(&b)); err != nil {
			return nil, fmt.Errorf("QBUF: %w", err)
		}
		if len(out) == 0 {
			continue
		}
		return out, nil
	}
}

func (d *v4l2Device) Info() DeviceInfo { return d.info }

// Close stops streaming and releases every buffer and the descriptor.
func (d *v4l2Device) Close() error {
	if d.started {
		t := int32(bufTypeVideoCapture)
		_ = ioctl(d.fd, vidiocStreamOff, unsafe.Pointer(&t))
		d.started = false
	}
	for _, m := range d.bufs {
		_ = unix.Munmap(m)
	}
	d.bufs = nil
	if d.fd >= 0 {
		// release the kernel buffer queue before closing (REQBUFS count 0)
		rb := v4l2RequestBuffers{Count: 0, Type: bufTypeVideoCapture, Memory: memoryMmap}
		_ = ioctl(d.fd, vidiocReqBufs, unsafe.Pointer(&rb))
		err := unix.Close(d.fd)
		d.fd = -1
		return err
	}
	return nil
}

func v4l2Supported() bool { return true }
