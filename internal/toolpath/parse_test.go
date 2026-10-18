package toolpath

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
)

func mustParse(t *testing.T, src string, opt Options) *Path {
	t.Helper()
	p, err := Parse(strings.NewReader(src), opt)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return p
}

// lineOffset returns the byte offset of the first line that starts with prefix.
func lineOffset(t *testing.T, src, prefix string) int64 {
	t.Helper()
	off := 0
	for _, l := range strings.SplitAfter(src, "\n") {
		if strings.HasPrefix(l, prefix) {
			return int64(off)
		}
		off += len(l)
	}
	t.Fatalf("no line starting with %q", prefix)
	return -1
}

type xy struct{ x1, y1, x2, y2 float32 }

func segXY(p *Path) []xy {
	out := make([]xy, len(p.Segments))
	for i, s := range p.Segments {
		out[i] = xy{s.X1, s.Y1, s.X2, s.Y2}
	}
	return out
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-3 }

func TestParseMoves(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []xy
	}{
		{
			name: "absolute E, travel skipped",
			src: "G90\nM82\nG1 X0 Y0 Z0.2 F3000\nG1 X10 Y0 E1\nG1 X10 Y10 E2\n" +
				"G1 X20 Y10 F3000\nG1 X20 Y20 E3\nG1 X30 Y20 E3\n",
			want: []xy{{0, 0, 10, 0}, {10, 0, 10, 10}, {20, 10, 20, 20}},
		},
		{
			name: "relative E, retraction skipped",
			src:  "G90\nM83\nG1 X0 Y0 Z0.2\nG1 X10 E1\nG1 X20 E0\nG1 X30 E-1\nG1 X40 E1\n",
			want: []xy{{0, 0, 10, 0}, {30, 0, 40, 0}},
		},
		{
			name: "G91 relative XYZ and E",
			src:  "G90\nG1 X10 Y10 Z0.2\nG91\nG1 X5 E1\nG1 Y5 E1\nG90\nM83\nG1 X0 Y0 E1\n",
			want: []xy{{10, 10, 15, 10}, {15, 10, 15, 15}, {15, 15, 0, 0}},
		},
		{
			name: "G92 E reset keeps absolute E deltas positive",
			src:  "G90\nM82\nG1 X0 Y0 Z0.2\nG1 X10 E5\nG92 E0\nG1 X20 Y5 E1\nG92 E0\nG1 X30 E-1\n",
			want: []xy{{0, 0, 10, 0}, {10, 0, 20, 5}},
		},
		{
			name: "G92 X moves the tracked origin",
			src:  "G90\nM83\nG1 X50 Y50 Z0.2\nG92 X0 Y0\nG1 X5 Y0 E1\n",
			want: []xy{{0, 0, 5, 0}},
		},
		{
			name: "G0 with E extrudes, lowercase and no spaces tolerated",
			src:  "g90\nm83\ng0 x1 y1 z0.2\nG0X2Y1E1\n",
			want: []xy{{1, 1, 2, 1}},
		},
		{
			name: "zero length E-only move is not a segment",
			src:  "G90\nM83\nG1 X1 Y1 Z0.2\nG1 E1\nG1 X1 Y1 E1\n",
			want: nil,
		},
		{
			name: "inline comment stripped",
			src:  "G90\nM83\nG1 X1 Y1 Z0.2\nG1 X2 Y1 E1 ; wall\n",
			want: []xy{{1, 1, 2, 1}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, tc.src, Options{})
			got := segXY(p)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d segments %v, want %d %v", len(got), got, len(tc.want), tc.want)
			}
			for i := range got {
				if !near(got[i].x1, tc.want[i].x1) || !near(got[i].y1, tc.want[i].y1) ||
					!near(got[i].x2, tc.want[i].x2) || !near(got[i].y2, tc.want[i].y2) {
					t.Errorf("segment %d = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseArcs(t *testing.T) {
	radiusOK := func(t *testing.T, p *Path, cx, cy, r float64) {
		t.Helper()
		for i, s := range p.Segments {
			for _, pt := range [][2]float32{{s.X1, s.Y1}, {s.X2, s.Y2}} {
				d := math.Hypot(float64(pt[0])-cx, float64(pt[1])-cy)
				if math.Abs(d-r) > 0.01 {
					t.Errorf("segment %d point %v is %.4f from the centre, want %.2f", i, pt, d, r)
				}
			}
			if i > 0 {
				prev := p.Segments[i-1]
				if !near(prev.X2, s.X1) || !near(prev.Y2, s.Y1) {
					t.Errorf("segment %d does not continue segment %d", i, i-1)
				}
			}
		}
	}
	t.Run("G3 quarter circle in 1 mm chords", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X10 Y0 Z0.2\nG3 X0 Y10 I-10 J0 E1\n", Options{})
		n := len(p.Segments)
		if n < 15 || n > 17 {
			t.Fatalf("got %d chords, want about 16", n)
		}
		radiusOK(t, p, 0, 0, 10)
		first, last := p.Segments[0], p.Segments[n-1]
		if !near(first.X1, 10) || !near(first.Y1, 0) || !near(last.X2, 0) || !near(last.Y2, 10) {
			t.Errorf("arc runs %v -> %v, want (10,0) -> (0,10)", first, last)
		}
		// counter-clockwise: passes through (7.07, 7.07), never below y=0
		for _, s := range p.Segments {
			if s.Y2 < -0.01 {
				t.Errorf("ccw arc dipped to y=%v", s.Y2)
			}
		}
	})
	t.Run("G2 takes the clockwise long way", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X10 Y0 Z0.2\nG2 X0 Y10 I-10 J0 E1\n", Options{})
		n := len(p.Segments)
		if n < 46 || n > 49 {
			t.Fatalf("got %d chords, want about 48 for 270 degrees", n)
		}
		radiusOK(t, p, 0, 0, 10)
		minY := float32(1e9)
		for _, s := range p.Segments {
			if s.Y2 < minY {
				minY = s.Y2
			}
		}
		if minY > -9.9 {
			t.Errorf("clockwise arc should pass (0,-10); lowest y was %v", minY)
		}
	})
	t.Run("full circle with Z helix", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X10 Y0 Z0.2\nG2 X10 Y0 Z0.4 I-10 J0 E1\n", Options{})
		n := len(p.Segments)
		if n < 62 || n > 64 {
			t.Fatalf("got %d chords, want about 63", n)
		}
		radiusOK(t, p, 0, 0, 10)
		if last := p.Segments[n-1]; !near(last.X2, 10) || !near(last.Y2, 0) || !near(last.Z2, 0.4) {
			t.Errorf("helix ends at %v, want (10,0,0.4)", last)
		}
		if mid := p.Segments[n/2]; mid.Z1 < 0.25 || mid.Z1 > 0.35 {
			t.Errorf("helix midpoint z=%v, want about 0.3", mid.Z1)
		}
	})
	t.Run("huge arc caps at 256 chords", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X300 Y0 Z0.2\nG3 X300 Y0 I-300 J0 E1\n", Options{MinLenMM: 0.01})
		if len(p.Segments) != 256 {
			t.Fatalf("got %d chords, want 256", len(p.Segments))
		}
	})
	t.Run("arc without I/J becomes a line", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X0 Y0 Z0.2\nG2 X10 Y0 E1\n", Options{})
		if got := segXY(p); len(got) != 1 || got[0] != (xy{0, 0, 10, 0}) {
			t.Fatalf("got %v", got)
		}
	})
}

const layerBody = "G1 Z0.2\nG1 X0 Y0\nG1 X10 Y0 E1\n%sG1 Z0.4\nG1 X10 Y10 E1\n%sG1 Z0.6\nG1 X0 Y10 E1\n"

func TestParseLayers(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		layers []uint16
		total  int
	}{
		{
			name:   "LAYER_CHANGE markers, purge line before the first marker shares layer 0",
			src:    "G90\nM83\n;TYPE:Custom\nG1 Z0.2\nG1 X0 Y-3\nG1 X100 Y-3 E3\n;LAYER_CHANGE\n;Z:0.2\nG1 X0 Y0\nG1 X10 Y0 E1\n;LAYER_CHANGE\n;Z:0.4\nG1 Z0.4\nG1 X10 Y10 E1\n",
			layers: []uint16{0, 0, 1},
			total:  2,
		},
		{
			name:   "CHANGE_LAYER markers",
			src:    "G90\nM83\n;CHANGE_LAYER\n" + fmt.Sprintf(layerBody, ";CHANGE_LAYER\n", ";CHANGE_LAYER\n"),
			layers: []uint16{0, 1, 2},
			total:  3,
		},
		{
			name:   "Cura LAYER:n markers",
			src:    "G90\nM83\n;LAYER_COUNT:3\n;LAYER:0\n" + fmt.Sprintf(layerBody, ";LAYER:1\n", ";LAYER:2\n"),
			layers: []uint16{0, 1, 2},
			total:  3,
		},
		{
			name:   "no markers: layers from Z rises",
			src:    "G90\nM83\n" + fmt.Sprintf(layerBody, "", ""),
			layers: []uint16{0, 1, 2},
			total:  3,
		},
		{
			name:   "no markers: Z hop down and back does not add layers",
			src:    "G90\nM83\nG1 Z0.2\nG1 X0 Y0\nG1 X10 Y0 E1\nG1 Z0.6\nG1 X20 Y20\nG1 Z0.2\nG1 X30 Y20 E1\n",
			layers: []uint16{0, 0},
			total:  1,
		},
		{
			name:   "no markers: vase mode rises stay bounded",
			src:    "G90\nM83\nG1 Z0.2\nG1 X0 Y0\nG1 X10 Y0 Z0.21 E1\nG1 X10 Y10 Z0.22 E1\nG1 X0 Y10 Z0.23 E1\nG1 X0 Y0 Z0.3 E1\n",
			layers: []uint16{0, 0, 0, 1},
			total:  2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, tc.src, Options{})
			if len(p.Segments) != len(tc.layers) {
				t.Fatalf("got %d segments, want %d", len(p.Segments), len(tc.layers))
			}
			for i, s := range p.Segments {
				if s.Layer != tc.layers[i] {
					t.Errorf("segment %d layer %d, want %d", i, s.Layer, tc.layers[i])
				}
			}
			if p.Layers != tc.total {
				t.Errorf("Layers = %d, want %d", p.Layers, tc.total)
			}
			if got := p.IndexAtLayer(tc.total - 1); tc.total > 1 && p.Segments[got].Layer != uint16(tc.total-1) {
				t.Errorf("IndexAtLayer(%d) = %d (layer %d)", tc.total-1, got, p.Segments[got].Layer)
			}
			if got := p.IndexAtLayer(tc.total + 5); got != len(p.Segments) {
				t.Errorf("IndexAtLayer past the end = %d, want %d", got, len(p.Segments))
			}
		})
	}
}

func TestParseTypesToolsAndBBox(t *testing.T) {
	src := "G90\nM83\n;TYPE:Custom\nG1 Z0.2\nG1 X0 Y-3\nG1 X100 Y-3 E3\n" +
		";LAYER_CHANGE\n;TYPE:Outer wall\nG1 X10 Y10\nG1 X20 Y10 E1\n" +
		";TYPE:Sparse infill\nG1 X20 Y20 E1\n" +
		";FEATURE:Inner wall\nG1 X10 Y20 E1\n" +
		"T1\n;TYPE:Outer wall\nG1 X10 Y10 E1\n" +
		"T0 ; back\n;TYPE:Sparse infill\nG1 X30 Y10 E1\n" +
		"TURN_OFF_HEATERS\nG1 X30 Y30 E1\n"
	p := mustParse(t, src, Options{})
	wantTypes := []string{"", "Custom", "Outer wall", "Sparse infill", "Inner wall"}
	if strings.Join(p.Types, "|") != strings.Join(wantTypes, "|") {
		t.Errorf("Types = %q, want %q", p.Types, wantTypes)
	}
	wantType := []uint8{1, 2, 3, 4, 2, 3, 3}
	wantTool := []uint8{0, 0, 0, 0, 1, 0, 0}
	if len(p.Segments) != len(wantType) {
		t.Fatalf("got %d segments, want %d: %v", len(p.Segments), len(wantType), segXY(p))
	}
	for i, s := range p.Segments {
		if s.Type != wantType[i] || s.Tool != wantTool[i] {
			t.Errorf("segment %d type %d tool %d, want %d %d", i, s.Type, s.Tool, wantType[i], wantTool[i])
		}
	}
	if p.Tools != 2 {
		t.Errorf("Tools = %d, want 2", p.Tools)
	}
	// the purge line at y=-3 is Custom and stays out of the bounding box
	want := [6]float32{10, 10, 0.2, 30, 30, 0.2}
	if p.BBox != want {
		t.Errorf("BBox = %v, want %v", p.BBox, want)
	}
	// a file that is nothing but Custom still gets a box
	q := mustParse(t, "G90\nM83\n;TYPE:Custom\nG1 Z0.2\nG1 X0 Y-3\nG1 X100 Y-3 E3\n", Options{})
	if q.BBox != [6]float32{0, -3, 0.2, 100, -3, 0.2} {
		t.Errorf("all-Custom BBox = %v", q.BBox)
	}
}

func TestParseHeader(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		colors    []string
		materials []string
	}{
		{
			name:      "Creality Print 7.3 config block",
			src:       "; HEADER_BLOCK_START\n; generated by Creality Print 7.3.0 on 2026-10-14\n; HEADER_BLOCK_END\nG90\nM83\nG1 X0 Y0 Z0.2\nG1 X10 E1\n; CONFIG_BLOCK_START\n; filament_colour = #FFFFFF;#1E88E5\n; filament_type = PLA;PETG\n; filament_settings_id = \"Hyper PLA\";\"PETG\"\n; CONFIG_BLOCK_END\n",
			colors:    []string{"#ffffff", "#1e88e5"},
			materials: []string{"PLA", "PETG"},
		},
		{
			name:   "colon form, RGBA alpha dropped, lowercase hex",
			src:    ";filament_colour: #ff4d6dff, #3ddc84\nG1 X1 E1\n",
			colors: []string{"#ff4d6d", "#3ddc84"},
		},
		{
			name:   "extruder_colour is the fallback",
			src:    "; extruder_colour = #112233\nG1 X1 E1\n",
			colors: []string{"#112233"},
		},
		{
			name:   "filament_colour wins over extruder_colour regardless of order",
			src:    "; extruder_colour = #112233;#445566\n; filament_colour = #AABBCC\nG1 X1 E1\n",
			colors: []string{"#aabbcc"},
		},
		{
			name:   "first occurrence wins, longer keys do not match",
			src:    "; filament_colour_hint = #000000\n; filament_colour = #ABCDEF\n; filament_colour = #000000\nG1 X1 E1\n",
			colors: []string{"#abcdef"},
		},
		{
			name:   "bad entries are skipped",
			src:    "; filament_colour = #ABC;#GGGGGG;#123456\nG1 X1 E1\n",
			colors: []string{"#123456"},
		},
		{
			name: "American spelling",
			src:  "; filament_color = #010203\n", colors: []string{"#010203"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, tc.src, Options{})
			if strings.Join(p.Colors, ",") != strings.Join(tc.colors, ",") {
				t.Errorf("Colors = %q, want %q", p.Colors, tc.colors)
			}
			if strings.Join(p.Materials, ",") != strings.Join(tc.materials, ",") {
				t.Errorf("Materials = %q, want %q", p.Materials, tc.materials)
			}
		})
	}
}

func TestParseOffsetsAndIndexAt(t *testing.T) {
	src := "G90\nM83\nG1 X0 Y0 Z0.2\nG1 X10 E1\nG1 X10 Y10 E1\nG1 X50 Y50\nG1 X60 Y50 E1\n"
	p := mustParse(t, src, Options{})
	want := []int64{lineOffset(t, src, "G1 X10 E1"), lineOffset(t, src, "G1 X10 Y10 E1"), lineOffset(t, src, "G1 X60 Y50 E1")}
	if len(p.Segments) != 3 {
		t.Fatalf("got %d segments", len(p.Segments))
	}
	for i, s := range p.Segments {
		if s.Offset != want[i] {
			t.Errorf("segment %d offset %d, want %d", i, s.Offset, want[i])
		}
	}
	if p.FileBytes != int64(len(src)) {
		t.Errorf("FileBytes = %d, want %d", p.FileBytes, len(src))
	}
	for _, tc := range []struct {
		off  int64
		want int
	}{{0, 0}, {want[0], 0}, {want[0] + 1, 1}, {want[1], 1}, {want[1] + 1, 2}, {want[2], 2}, {want[2] + 1, 3}, {1 << 40, 3}} {
		if got := p.IndexAt(tc.off); got != tc.want {
			t.Errorf("IndexAt(%d) = %d, want %d", tc.off, got, tc.want)
		}
	}
}

func TestParseMerging(t *testing.T) {
	t.Run("collinear pieces collapse into one segment carrying the last offset", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("G90\nM83\nG1 X0 Y0 Z0.2\n")
		for i := 1; i <= 10; i++ {
			b.WriteString(fmt.Sprintf("G1 X%s Y0 E1\n", ftoa(float64(i))))
		}
		src := b.String()
		p := mustParse(t, src, Options{})
		if got := segXY(p); len(got) != 1 || got[0] != (xy{0, 0, 10, 0}) {
			t.Fatalf("got %v, want one segment 0..10", got)
		}
		if p.Segments[0].Offset != lineOffset(t, src, "G1 X10 Y0 E1") {
			t.Errorf("merged offset %d, want the last line's", p.Segments[0].Offset)
		}
	})
	t.Run("a reversal is not collinear", func(t *testing.T) {
		p := mustParse(t, "G90\nM83\nG1 X0 Y0 Z0.2\nG1 X10 Y0 E1\nG1 X5 Y0 E1\n", Options{})
		if len(p.Segments) != 2 {
			t.Fatalf("got %v", segXY(p))
		}
	})
	t.Run("short zigzags merge up to MinLenMM, long ones do not", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("G90\nM83\nG1 X0 Y0 Z0.2\n")
		for i := 1; i <= 8; i++ { // 0.1 mm steps in x, alternating y: eight 0.14 mm moves
			b.WriteString(fmt.Sprintf("G1 X%s Y%s E1\n", ftoa(float64(i)*0.1), ftoa(float64(i%2)*0.1)))
		}
		p := mustParse(t, b.String(), Options{MinLenMM: 0.3})
		if n := len(p.Segments); n < 3 || n > 4 {
			t.Fatalf("got %d segments %v, want 3 or 4 (chords of at most 0.3 mm)", n, segXY(p))
		}
		for _, s := range p.Segments {
			if d := math.Hypot(float64(s.X2-s.X1), float64(s.Y2-s.Y1)); d > 0.3+1e-6 {
				t.Errorf("merged chord %v is %.3f mm long", s, d)
			}
		}
		q := mustParse(t, b.String(), Options{MinLenMM: 0.01})
		if len(q.Segments) != 8 {
			t.Errorf("with a tiny merge length got %d segments, want 8", len(q.Segments))
		}
	})
	t.Run("no merge across a type, tool or layer change", func(t *testing.T) {
		src := "G90\nM83\n;LAYER_CHANGE\nG1 X0 Y0 Z0.2\nG1 X1 E1\n;TYPE:Outer wall\nG1 X2 E1\nT1\nG1 X3 E1\n;LAYER_CHANGE\nG1 X4 E1\nG1 X5 E1\n"
		p := mustParse(t, src, Options{})
		if len(p.Segments) != 4 {
			t.Fatalf("got %d segments %v, want 4", len(p.Segments), segXY(p))
		}
	})
	t.Run("a doubled-back short excursion is kept", func(t *testing.T) {
		// 5 mm out and 5 mm back: the chord is ~0 but the pieces are long
		p := mustParse(t, "G90\nM83\nG1 X0 Y0 Z0.2\nG1 X5 Y0 E1\nG1 X0.1 Y0 E1\n", Options{MinLenMM: 0.3})
		if len(p.Segments) != 2 {
			t.Fatalf("got %v", segXY(p))
		}
	})
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func TestParseTruncatedKeepsScanningComments(t *testing.T) {
	var b strings.Builder
	b.WriteString("G90\nM83\nG1 X0 Y0 Z0.2\n")
	for i := 0; i < 50; i++ { // isolated dashes: nothing can merge
		b.WriteString(fmt.Sprintf("G1 X%s Y0\nG1 X%s Y5 E1\n", ftoa(float64(i*3)), ftoa(float64(i*3))))
	}
	b.WriteString("; filament_colour = #FF0000\n")
	p := mustParse(t, b.String(), Options{MaxSegments: 10})
	if len(p.Segments) != 10 || !p.Truncated {
		t.Fatalf("got %d segments truncated=%v, want 10 and true", len(p.Segments), p.Truncated)
	}
	if len(p.Colors) != 1 || p.Colors[0] != "#ff0000" {
		t.Errorf("footer colour lost after truncation: %v", p.Colors)
	}
	q := mustParse(t, b.String(), Options{})
	if len(q.Segments) != 50 || q.Truncated {
		t.Errorf("default options: %d segments truncated=%v", len(q.Segments), q.Truncated)
	}
}

func TestParseLongLineAndCRLF(t *testing.T) {
	thumb := "; thumbnail begin 300x300 10\n; " + strings.Repeat("A", 2*readBufBytes) + "\n; thumbnail end\n"
	src := thumb + "G90\r\nM83\r\nG1 X0 Y0 Z0.2\r\nG1 X10 Y0 E1\r\n"
	p := mustParse(t, src, Options{})
	if got := segXY(p); len(got) != 1 || got[0] != (xy{0, 0, 10, 0}) {
		t.Fatalf("got %v", got)
	}
	if p.Segments[0].Offset != lineOffset(t, src, "G1 X10 Y0 E1") {
		t.Errorf("offset %d after an over-long line, want %d", p.Segments[0].Offset, lineOffset(t, src, "G1 X10 Y0 E1"))
	}
	if p.FileBytes != int64(len(src)) {
		t.Errorf("FileBytes = %d, want %d", p.FileBytes, len(src))
	}
}

func TestParseFloat(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
		n    int
	}{
		{"123.456", 123.456, 7}, {"-0.5", -0.5, 4}, {"+7", 7, 2}, {".25", 0.25, 3}, {"1E1", 1, 1},
		{"10 Y", 10, 2}, {"", 0, 0}, {"X", 0, 0}, {"-", 0, 0}, {"1.", 1, 2}, {"0.123456789012345678", 0.123456789012345678, 20},
	} {
		got, n := parseFloat([]byte(tc.in))
		if n != tc.n || math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("parseFloat(%q) = %v,%d want %v,%d", tc.in, got, n, tc.want, tc.n)
		}
	}
}
