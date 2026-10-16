package printer

import "testing"

func TestMerge(t *testing.T) {
	s := New()
	s.Merge(map[string]any{"box": map[string]any{"enable": 1.0, "T1": map[string]any{"state": "connect", "temperature": "26"}}})
	s.Merge(map[string]any{"box": map[string]any{"T1": map[string]any{"temperature": "27"}}})
	sn := s.Snapshot()
	t1 := sn.Get("box", "T1").(map[string]any)
	if t1["state"] != "connect" || t1["temperature"] != "27" || sn.Num("box", "enable") != 1 {
		t.Fatalf("%v", sn)
	}
	s.Merge(map[string]any{"print_stats": map[string]any{"state": "paused", "power_loss": "0"},
		"extruder": map[string]any{"target": 210.0}})
	sn = s.Snapshot()
	if !sn.Active() || !sn.AnyHeaterOn() || sn.PowerLossPending() {
		t.Fatal("accessors")
	}
	if f, ok := AsFloat("None"); ok || f != 0 {
		t.Error("None is not a number")
	}
}
