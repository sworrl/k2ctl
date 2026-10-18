package checks

import (
	"strings"
	"testing"
)

func TestParseFeed(t *testing.T) {
	v, err := ParseFeed("Here you go:\n```json\n{\"verdict\":\"Not Feeding\",\"confidence\":1.7,\"summary\":\"nozzle moving, top unchanged\"}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if v.Verdict != "not_feeding" || v.Confidence != 1 || v.Summary == "" {
		t.Fatalf("got %+v", v)
	}
	v, err = ParseFeed(`{"verdict":"not-feeding","confidence":-2}`)
	if err != nil || v.Verdict != "not_feeding" || v.Confidence != 0 {
		t.Fatalf("got %+v %v", v, err)
	}
	v, err = ParseFeed(`{"verdict":"unknown","confidence":0.8,"summary":"first layer, too low to see"}`)
	if err != nil || v.Verdict != "unknown" || v.Confidence != 0 {
		t.Fatalf("unknown must carry no confidence: %+v %v", v, err)
	}
	for _, bad := range []string{"it is feeding", `{"verdict":"ok","confidence":0.9}`, `{"verdict":`} {
		if _, err := ParseFeed(bad); err == nil {
			t.Fatalf("want error for %q", bad)
		}
	}
}

func TestCombineFeed(t *testing.T) {
	feed := FeedVerdict{Verdict: "feeding", Confidence: .8, Provider: "a", Summary: "x"}
	stop := FeedVerdict{Verdict: "not_feeding", Confidence: .6, Provider: "b", Summary: "y"}
	broken := FeedVerdict{Verdict: "unknown", Provider: "c", Error: "timeout"}
	unk := FeedVerdict{Verdict: "unknown", Provider: "d"}

	if got := CombineFeed([]FeedVerdict{stop, broken, unk}); got.Verdict != "not_feeding" || got.Confidence != .6 {
		t.Fatalf("only one voter: %+v", got)
	}
	got := CombineFeed([]FeedVerdict{feed, stop})
	if got.Verdict != "feeding" || got.Confidence < .09 || got.Confidence > .11 {
		t.Fatalf("split vote should be weak: %+v", got)
	}
	if got := CombineFeed([]FeedVerdict{broken, unk}); got.Verdict != "unknown" || got.Confidence != 0 {
		t.Fatalf("nothing voting: %+v", got)
	}
	tie := FeedVerdict{Verdict: "not_feeding", Confidence: .8, Provider: "e"}
	if got := CombineFeed([]FeedVerdict{feed, tie}); got.Verdict != "unknown" {
		t.Fatalf("tie: %+v", got)
	}
}

func TestEarlyCap(t *testing.T) {
	cases := []struct {
		layer, elapsed float64
		want           float64
	}{
		{1, 0, 0.1}, {5, 0, 0.5}, {10, 0, 1}, {200, 0, 1},
		{0, 0, 0.1}, {0, 300, 0.5}, {0, 3600, 1},
	}
	for _, c := range cases {
		if got := EarlyCap(c.layer, c.elapsed, 10); got < c.want-1e-9 || got > c.want+1e-9 {
			t.Errorf("EarlyCap(%v, %v) = %v, want %v", c.layer, c.elapsed, got, c.want)
		}
	}
}

func TestExtrusionPrompt(t *testing.T) {
	p := ExtrusionPrompt("layer: 3 of 120", 5)
	if !strings.Contains(p, "LEFT was taken about 5 s before RIGHT") || !strings.Contains(p, "layer: 3 of 120") {
		t.Fatal(p)
	}
	if !strings.Contains(ExtrusionPrompt("", 0), "Only one frame") {
		t.Fatal("single-frame prompt")
	}
	if !strings.Contains(ExtrusionSystem, `Say "unknown" rather than guess`) {
		t.Fatal("system prompt must ask for unknown over guessing")
	}
}
