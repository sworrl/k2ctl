package h264x

import (
	"bytes"
	"os"
	"testing"
)

func TestSplitAnnexB(t *testing.T) {
	buf := []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 4, 5, 0}
	n := SplitAnnexB(buf)
	if len(n) != 3 {
		t.Fatalf("got %d units", len(n))
	}
	if Type(n[0]) != NALSPS || Type(n[1]) != NALPPS || Type(n[2]) != NALIDR {
		t.Fatalf("types %d %d %d", Type(n[0]), Type(n[1]), Type(n[2]))
	}
	if !bytes.Equal(n[2], []byte{0x65, 4, 5}) {
		t.Fatalf("trailing zero not trimmed: %x", n[2])
	}
	if got := SplitAnnexB([]byte{0x41, 9, 9}); len(got) != 1 {
		t.Fatalf("no start code: %d units", len(got))
	}
	if got := SplitAnnexB(nil); len(got) != 0 {
		t.Fatalf("empty: %d units", len(got))
	}
}

func TestSampleClip(t *testing.T) {
	b, err := os.ReadFile("../testdata/sample.h264")
	if err != nil {
		t.Fatal(err)
	}
	aus := SplitAUs(b)
	if len(aus) != 60 {
		t.Fatalf("want 60 access units (4 s at 15 fps), got %d", len(aus))
	}
	keys := 0
	for i, au := range aus {
		if !HasVCL(au) {
			t.Fatalf("au %d has no picture", i)
		}
		if HasIDR(au) {
			keys++
			if s, p := ParamSets(au); s == nil || p == nil {
				t.Fatalf("keyframe %d lacks SPS/PPS", i)
			}
		}
	}
	if keys != 4 {
		t.Fatalf("want 4 keyframes, got %d", keys)
	}
	sps, _ := ParamSets(aus[0])
	if got := ProfileLevelID(sps); got[:2] != "4d" {
		t.Fatalf("sample should be Main profile, got %s", got)
	}
}

func TestWithParamSets(t *testing.T) {
	sps, pps := []byte{0x67, 1}, []byte{0x68, 2}
	au := [][]byte{{0x09, 0x10}, {0x65, 3}}
	got := WithParamSets(au, sps, pps)
	if len(got) != 4 || Type(got[0]) != NALAUD || Type(got[1]) != NALSPS || Type(got[2]) != NALPPS || Type(got[3]) != NALIDR {
		t.Fatalf("bad order: %x", got)
	}
	full := [][]byte{sps, pps, {0x65, 3}}
	if got := WithParamSets(full, []byte{0x67, 9}, []byte{0x68, 9}); len(got) != 3 || got[0][1] != 1 {
		t.Fatal("existing parameter sets must be kept")
	}
	if got := Strip(got, NALAUD, NALSPS, NALPPS); len(got) != 1 {
		t.Fatalf("strip: %d", len(got))
	}
}

func TestAVCCSameSizeAsAnnexB(t *testing.T) {
	au := [][]byte{{0x67, 1, 2, 3}, {0x68, 4}, {0x65, 5, 6, 7, 8}}
	a, v := JoinAnnexB(au), JoinAVCC(au)
	if len(a) != len(v) {
		t.Fatalf("annexb %d avcc %d", len(a), len(v))
	}
	if v[3] != 4 || v[8+3] != 2 {
		t.Fatalf("length prefixes wrong: %x", v)
	}
	back := SplitAnnexB(a)
	if len(back) != 3 || !bytes.Equal(back[2], au[2]) {
		t.Fatal("round trip failed")
	}
}

func TestClone(t *testing.T) {
	src := []byte{0x65, 1, 2}
	c := Clone([][]byte{src})
	src[1] = 9
	if c[0][1] != 1 {
		t.Fatal("clone shares memory")
	}
}
