package cfs

import (
	"encoding/json"
	"testing"

	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// Sample shape from klipper-extras.md section 6 (values made up).
const boxJSON = `{"box":{"filament":1,"state":"connect","auto_refill":1,"enable":1,"filament_useup":0,
 "same_material":[["006001","0ff1e1e",["T1A"],"PETG"],["006002","03ddf57",["T1B"],"PETG"],["009001","01b04ae",["T1C"],"PLA"]],
 "map":{"T1A":"T1A","T1B":"T1B","T1C":"T1C","T1D":"T1D"},
 "T1":{"state":"connect","temperature":"26","dry_and_humidity":"36","vender":["unknown","unknown","unknown","none"],
  "remain_len":["0","0","0","0"],"color_value":["0ff1e1e","03ddf57","01b04ae","0000000"],
  "material_type":["006001","006002","009001","-1"],"type":"CFS"},
 "T2":{"state":"None","version":"-1","vender":["-1","-1","-1","-1"],"material_type":["-1","-1","-1","-1"]}},
 "filament_rack":{"vender":"-1","color_value":"0ffffff","material_type":"001001"}}`

func sample(t *testing.T) printer.Snapshot {
	var m map[string]any
	if err := json.Unmarshal([]byte(boxJSON), &m); err != nil {
		t.Fatal(err)
	}
	st := printer.New()
	st.Merge(m)
	return st.Snapshot()
}

func TestToolSlot(t *testing.T) {
	for n, want := range map[int]string{0: "T1A", 1: "T1B", 3: "T1D", 4: "T2A", 15: "T4D"} {
		if got, _ := ToolSlot(n); got != want {
			t.Errorf("T%d = %s want %s", n, got, want)
		}
	}
	if _, err := ToolSlot(16); err == nil {
		t.Error("T16")
	}
}

func TestNormalizeMap(t *testing.T) {
	m, err := NormalizeMap(map[string]string{"T0": "t1c", "T1B": "T1A"})
	if err != nil || m["T1A"] != "T1C" || m["T1B"] != "T1A" {
		t.Fatalf("%v %v", m, err)
	}
	if _, err := NormalizeMap(map[string]string{"T0": "T5A"}); err == nil {
		t.Error("bad slot accepted")
	}
}

func TestView(t *testing.T) {
	v := FromSnapshot(sample(t))
	if !v.Present || v.Enable != 1 || len(v.Units) != 2 {
		t.Fatalf("%+v", v)
	}
	u, s, ok := v.Slot("T1C")
	if !ok || !u.Connected || s.MaterialType != "PLA" || s.Color != "#1b04ae" || !s.Loaded {
		t.Fatalf("%+v %+v", u, s)
	}
	if _, s, _ := v.Slot("T1D"); s.Loaded {
		t.Error("T1D has no material")
	}
	if _, _, ok := v.Slot("T2A"); !ok {
		t.Error("T2 unit should be listed")
	}
	if u, _, _ := v.Slot("T2A"); u.Connected {
		t.Error("T2 not connected")
	}
	if v.Rack == nil || v.Rack.Color != "#ffffff" || v.Rack.MaterialCode != "001001" {
		t.Errorf("rack %+v", v.Rack)
	}
	if c, ok := BoxColor("#1B04AE"); !ok || c != "01b04ae" {
		t.Error(c)
	}
}

func TestGenericCode(t *testing.T) {
	cases := map[string]string{"TPU": "000005", "tpu 95a": "000005", "PLA": "000001", "PLA+": "000001",
		"Hyper PLA": "000001", "PETG-CF": "000014", "PLA-CF": "000006", "PA-CF": "000016", "Silk PLA": "000002",
		"PETG": "000003", "unobtainium": ""}
	for in, want := range cases {
		if got := GenericCode(in); got != want {
			t.Errorf("GenericCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenericName(t *testing.T) {
	if GenericName("000005") != "TPU" || GenericName("000008") != "PA" || GenericName("006001") != "" {
		t.Errorf("GenericName: %q %q %q", GenericName("000005"), GenericName("000008"), GenericName("006001"))
	}
}
