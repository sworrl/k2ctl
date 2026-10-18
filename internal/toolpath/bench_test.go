package toolpath

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const benchFileBytes = 15 << 20

// benchFile writes a 15 MB synthetic sliced file once per benchmark binary.
func benchFile(b *testing.B) string {
	b.Helper()
	name := filepath.Join(b.TempDir(), "bench.gcode")
	f, err := os.Create(name)
	if err != nil {
		b.Fatal(err)
	}
	// 1000 layers x 20 rings x 250 points is ~150 MB; CopyN cuts it at 15 MB.
	if _, err := io.CopyN(f, newSynth(1000, 20, 250), benchFileBytes); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	return name
}

func BenchmarkParse15MB(b *testing.B) {
	name := benchFile(b)
	b.SetBytes(benchFileBytes)
	b.ReportAllocs()
	var p *Path
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := os.Open(name)
		if err != nil {
			b.Fatal(err)
		}
		p, err = Parse(f, Options{})
		f.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.ReportMetric(float64(len(p.Segments)), "segments")
	b.ReportMetric(float64(ms.HeapAlloc)/1e6, "MB-live-after")
	b.ReportMetric(float64(ms.HeapSys)/1e6, "MB-heap-sys")
	if p.Truncated {
		b.Fatal("benchmark file truncated")
	}
}

func BenchmarkEncodeDecode(b *testing.B) {
	p, err := Parse(newSynth(60, 20, 250), Options{})
	if err != nil {
		b.Fatal(err)
	}
	var buf bytes.Buffer
	if err := p.Encode(&buf); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(p.Segments)), "segments")
	b.ReportMetric(float64(buf.Len())/1e6, "MB-encoded")
	b.Run("Encode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := p.Encode(io.Discard); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Decode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := Decode(bytes.NewReader(buf.Bytes())); err != nil {
				b.Fatal(err)
			}
		}
	})
}
