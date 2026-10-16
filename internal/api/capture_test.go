package api

import (
	"encoding/binary"
	"testing"
)

func TestDecodeBMP24(t *testing.T) {
	// 2x2, top-down: red, green / blue, white
	mk := func(h int32) []byte {
		b := make([]byte, 54+2*8)
		b[0], b[1] = 'B', 'M'
		binary.LittleEndian.PutUint32(b[10:], 54)
		binary.LittleEndian.PutUint32(b[18:], 2)
		binary.LittleEndian.PutUint32(b[22:], uint32(h))
		binary.LittleEndian.PutUint16(b[28:], 24)
		rows := [][]byte{{0, 0, 255, 0, 255, 0, 0, 0}, {255, 0, 0, 255, 255, 255, 0, 0}}
		if h > 0 {
			rows[0], rows[1] = rows[1], rows[0]
		}
		copy(b[54:], rows[0])
		copy(b[62:], rows[1])
		return b
	}
	for _, h := range []int32{-2, 2} {
		img, err := decodeBMP24(mk(h))
		if err != nil {
			t.Fatal(err)
		}
		if c := img.RGBAAt(0, 0); c.R != 255 || c.G != 0 {
			t.Fatalf("h=%d top-left %v, want red", h, c)
		}
		if c := img.RGBAAt(0, 1); c.B != 255 || c.R != 0 {
			t.Fatalf("h=%d bottom-left %v, want blue", h, c)
		}
	}
	if _, err := decodeBMP24(mk(-2)[:60]); err == nil {
		t.Fatal("short file should fail")
	}
}
