package sysinfo

import (
	"math/rand"
	"sort"
	"strings"
	"sync"
)

// TuneDef is one entry of the library. Kind sorts it: "complete" (a few seconds, for the
// end of a print and the random pick), "alert" (under about two seconds, for faults,
// starts and pauses), "fun" (anything longer or sillier, on demand).
type TuneDef struct {
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Notes string `json:"notes"`
}

// Presets a tune can be named by (sound.complete_tune, k2core_beep {"tune": "axelf"}).
// Transcribed by ear as single-voice motifs for a one-pin buzzer, a few seconds each; the
// public-domain ones are faithful, the film, TV and game riffs are recognisable
// approximations of their best-known bars. Lengths are in milliseconds at roughly the
// original tempo, written at concert pitch; sound.tune_shift moves them to where the piezo
// sings (one octave up on the K2). tunes_library.go adds the big set.
var (
	tunesMu sync.RWMutex
	tunes   = map[string]TuneDef{
		"done":        {"Done (ours)", "alert", "E6:90 G6:90 E7:90 C7:90 D7:90 G7:260"},
		"zarathustra": {"Also sprach Zarathustra", "complete", "C5:650 G5:650 C6:650 E6:330 Eb6:900 R:250 C5:650 G5:650 C6:650 Eb6:330 E6:900"},
		"axelf":       {"Axel F", "complete", "F5:260 R:110 Ab5:260 F5:140 R:60 F5:140 Bb5:260 F5:260 Eb5:260 F5:260 R:110 C6:260 F5:140 R:60 F5:140 Db6:260 C6:260 Ab5:260 F5:260 C6:260 F6:260 F5:140 Eb5:140 R:60 Eb5:140 C5:260 G5:260 F5:560"},
		"boingo":      {"Dead Man's Party", "complete", "E5:150 E5:150 E5:150 D5:150 E5:300 G5:300 E5:150 D5:150 B4:300 R:150 E5:150 E5:150 E5:150 D5:150 E5:300 G5:300 A5:300 G5:150 E5:450"},
		"ode":         {"Ode to Joy", "complete", "E5:300 E5:300 F5:300 G5:300 G5:300 F5:300 E5:300 D5:300 C5:300 C5:300 D5:300 E5:300 E5:450 D5:150 D5:600"},
		"tetris":      {"Korobeiniki (Tetris)", "complete", "E6:300 B5:150 C6:150 D6:300 C6:150 B5:150 A5:300 A5:150 C6:150 E6:300 D6:150 C6:150 B5:450 C6:150 D6:300 E6:300 C6:300 A5:300 A5:450"},
		"granvals":    {"Gran Vals (the Nokia bars)", "complete", "E6:150 D6:150 F#5:300 G#5:300 C#6:150 B5:150 D5:300 E5:300 B5:150 A5:150 C#5:300 E5:300 A5:700"},
		"williamtell": {"William Tell gallop", "complete", "E5:120 E5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:120 G5:120 G5:120 E5:120 E5:120 C5:120 C5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:120 G5:120 G5:120 E5:120 E5:120 C5:120 C5:120 E5:400"},
		"charge":      {"Charge!", "alert", "G5:120 C6:120 E6:120 G6:330 E6:120 G6:600"},
		"encounters":  {"Close Encounters", "alert", "G5:400 A5:400 F5:400 F4:400 C5:900"},
		"wahwah":      {"Sad trombone", "alert", "Bb4:450 A4:450 Ab4:450 G4:900"},
	}
	lastRandom string
)

// addTunes merges a set into the library (tunes_library.go calls it from init).
func addTunes(more map[string]TuneDef) {
	tunesMu.Lock()
	defer tunesMu.Unlock()
	for k, v := range more {
		tunes[strings.ToLower(k)] = v
	}
}

// Tunes returns a copy of the library.
func Tunes() map[string]TuneDef {
	tunesMu.RLock()
	defer tunesMu.RUnlock()
	out := make(map[string]TuneDef, len(tunes))
	for k, v := range tunes {
		out[k] = v
	}
	return out
}

// TuneNames lists the presets, sorted; kind "" means all.
func TuneNames(kind string) []string {
	tunesMu.RLock()
	defer tunesMu.RUnlock()
	out := make([]string, 0, len(tunes))
	for k, v := range tunes {
		if kind == "" || v.Kind == kind {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Resolve turns a preset name into its notes; "random" and "random:<kind>" pick one
// (never the same twice in a row); anything else is returned as given.
func Resolve(tune string) string {
	t := strings.ToLower(strings.TrimSpace(tune))
	if t == "random" || strings.HasPrefix(t, "random:") {
		kind := "complete"
		if strings.HasPrefix(t, "random:") {
			kind = strings.TrimPrefix(t, "random:")
		}
		names := TuneNames(kind)
		if len(names) == 0 {
			names = TuneNames("")
		}
		if len(names) == 0 {
			return tune
		}
		pick := names[rand.Intn(len(names))]
		if len(names) > 1 {
			for pick == lastRandom {
				pick = names[rand.Intn(len(names))]
			}
		}
		lastRandom = pick
		t = pick
	}
	tunesMu.RLock()
	defer tunesMu.RUnlock()
	if d, ok := tunes[t]; ok {
		return d.Notes
	}
	return tune
}

// Pick is Resolve for callers that want to know which preset a "random" became: it returns
// the preset's name (which Resolve then maps to notes without another random draw), or the
// input unchanged when it is not a preset.
func Pick(tune string) string {
	t := strings.ToLower(strings.TrimSpace(tune))
	if t == "random" || strings.HasPrefix(t, "random:") {
		notes := Resolve(t)
		tunesMu.RLock()
		defer tunesMu.RUnlock()
		for name, d := range tunes {
			if d.Notes == notes {
				return name
			}
		}
		return notes
	}
	return tune
}
