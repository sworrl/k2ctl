package toolpath

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	src := "; filament_colour = #FF4D6D;#FFFFFF\n; filament_type = PLA;PLA\nG90\nM83\n;TYPE:Custom\nG1 Z0.2\nG1 X0 Y-3\nG1 X100 Y-3 E3\n" +
		";LAYER_CHANGE\n;TYPE:Outer wall\nG1 X10.123 Y10.456\nG1 X20.789 Y10.456 E1\nG3 X10.123 Y21.122 I-5.333 J5.333 E1\n" +
		";LAYER_CHANGE\nG1 Z0.4\nT1\n;TYPE:Sparse infill\nG1 X20 Y20 E1\nG1 X-1.005 Y0.004 Z0.405 E1\n"
	p := mustParse(t, src, Options{})
	p.Truncated = true // exercise the flag
	var buf bytes.Buffer
	if err := p.Encode(&buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	b := buf.Bytes()
	if string(b[:4]) != "K2TP" || b[4] != 1 {
		t.Fatalf("bad magic/version %q %d", b[:4], b[4])
	}
	if n := binary.LittleEndian.Uint32(b[5:]); int(n) != len(p.Segments) {
		t.Errorf("count %d, want %d", n, len(p.Segments))
	}
	if l := binary.LittleEndian.Uint16(b[9:]); int(l) != p.Layers {
		t.Errorf("layers %d, want %d", l, p.Layers)
	}
	if b[11] != byte(p.Tools) || b[12] != 2 || !bytes.Equal(b[13:19], []byte{0xff, 0x4d, 0x6d, 0xff, 0xff, 0xff}) {
		t.Errorf("tools/colours header wrong: %x", b[11:19])
	}
	// header length: 13 + 6 colour bytes + 1 + (type entries) + 24 + 1
	typesLen := 0
	for _, s := range p.Types {
		typesLen += 1 + len(s)
	}
	if want := 13 + 6 + 1 + typesLen + 24 + 1 + segmentBytes*len(p.Segments); len(b) != want {
		t.Errorf("stream is %d bytes, want %d", len(b), want)
	}

	q, err := Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(q.Segments) != len(p.Segments) || q.Layers != p.Layers || q.Tools != p.Tools || q.Truncated != p.Truncated {
		t.Fatalf("decoded %d segments layers=%d tools=%d truncated=%v, want %d %d %d %v",
			len(q.Segments), q.Layers, q.Tools, q.Truncated, len(p.Segments), p.Layers, p.Tools, p.Truncated)
	}
	if strings.Join(q.Colors, ",") != strings.Join(p.Colors, ",") || strings.Join(q.Types, "|") != strings.Join(p.Types, "|") {
		t.Errorf("colours/types: %v %v, want %v %v", q.Colors, q.Types, p.Colors, p.Types)
	}
	if q.BBox != p.BBox {
		t.Errorf("bbox %v, want %v", q.BBox, p.BBox)
	}
	if q.Materials != nil {
		t.Errorf("Materials must not travel in the stream: %v", q.Materials)
	}
	for i := range p.Segments {
		a, d := p.Segments[i], q.Segments[i]
		for _, c := range [][2]float32{{a.X1, d.X1}, {a.Y1, d.Y1}, {a.Z1, d.Z1}, {a.X2, d.X2}, {a.Y2, d.Y2}, {a.Z2, d.Z2}} {
			if math.Abs(float64(c[0]-c[1])) > 0.005+1e-6 {
				t.Errorf("segment %d coordinate %v decoded as %v", i, c[0], c[1])
			}
		}
		if a.Layer != d.Layer || a.Tool != d.Tool || a.Type != d.Type || a.Offset != d.Offset {
			t.Errorf("segment %d meta %+v decoded as %+v", i, a, d)
		}
	}
	// a second trip is exact: the coordinates are already on the 0.01 mm grid
	var buf2 bytes.Buffer
	if err := q.Encode(&buf2); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), buf2.Bytes()) {
		t.Error("re-encoding a decoded path changed the bytes")
	}
}

func TestEncodeClampsToWireRange(t *testing.T) {
	p := &Path{Segments: []Segment{{X1: -400, Y1: 400, Z1: 327.674, X2: 327.676, Y2: -327.685, Z2: 0.004}}, Types: []string{""}}
	var buf bytes.Buffer
	if err := p.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	q, err := Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	s := q.Segments[0]
	want := Segment{X1: float32(WireMinMM), Y1: float32(WireMaxMM), Z1: 327.67, X2: float32(WireMaxMM), Y2: float32(WireMinMM), Z2: 0}
	for _, c := range [][2]float32{{s.X1, want.X1}, {s.Y1, want.Y1}, {s.Z1, want.Z1}, {s.X2, want.X2}, {s.Y2, want.Y2}, {s.Z2, want.Z2}} {
		if math.Abs(float64(c[0]-c[1])) > 1e-4 {
			t.Errorf("got %v, want %v", s, want)
			break
		}
	}
}

func TestEncodeRejectsBadInput(t *testing.T) {
	p := &Path{Colors: []string{"red"}}
	if err := p.Encode(&bytes.Buffer{}); err == nil {
		t.Error("colour that is not #rrggbb must be rejected")
	}
	types := make([]string, 300)
	if err := (&Path{Types: types}).Encode(&bytes.Buffer{}); err == nil {
		t.Error("more than 256 types must be rejected")
	}
	// Types outside printable ASCII are sanitised, not rejected.
	q := &Path{Types: []string{"", "Außenwand\x01"}}
	var buf bytes.Buffer
	if err := q.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	d, err := Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if d.Types[1] != "Au??enwand?" {
		t.Errorf("type sanitised to %q", d.Types[1])
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	for _, in := range [][]byte{nil, []byte("K2TP"), []byte("NOPE\x01\x00\x00\x00\x00\x00\x00\x00\x00"), append([]byte("K2TP\x02"), make([]byte, 8)...)} {
		if _, err := Decode(bytes.NewReader(in)); err == nil {
			t.Errorf("Decode(%q) succeeded", in)
		}
	}
	// a header that promises more segments than it carries
	p := &Path{Segments: []Segment{{X2: 1}}, Types: []string{""}}
	var buf bytes.Buffer
	if err := p.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	binary.LittleEndian.PutUint32(b[5:], 1<<30)
	if _, err := Decode(bytes.NewReader(b)); err == nil {
		t.Error("short stream decoded without error")
	}
}
