package toolpath

import (
	"math"
	"testing"
)

const (
	synthLayers = 200
	synthRings  = 20
	synthPts    = 250 // 1M extrusion moves
)

func checkSynthShape(t *testing.T, p *Path) {
	t.Helper()
	s := newSynth(synthLayers, synthRings, synthPts)
	rMin, rMax := s.ringRadius(0)-0.02, s.ringRadius(synthRings-1)+0.02
	breaks := 0
	var lastOff int64
	for i, seg := range p.Segments {
		if seg.Type == 1 { // Custom purge line
			continue
		}
		for _, pt := range [][2]float32{{seg.X1, seg.Y1}, {seg.X2, seg.Y2}} {
			d := math.Hypot(float64(pt[0])-synthCX, float64(pt[1])-synthCY)
			if d < rMin || d > rMax {
				t.Fatalf("segment %d endpoint %v is off the rings (%.3f)", i, pt, d)
			}
		}
		if seg.Offset < lastOff {
			t.Fatalf("segment %d offset %d goes backwards from %d", i, seg.Offset, lastOff)
		}
		lastOff = seg.Offset
		if i > 0 {
			prev := p.Segments[i-1]
			if prev.Type != 1 && (!near(prev.X2, seg.X1) || !near(prev.Y2, seg.Y1)) {
				breaks++
			}
		}
	}
	if want := synthLayers*synthRings - 1; breaks != want {
		t.Errorf("%d path breaks, want %d (one per ring)", breaks, want)
	}
	if p.Layers != synthLayers {
		t.Errorf("Layers = %d, want %d", p.Layers, synthLayers)
	}
	if p.Tools != 2 || len(p.Colors) != 2 || len(p.Types) != 4 {
		t.Errorf("tools=%d colours=%v types=%v", p.Tools, p.Colors, p.Types)
	}
}

func TestDecimationHonoursMaxSegments(t *testing.T) {
	if testing.Short() {
		t.Skip("1M-segment synthetic path")
	}
	const raw = synthLayers * synthRings * synthPts

	t.Run("undecimated baseline is exactly 1M segments", func(t *testing.T) {
		p, err := Parse(newSynth(synthLayers, synthRings, synthPts), Options{MaxSegments: raw + 10, MinLenMM: 0.01})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Segments) != raw+1 || p.Truncated { // +1 for the purge line
			t.Fatalf("got %d segments truncated=%v, want %d", len(p.Segments), p.Truncated, raw+1)
		}
		checkSynthShape(t, p)
	})

	t.Run("default budget fits without truncation", func(t *testing.T) {
		p, err := Parse(newSynth(synthLayers, synthRings, synthPts), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Segments) > DefaultMaxSegments {
			t.Fatalf("%d segments exceed MaxSegments %d", len(p.Segments), DefaultMaxSegments)
		}
		if p.Truncated {
			t.Fatalf("truncated at %d segments; 1 mm chords should merge 8:1 before the hard cap", len(p.Segments))
		}
		if len(p.Segments) < raw/10 {
			t.Errorf("only %d segments left; decimation merged more than the 8 mm merge length allows", len(p.Segments))
		}
		checkSynthShape(t, p)
		for i, s := range p.Segments {
			if s.Type == 1 { // the 100 mm purge line
				continue
			}
			if d := math.Hypot(float64(s.X2-s.X1), float64(s.Y2-s.Y1)); d > DefaultMaxMergeMM+0.01 {
				t.Fatalf("segment %d is %.2f mm, longer than the merge cap", i, d)
			}
		}
	})

	t.Run("a budget below what merging can reach truncates but is still honoured", func(t *testing.T) {
		const budget = 50000
		p, err := Parse(newSynth(synthLayers, synthRings, synthPts), Options{MaxSegments: budget})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Segments) > budget {
			t.Fatalf("%d segments exceed MaxSegments %d", len(p.Segments), budget)
		}
		if !p.Truncated {
			t.Errorf("expected truncation at %d segments", budget)
		}
		if len(p.Colors) != 2 {
			t.Errorf("footer colours lost after truncation: %v", p.Colors)
		}
	})
}

func TestDecimationTinyBudget(t *testing.T) {
	p, err := Parse(newSynth(2, 2, 100), Options{MaxSegments: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) > 7 || !p.Truncated {
		t.Fatalf("got %d segments truncated=%v", len(p.Segments), p.Truncated)
	}
}
