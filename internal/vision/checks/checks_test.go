package checks

import "testing"

func TestParse(t *testing.T) {
	v, err := Parse("Sure!\n```json\n{\"verdict\":\"FAIL\",\"confidence\":1.4,\"summary\":\"spaghetti\",\"issues\":[{\"type\":\"spaghetti\",\"severity\":\"high\"}]}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if v.Verdict != "fail" || v.Confidence != 1 || len(v.Issues) != 1 {
		t.Fatalf("got %+v", v)
	}
	if _, err := Parse("looks fine to me"); err == nil {
		t.Fatal("want error without JSON")
	}
	if _, err := Parse(`{"verdict":"maybe"}`); err == nil {
		t.Fatal("want error for unknown verdict")
	}
}

func TestCombine(t *testing.T) {
	fail := Verdict{Verdict: "fail", Confidence: .9, Provider: "a", Summary: "x"}
	ok := Verdict{Verdict: "ok", Confidence: .8, Provider: "b", Summary: "y"}
	broken := Verdict{Verdict: "unknown", Provider: "c", Error: "timeout"}
	if got := Combine([]Verdict{fail, ok}, "any").Verdict; got != "fail" {
		t.Fatalf("any: %s", got)
	}
	if got := Combine([]Verdict{fail, ok}, "all").Verdict; got != "warn" {
		t.Fatalf("all with disagreement: %s", got)
	}
	if got := Combine([]Verdict{fail, broken}, "all").Verdict; got != "fail" {
		t.Fatalf("all where the other provider errored: %s", got)
	}
	if got := Combine([]Verdict{broken}, "any").Verdict; got != "unknown" {
		t.Fatalf("nothing voting: %s", got)
	}
}
