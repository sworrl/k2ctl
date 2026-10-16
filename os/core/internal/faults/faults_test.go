package faults

import (
	"path/filepath"
	"testing"
	"time"
)

func TestParseLine(t *testing.T) {
	r, ok := ParseLine(`!! {"code":"key839","msg":"filament error","values":[1,"D"]}`)
	if !ok || r.Key != 839 || len(r.Values) != 2 || r.Msg != "filament error" {
		t.Fatalf("%+v %v", r, ok)
	}
	if _, ok := ParseLine("// probe at 10,10 is z=0.1"); ok {
		t.Error("plain line parsed as fault")
	}
	if _, ok := ParseLine(`!! Move out of range`); ok {
		t.Error("plain error parsed as fault")
	}
	r, ok = ParseLine(`// {"code":"key784","msg":"x","values":"e"}`)
	if !ok || r.Key != 784 || len(r.Values) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestTable(t *testing.T) {
	for _, k := range []int{831, 839, 890, 781, 803, 761, 769} {
		e := Lookup(2000 + k)
		if e.Message == "" || e.Key != k {
			t.Errorf("key%d: %+v", k, e)
		}
	}
	if Lookup(2839).Source != "box" || Lookup(2784).Source != "motor" || Lookup(2765).Source != "prtouch" {
		t.Error("sources")
	}
	if e := Lookup(2842); e.Source != "box" || e.Message == "" {
		t.Errorf("unknown box key: %+v", e)
	}
	if Lookup(CodePrepFailed).Source != "k2core" {
		t.Error("own code")
	}
	if Lookup(2796).Severity != "warning" {
		t.Error("796 is a warning")
	}
}

func TestStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.json")
	s := NewStore(p, 3)
	now := time.Unix(1000, 0)
	var last Record
	for i := 0; i < 5; i++ {
		last = s.Add(NewRecord(2839, now))
	}
	if len(s.History(0)) != 3 || len(s.Active()) != 3 {
		t.Fatal("cap")
	}
	if s.Ack(last.ID) != 1 || len(s.Active()) != 2 {
		t.Fatal("ack one")
	}
	if s.Ack("") != 2 || len(s.Active()) != 0 {
		t.Fatal("ack all")
	}
	if len(NewStore(p, 3).History(0)) != 3 {
		t.Fatal("persist")
	}
}
