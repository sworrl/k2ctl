package toolpath

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	magic        = "K2TP"
	version      = 1
	segmentBytes = 20
	flagTrunc    = 1 << 0
)

// Quantisation limits of the int16 0.01 mm wire coordinates.
const (
	WireMinMM = -327.68
	WireMaxMM = 327.67
)

var errFormat = errors.New("toolpath: bad stream")

// quant converts mm to 0.01 mm int16, clamping to the representable range.
func quant(v float32) int16 {
	s := math.Round(float64(v) * 100)
	if s > math.MaxInt16 {
		return math.MaxInt16
	}
	if s < math.MinInt16 {
		return math.MinInt16
	}
	return int16(s)
}

// Encode writes p in the binary format described in the package documentation.
func (p *Path) Encode(w io.Writer) error {
	if uint64(len(p.Segments)) > math.MaxUint32 { // uint64: int is 32 bits on the printer
		return fmt.Errorf("toolpath: %d segments exceed the u32 count", len(p.Segments))
	}
	if len(p.Colors) > maxColors {
		return fmt.Errorf("toolpath: %d colours exceed the u8 count", len(p.Colors))
	}
	if len(p.Types) > maxTypes+1 {
		return fmt.Errorf("toolpath: %d types exceed the u8 count", len(p.Types))
	}
	bw := bufio.NewWriterSize(w, 64<<10)
	hdr := make([]byte, 0, 64)
	hdr = append(hdr, magic...)
	hdr = append(hdr, version)
	hdr = binary.LittleEndian.AppendUint32(hdr, uint32(len(p.Segments)))
	hdr = binary.LittleEndian.AppendUint16(hdr, uint16(clampInt(p.Layers, 0, math.MaxUint16)))
	hdr = append(hdr, byte(clampInt(p.Tools, 0, math.MaxUint8)))
	hdr = append(hdr, byte(len(p.Colors)))
	for _, c := range p.Colors {
		rgb, ok := parseHexColor(c)
		if !ok {
			return fmt.Errorf("toolpath: colour %q is not #rrggbb", c)
		}
		hdr = append(hdr, rgb[:]...)
	}
	hdr = append(hdr, byte(len(p.Types)))
	for _, t := range p.Types {
		name := asciiName([]byte(t))
		hdr = append(hdr, byte(len(name)))
		hdr = append(hdr, name...)
	}
	for _, v := range p.BBox {
		hdr = binary.LittleEndian.AppendUint32(hdr, math.Float32bits(v))
	}
	var flags byte
	if p.Truncated {
		flags |= flagTrunc
	}
	hdr = append(hdr, flags)
	if _, err := bw.Write(hdr); err != nil {
		return err
	}
	var rec [segmentBytes]byte
	for i := range p.Segments {
		s := &p.Segments[i]
		le := binary.LittleEndian
		le.PutUint16(rec[0:], uint16(quant(s.X1)))
		le.PutUint16(rec[2:], uint16(quant(s.Y1)))
		le.PutUint16(rec[4:], uint16(quant(s.Z1)))
		le.PutUint16(rec[6:], uint16(quant(s.X2)))
		le.PutUint16(rec[8:], uint16(quant(s.Y2)))
		le.PutUint16(rec[10:], uint16(quant(s.Z2)))
		le.PutUint16(rec[12:], s.Layer)
		rec[14] = s.Tool
		rec[15] = s.Type
		le.PutUint32(rec[16:], uint32(clampInt64(s.Offset, 0, math.MaxUint32)))
		if _, err := bw.Write(rec[:]); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// Decode reads a stream written by Encode. Coordinates come back at 0.01 mm
// resolution; Materials is not part of the format and stays nil.
func Decode(r io.Reader) (*Path, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var fixed [13]byte
	if _, err := io.ReadFull(br, fixed[:]); err != nil {
		return nil, fmt.Errorf("%w: header: %v", errFormat, err)
	}
	if string(fixed[:4]) != magic {
		return nil, fmt.Errorf("%w: magic %q", errFormat, fixed[:4])
	}
	if fixed[4] != version {
		return nil, fmt.Errorf("%w: version %d", errFormat, fixed[4])
	}
	le := binary.LittleEndian
	count := le.Uint32(fixed[5:])
	p := &Path{
		Layers: int(le.Uint16(fixed[9:])),
		Tools:  int(fixed[11]),
	}
	ncolors := int(fixed[12])
	if ncolors > 0 {
		buf := make([]byte, 3*ncolors)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, fmt.Errorf("%w: colours: %v", errFormat, err)
		}
		p.Colors = make([]string, ncolors)
		for i := range p.Colors {
			p.Colors[i] = rgbString([3]byte{buf[3*i], buf[3*i+1], buf[3*i+2]})
		}
	}
	ntypes, err := br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("%w: types: %v", errFormat, err)
	}
	p.Types = make([]string, ntypes)
	for i := range p.Types {
		l, err := br.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("%w: type %d: %v", errFormat, i, err)
		}
		name := make([]byte, l)
		if _, err := io.ReadFull(br, name); err != nil {
			return nil, fmt.Errorf("%w: type %d: %v", errFormat, i, err)
		}
		p.Types[i] = string(name)
	}
	var tail [25]byte
	if _, err := io.ReadFull(br, tail[:]); err != nil {
		return nil, fmt.Errorf("%w: bbox: %v", errFormat, err)
	}
	for i := range p.BBox {
		p.BBox[i] = math.Float32frombits(le.Uint32(tail[4*i:]))
	}
	p.Truncated = tail[24]&flagTrunc != 0

	// Grow in steps so a corrupt count cannot force one huge allocation up front.
	initial := int(count)
	if initial > 1<<18 {
		initial = 1 << 18
	}
	p.Segments = make([]Segment, 0, initial)
	var rec [segmentBytes]byte
	for i := uint32(0); i < count; i++ {
		if _, err := io.ReadFull(br, rec[:]); err != nil {
			return nil, fmt.Errorf("%w: segment %d of %d: %v", errFormat, i, count, err)
		}
		p.Segments = append(p.Segments, Segment{
			X1:     float32(int16(le.Uint16(rec[0:]))) / 100,
			Y1:     float32(int16(le.Uint16(rec[2:]))) / 100,
			Z1:     float32(int16(le.Uint16(rec[4:]))) / 100,
			X2:     float32(int16(le.Uint16(rec[6:]))) / 100,
			Y2:     float32(int16(le.Uint16(rec[8:]))) / 100,
			Z2:     float32(int16(le.Uint16(rec[10:]))) / 100,
			Layer:  le.Uint16(rec[12:]),
			Tool:   rec[14],
			Type:   rec[15],
			Offset: int64(le.Uint32(rec[16:])),
		})
	}
	return p, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
