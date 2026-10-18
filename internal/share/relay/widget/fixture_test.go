package widget

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sworrl/k2ctl/internal/toolpath"
)

// fixture is a small path with every feature the decoder has to get right: two
// tools, named types, negative and clamped coordinates, a float bbox, truncated.
func fixture() *toolpath.Path {
	p := &toolpath.Path{
		Layers:    3,
		Tools:     2,
		Colors:    []string{"#22d3ee", "#f472b6"},
		Types:     []string{"", "Outer wall", "Sparse infill", "Custom"},
		BBox:      [6]float32{-1.25, 0.5, 0.2, 130.75, 42.125, 0.6},
		Truncated: true,
	}
	var off int64 = 100
	for layer := uint16(0); layer < 3; layer++ {
		z := 0.2 + 0.2*float32(layer)
		for i := 0; i < 4; i++ {
			x := -1.25 + float32(i)*33
			p.Segments = append(p.Segments, toolpath.Segment{
				X1: x, Y1: 0.5, Z1: z, X2: x + 33, Y2: 42.125, Z2: z,
				Layer: layer, Tool: uint8(layer % 2), Type: uint8(1 + i%3), Offset: off,
			})
			off += 37
		}
	}
	// Out of the int16 range: clamped, never wrapped.
	p.Segments = append(p.Segments, toolpath.Segment{X1: 400, Y1: -400, Z1: 0.6, X2: 327.67, Y2: -327.68, Z2: 0.6, Layer: 2, Tool: 1, Type: 3, Offset: 1 << 31})
	return p
}

type fixtureJSON struct {
	Count     int         `json:"count"`
	Layers    int         `json:"layers"`
	Tools     int         `json:"tools"`
	Colors    []string    `json:"colors"`
	Types     []string    `json:"types"`
	BBox      [6]float32  `json:"bbox"`
	Truncated bool        `json:"truncated"`
	Segments  [][]float64 `json:"segments"` // x1 y1 z1 x2 y2 z2 layer tool type offset
}

func encodeFixture(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var bin bytes.Buffer
	if err := fixture().Encode(&bin); err != nil {
		t.Fatal(err)
	}
	// The expectation is the Go decoder's view of the same bytes, so quantisation
	// and clamping are already applied.
	dec, err := toolpath.Decode(bytes.NewReader(bin.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	fj := fixtureJSON{Count: len(dec.Segments), Layers: dec.Layers, Tools: dec.Tools, Colors: dec.Colors, Types: dec.Types, BBox: dec.BBox, Truncated: dec.Truncated}
	for _, s := range dec.Segments {
		fj.Segments = append(fj.Segments, []float64{float64(s.X1), float64(s.Y1), float64(s.Z1), float64(s.X2), float64(s.Y2), float64(s.Z2), float64(s.Layer), float64(s.Tool), float64(s.Type), float64(s.Offset)})
	}
	js, err := json.MarshalIndent(fj, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return bin.Bytes(), append(js, '\n')
}

// TestFixture writes testdata/path.bin and path.json when missing and otherwise
// checks they are what the current encoder produces, so `node decode_test.mjs`
// always runs against the real format.
func TestFixture(t *testing.T) {
	bin, js := encodeFixture(t)
	for name, want := range map[string][]byte{"path.bin": bin, "path.json": js} {
		p := filepath.Join("testdata", name)
		got, err := os.ReadFile(p)
		if os.IsNotExist(err) || (err == nil && !bytes.Equal(got, want)) {
			if err := os.WriteFile(p, want, 0o644); err != nil {
				t.Fatal(err)
			}
			if err == nil {
				t.Errorf("%s was stale and has been rewritten; run the test again", p)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestNodeTests runs the JavaScript tests under node when it is on PATH.
func TestNodeTests(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	TestFixture(t)
	for _, script := range []string{"decode_test.mjs", "ed25519_test.mjs"} {
		out, err := exec.Command(node, script).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", script, err, out)
		} else {
			t.Logf("%s: %s", script, bytes.TrimSpace(out))
		}
	}
}

// TestBundle checks that widget.js is the bundle of the sources and three.js.
func TestBundle(t *testing.T) {
	for _, marker := range []string{"K2TP", "data-k2share", "no WebCrypto", "Three.js Authors", "prefers-reduced-motion", "262"} {
		if !bytes.Contains(JS, []byte(marker)) {
			t.Errorf("widget.js lacks %q: run go generate ./internal/share/relay/widget", marker)
		}
	}
	for _, src := range []string{"widget.src.js", "decode.js", "ed25519.js"} {
		if _, err := os.Stat(src); err != nil {
			t.Error(err)
		}
	}
	if len(JS) > 1<<20 {
		t.Errorf("widget.js is %d bytes; the bundle should stay under 1 MB", len(JS))
	}
}
