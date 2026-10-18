package sysinfo

import "testing"

// The base presets in tunes.go; everything else came from tunes_library.go.
const basePresets = 11

func TestLibrary(t *testing.T) {
	all := Tunes()
	if len(all) < basePresets+70 {
		t.Fatalf("library has %d tunes, want at least %d", len(all)-basePresets, 70)
	}
	kinds := map[string]int{}
	for name, def := range all {
		notes, err := ParseTune(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		total := 0
		for _, n := range notes {
			total += n.Ms
		}
		kinds[def.Kind]++
		switch def.Kind {
		case "complete":
			if total < 2500 || total > 8500 {
				t.Errorf("%s (%s): %d ms, complete tunes are 2.5..8.5 s", name, def.Title, total)
			}
		case "alert":
			if total > 2500 {
				t.Errorf("%s (%s): %d ms, alerts are under 2.5 s", name, def.Title, total)
			}
		case "fun":
			if total > 10000 {
				t.Errorf("%s: %d ms", name, total)
			}
		default:
			t.Errorf("%s: unknown kind %q", name, def.Kind)
		}
		if def.Title == "" {
			t.Errorf("%s: no title", name)
		}
	}
	if kinds["complete"] < 35 || kinds["alert"] < 15 {
		t.Errorf("kinds: %v", kinds)
	}
	for _, k := range []string{"done", "zarathustra", "axelf", "boingo", "ode", "tetris", "granvals", "williamtell", "charge", "encounters", "wahwah"} {
		if _, ok := all[k]; !ok {
			t.Errorf("base preset %s missing (a library key collided with it?)", k)
		}
	}
	if Resolve("random") == "" || Resolve("random:alert") == "" || Resolve("random:alert") == "random:alert" {
		t.Error("random picks")
	}
	t.Logf("%d tunes: %v", len(all), kinds)
}
