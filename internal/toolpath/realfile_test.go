package toolpath

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestRealSamples parses the touchscreen's sample files when the checkout has them.
func TestRealSamples(t *testing.T) {
	dir := filepath.Join("..", "..", "os", "screen", "tools", "samples")
	files, _ := filepath.Glob(filepath.Join(dir, "*.gcode"))
	if len(files) == 0 {
		t.Skipf("no sample gcode under %s", dir)
	}
	for _, name := range files {
		name := name
		t.Run(filepath.Base(name), func(t *testing.T) {
			f, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			p, err := Parse(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Segments) == 0 || p.Truncated {
				t.Fatalf("%d segments truncated=%v", len(p.Segments), p.Truncated)
			}
			if p.FileBytes != st.Size() {
				t.Errorf("FileBytes %d, want %d", p.FileBytes, st.Size())
			}
			if p.Layers < 2 {
				t.Errorf("Layers = %d", p.Layers)
			}
			if len(p.Colors) != 2 {
				t.Errorf("Colors = %v, want two from the config block", p.Colors)
			}
			hasWall := false
			for _, ty := range p.Types {
				if ty == "Outer wall" {
					hasWall = true
				}
			}
			if !hasWall {
				t.Errorf("Types = %v, want Outer wall", p.Types)
			}
			bb := p.BBox
			if bb[0] < 0 || bb[1] < 0 || bb[3] > 262 || bb[4] > 262 || bb[2] <= 0 || bb[5] <= bb[2] {
				t.Errorf("BBox %v is not inside the K2 bed", bb)
			}
			var lastOff int64
			var lastLayer uint16
			for i, s := range p.Segments {
				if s.Offset < lastOff || s.Offset >= p.FileBytes {
					t.Fatalf("segment %d offset %d out of order or past EOF", i, s.Offset)
				}
				if s.Layer < lastLayer {
					t.Fatalf("segment %d layer %d after %d", i, s.Layer, lastLayer)
				}
				lastOff, lastLayer = s.Offset, s.Layer
				if int(s.Type) >= len(p.Types) || int(s.Tool) >= p.Tools {
					t.Fatalf("segment %d type %d tool %d out of range", i, s.Type, s.Tool)
				}
			}
			if got := p.IndexAt(p.FileBytes); got != len(p.Segments) {
				t.Errorf("IndexAt(EOF) = %d, want %d", got, len(p.Segments))
			}
			if got := p.IndexAt(p.Segments[len(p.Segments)/2].Offset); got > len(p.Segments)/2 {
				t.Errorf("IndexAt of a mid-file offset = %d, want <= %d", got, len(p.Segments)/2)
			}
			var buf bytes.Buffer
			if err := p.Encode(&buf); err != nil {
				t.Fatal(err)
			}
			encoded := buf.Len()
			q, err := Decode(&buf)
			if err != nil {
				t.Fatal(err)
			}
			if len(q.Segments) != len(p.Segments) || q.Layers != p.Layers || q.Tools != p.Tools {
				t.Errorf("round trip changed counts: %d/%d/%d vs %d/%d/%d", len(q.Segments), q.Layers, q.Tools, len(p.Segments), p.Layers, p.Tools)
			}
			t.Logf("%d bytes -> %d segments, %d layers, %d tools, colours %v, types %v, bbox %v, %d bytes encoded",
				st.Size(), len(p.Segments), p.Layers, p.Tools, p.Colors, p.Types, p.BBox, encoded)
		})
	}
}
