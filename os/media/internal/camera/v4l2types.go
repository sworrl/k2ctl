package camera

import "unsafe"

// V4L2 user API structures (linux/videodev2.h, kernel 5.4, the K2's kernel). Only the
// fields k2cam touches are named; the rest is kept as raw bytes so the sizes match the
// kernel's on both 32-bit ARM (the printer) and 64-bit hosts (development).

const (
	bufTypeVideoCapture = 1
	memoryMmap          = 1
	fieldAny            = 0

	capVideoCapture = 0x00000001
	capStreaming    = 0x04000000
	capDeviceCaps   = 0x80000000

	// fourcc codes
	fmtH264  = 'H' | '2'<<8 | '6'<<16 | '4'<<24
	fmtMJPEG = 'M' | 'J'<<8 | 'P'<<16 | 'G'<<24
)

type v4l2Capability struct {
	Driver       [16]byte
	Card         [32]byte
	BusInfo      [32]byte
	Version      uint32
	Capabilities uint32
	DeviceCaps   uint32
	Reserved     [3]uint32
}

type v4l2FmtDesc struct {
	Index       uint32
	Type        uint32
	Flags       uint32
	Description [32]byte
	PixelFormat uint32
	Reserved    [4]uint32
}

// v4l2Format: the union inside holds pointers in one member (v4l2_window), so it is
// pointer-aligned. The zero-length uintptr array reproduces that alignment.
type v4l2Format struct {
	Type  uint32
	_     [0]uintptr
	Union [200]byte
}

// v4l2PixFormat is the start of v4l2Format.Union for capture formats.
type v4l2PixFormat struct {
	Width        uint32
	Height       uint32
	PixelFormat  uint32
	Field        uint32
	BytesPerLine uint32
	SizeImage    uint32
	Colorspace   uint32
	Priv         uint32
	Flags        uint32
	YcbcrEnc     uint32
	Quantization uint32
	XferFunc     uint32
}

type v4l2StreamParm struct {
	Type uint32
	// v4l2_captureparm
	Capability   uint32
	CaptureMode  uint32
	TPFNum       uint32 // timeperframe.numerator
	TPFDen       uint32 // timeperframe.denominator
	ExtendedMode uint32
	ReadBuffers  uint32
	Reserved     [4]uint32
	_            [200 - 40]byte // rest of the 200-byte union
}

type v4l2RequestBuffers struct {
	Count        uint32
	Type         uint32
	Memory       uint32
	Capabilities uint32
	Reserved     [1]uint32
}

// v4l2Buffer with the kernel's native struct timeval (two C longs). Go's int matches C
// long on Linux for both arm and amd64/arm64.
type v4l2Buffer struct {
	Index     uint32
	Type      uint32
	BytesUsed uint32
	Flags     uint32
	Field     uint32
	TsSec     int
	TsUsec    int
	Timecode  [16]byte
	Sequence  uint32
	Memory    uint32
	M         uintptr // union: offset / userptr / planes / fd
	Length    uint32
	Reserved2 uint32
	RequestFD uint32
}

const ptrSize = unsafe.Sizeof(uintptr(0))

// Expected kernel sizes: 32-bit / 64-bit.
const (
	sizeCapability = 104
	sizeFmtDesc    = 64
	sizeFormat     = 4 + (ptrSize-4)*1 + 200 // 204 / 208
	sizeStreamParm = 204
	sizeReqBufs    = 20
	sizeBuffer     = 68 + (ptrSize/8)*20 // 68 / 88
)

// Compile-time size checks: a wrong layout fails the build (index out of range), on
// every GOARCH including the arm cross build.
var (
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2Capability{})-sizeCapability]
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2FmtDesc{})-sizeFmtDesc]
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2Format{})-sizeFormat]
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2StreamParm{})-sizeStreamParm]
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2RequestBuffers{})-sizeReqBufs]
	_ = [1]struct{}{}[unsafe.Sizeof(v4l2Buffer{})-sizeBuffer]
)

// ioctl request encoding (asm-generic/ioctl.h, used by arm and x86).
const (
	iocWrite = 1
	iocRead  = 2
)

func ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'V'<<8 | nr }

var (
	vidiocQueryCap  = ioc(iocRead, 0, unsafe.Sizeof(v4l2Capability{}))
	vidiocEnumFmt   = ioc(iocRead|iocWrite, 2, unsafe.Sizeof(v4l2FmtDesc{}))
	vidiocGFmt      = ioc(iocRead|iocWrite, 4, unsafe.Sizeof(v4l2Format{}))
	vidiocSFmt      = ioc(iocRead|iocWrite, 5, unsafe.Sizeof(v4l2Format{}))
	vidiocReqBufs   = ioc(iocRead|iocWrite, 8, unsafe.Sizeof(v4l2RequestBuffers{}))
	vidiocQueryBuf  = ioc(iocRead|iocWrite, 9, unsafe.Sizeof(v4l2Buffer{}))
	vidiocQBuf      = ioc(iocRead|iocWrite, 15, unsafe.Sizeof(v4l2Buffer{}))
	vidiocDQBuf     = ioc(iocRead|iocWrite, 17, unsafe.Sizeof(v4l2Buffer{}))
	vidiocStreamOn  = ioc(iocWrite, 18, unsafe.Sizeof(int32(0)))
	vidiocStreamOff = ioc(iocWrite, 19, unsafe.Sizeof(int32(0)))
	vidiocSParm     = ioc(iocRead|iocWrite, 22, unsafe.Sizeof(v4l2StreamParm{}))
)

// FourCC renders a pixel format code as text.
func FourCC(v uint32) string {
	b := []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	return string(b)
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
