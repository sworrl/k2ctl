package publish

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sworrl/k2ctl/internal/state"
)

func snap() state.Status {
	return state.Status{
		Job:     state.Job{File: "customer_secret_part.gcode", State: "printing", Progress: 41.26, Layer: 20, TotalLayers: 51, TimeLeft: 11353, Elapsed: 6961, StartedAt: 1792244193},
		Printer: state.Printer{Hostname: "K2-3EA5", Name: "The Means", Model: "K2", Firmware: "1.1.7.0"},
		Temps:   map[string]state.Temp{"nozzle": {Actual: 219.9}, "bed": {Actual: 65.04}, "chamber": {Actual: 37.89}},
	}
}

// The allow-list: what a status says, and what it never says.
func TestSanitize(t *testing.T) {
	st := Sanitize(snap(), []Filament{{Type: "PLA", Color: "#ffffff"}}, &Model{Layers: 51, HeightMM: 10.04}, true, false, 12)
	if st.State != "printing" || st.Progress != 41.3 || st.Layer != 20 || st.TotalLayers != 51 || st.ElapsedS != 6961 || st.TimeLeftS != 11353 {
		t.Fatalf("job fields: %+v", st)
	}
	if st.NozzleC != 220 || st.BedC != 65 || st.ChamberC != 38 {
		t.Fatalf("temps: %+v", st)
	}
	if !st.HasPath || st.HasCamera || st.LapseFrames != 12 || st.Model.Layers != 51 || st.Filament[0].Type != "PLA" {
		t.Fatalf("extras: %+v", st)
	}
	b, _ := json.Marshal(st)
	for _, leak := range []string{"customer", "gcode", "K2-3EA5", "Means", "1.1.7", "1792244193", "cost", "host"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("status leaks %q: %s", leak, b)
		}
	}
	// idle and complete tidy the numbers
	s := snap()
	s.Job.State = "standby"
	if st := Sanitize(s, nil, nil, false, false, 0); st.State != "idle" || st.Progress != 0 || st.Layer != 0 || st.TimeLeftS != 0 || st.Filament == nil {
		t.Fatalf("idle: %+v", st)
	}
	s.Job.State = "complete"
	if st := Sanitize(s, nil, nil, false, false, 0); st.State != "complete" || st.Progress != 100 || st.TimeLeftS != 0 {
		t.Fatalf("complete: %+v", st)
	}
}

func TestChanged(t *testing.T) {
	a := Sanitize(snap(), []Filament{{Type: "PLA", Color: "#ffffff"}}, &Model{Layers: 51}, true, true, 3)
	b := a
	b.Seq, b.Updated = 99, "later"
	if Changed(a, b) {
		t.Fatal("seq and updated must not count")
	}
	b.LapseFrames = 4
	if !Changed(a, b) {
		t.Fatal("lapse frames count")
	}
	c := a
	c.Filament = []Filament{{Type: "PETG", Color: "#ffffff"}}
	if !Changed(a, c) {
		t.Fatal("filament counts")
	}
	d := a
	d.Model = nil
	if !Changed(a, d) {
		t.Fatal("model counts")
	}
}

func TestStoreAndPairing(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Get(); c.Enabled || !c.IncludeModel || c.StatusIntervalS != 2 {
		t.Fatalf("defaults: %+v", c)
	}
	if _, err := s.Pair("https://not-a-link"); err == nil {
		t.Fatal("bad link accepted")
	}
	link := "k2share2://status.example.com:8787/c_AAAAAAAAAAAAAAAAAAAAAA#K_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	c, err := s.Pair(link)
	if err != nil {
		t.Fatal(err)
	}
	if c.RelayHost != "status.example.com:8787" || c.ChannelID != "c_AAAAAAAAAAAAAAAAAAAAAA" || c.Key == "" {
		t.Fatalf("paired: %+v", c)
	}
	pk := s.Pubkey()
	if len(pk) != 43 {
		t.Fatalf("pubkey %q", pk)
	}
	// reopening keeps the pairing and the signing key, and the file is private
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get().Key != c.Key || s2.Pubkey() != pk {
		t.Fatal("not persisted")
	}
	if c, _ := s2.Unpair(); c.Key != "" || c.Enabled {
		t.Fatalf("unpair: %+v", c)
	}
	if _, err := s2.Update(func(c *Config) { c.StatusIntervalS = 0; c.CameraIntervalS = 9999 }); err != nil {
		t.Fatal(err)
	}
	if c := s2.Get(); c.StatusIntervalS != 1 || c.CameraIntervalS != 600 {
		t.Fatalf("clamp: %+v", c)
	}
}
