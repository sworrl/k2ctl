package sysinfo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// The K2's buzzer hangs off GPIO 164 (PF4) on the SoC: the stock beep.sh sets the pin high
// for N seconds and that is the whole sound system (core-ui.md, "audio-server"). The same
// pin is the SoC's pwm6 output, so a tune is played as a hardware square wave per note
// (tune_pwm.go); where that is missing the pin is toggled from here at the note's
// frequency, half a period high, half low, which on a small piezo is still a perfectly
// recognisable jingle.
//
// Notes are written as "E6:90 G6:90 R:60 C7:200": a note name (C D E F G A B, with # or b)
// and octave, or R for a rest, then the length in milliseconds. Twelve-tone equal
// temperament from A4 = 440 Hz. A tune is at most 8 s long.

// Note is one parsed step of a tune.
type Note struct {
	Hz float64 // 0 is a rest
	Ms int
}

var noteIndex = map[string]int{"C": 0, "D": 2, "E": 4, "F": 5, "G": 7, "A": 9, "B": 11}

// ParseTune reads the notation above, or a preset name from Tunes.
func ParseTune(s string) ([]Note, error) {
	s = Resolve(s)
	var out []Note
	total := 0
	for _, tok := range strings.Fields(s) {
		name, msStr, ok := strings.Cut(tok, ":")
		if !ok {
			return nil, fmt.Errorf("tune: %q wants NAME:MS", tok)
		}
		ms, err := strconv.Atoi(msStr)
		if err != nil || ms < 10 || ms > 4000 {
			return nil, fmt.Errorf("tune: %q: length must be 10..4000 ms", tok)
		}
		n := Note{Ms: ms}
		if up := strings.ToUpper(name); up != "R" {
			semi, ok := noteIndex[up[:1]]
			if !ok {
				return nil, fmt.Errorf("tune: %q: unknown note", tok)
			}
			rest := up[1:]
			if strings.HasPrefix(rest, "#") {
				semi++
				rest = rest[1:]
			} else if strings.HasPrefix(rest, "B") && len(rest) > 1 {
				semi--
				rest = rest[1:]
			}
			oct, err := strconv.Atoi(rest)
			if err != nil || oct < 0 || oct > 8 {
				return nil, fmt.Errorf("tune: %q: octave must be 0..8", tok)
			}
			midi := (oct+1)*12 + semi
			n.Hz = 440 * math.Pow(2, float64(midi-69)/12)
		}
		total += ms
		if total > 10000 {
			return nil, fmt.Errorf("tune: longer than 10 s")
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tune: empty")
	}
	return out, nil
}

var tuneMu sync.Mutex

// GPIOPath is the sysfs node the buzzer is toggled through; tests point it at a file.
var GPIOPath = "/sys/class/gpio/gpio164/value"

// The buzzer's sweet band. A small piezo is loud and clean around its resonance (the
// stock script drove it at 4 kHz) and thin and "sickly" an octave or two below, so a tune
// written at concert pitch is shifted up by whole octaves until its middle sits in here.
const (
	BandLowHz  = 1800.0
	BandHighHz = 4800.0
)

// Fit transposes the notes by whole octaves so their geometric middle lands in the band
// (shift 0 keeps the written pitch). It returns the octaves moved.
func Fit(notes []Note) ([]Note, int) {
	logSum, n := 0.0, 0
	for _, x := range notes {
		if x.Hz > 0 {
			logSum += math.Log2(x.Hz)
			n++
		}
	}
	if n == 0 {
		return notes, 0
	}
	mid := math.Pow(2, logSum/float64(n))
	target := math.Sqrt(BandLowHz * BandHighHz) // ~2940 Hz
	oct := int(math.Round(math.Log2(target / mid)))
	if oct < -2 {
		oct = -2
	}
	if oct > 3 {
		oct = 3
	}
	return Shift(notes, 12*oct), oct
}

// Shift transposes by semitones.
func Shift(notes []Note, semitones int) []Note {
	if semitones == 0 {
		return notes
	}
	k := math.Pow(2, float64(semitones)/12)
	out := make([]Note, len(notes))
	for i, x := range notes {
		out[i] = x
		if x.Hz > 0 {
			out[i].Hz = x.Hz * k
		}
	}
	return out
}

// Tune plays notes on the buzzer. One at a time: a second caller waits. The pin is left low.
// The hardware PWM behind the pin plays it when it is there (tune_pwm.go); otherwise the
// pin is toggled from here on a thread at real-time priority (rt_linux.go), so the square
// wave is not chopped by whatever else the printer is doing; the pitch wobble that makes a
// bit-banged tune sound ill comes from exactly that.
func Tune(cfg config.SoundConfig, notes []Note) error {
	if !cfg.Enabled {
		return nil
	}
	tuneMu.Lock()
	defer tuneMu.Unlock()
	if err := tunePWM(cfg, notes); !errors.Is(err, errNoPWM) {
		return err
	}
	return tuneBitBang(notes)
}

// tuneBitBang toggles the GPIO at the note frequency from a busy loop.
func tuneBitBang(notes []Note) error {
	f, err := os.OpenFile(GPIOPath, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("buzzer: %w (run beep.sh once to export the pin)", err)
	}
	defer f.Close()
	defer f.WriteAt([]byte("0"), 0)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	restore := realtime()
	defer restore()
	on, off := []byte("1"), []byte("0")
	// the sysfs write itself takes a few microseconds; take that off each half period
	t0 := time.Now()
	for i := 0; i < 50; i++ {
		f.WriteAt(off, 0)
	}
	writeCost := time.Since(t0) / 50
	for _, n := range notes {
		end := time.Now().Add(time.Duration(n.Ms) * time.Millisecond)
		if n.Hz <= 0 {
			time.Sleep(time.Until(end))
			continue
		}
		half := time.Duration(float64(time.Second)/n.Hz/2) - writeCost
		if half < 20*time.Microsecond {
			half = 20 * time.Microsecond
		}
		// a hair of silence between notes so repeated notes are heard as two
		noteEnd := end.Add(-12 * time.Millisecond)
		next := time.Now()
		for next.Before(noteEnd) {
			f.WriteAt(on, 0)
			next = next.Add(half + writeCost)
			spinUntil(next)
			f.WriteAt(off, 0)
			next = next.Add(half + writeCost)
			spinUntil(next)
		}
		time.Sleep(time.Until(end))
	}
	return nil
}

// spinUntil waits for an absolute time without giving the CPU away: time.Sleep is far
// too coarse for a half period of a few hundred microseconds, and absolute deadlines keep
// the frequency exact even when one edge comes late.
func spinUntil(t time.Time) {
	for time.Now().Before(t) {
	}
}

// PlayTune parses and plays, within a timeout, for callers that hold a string. The tune
// is fitted to the buzzer's band unless cfg.TuneShift names a fixed semitone shift.
func PlayTune(ctx context.Context, cfg config.SoundConfig, s string) error {
	notes, err := ParseTune(s)
	if err != nil {
		return err
	}
	notes = Place(cfg, notes)
	if cfg.TuneTempo > 0 && cfg.TuneTempo != 1 {
		// 1.25 is a quarter faster, 0.8 a fifth slower
		for i := range notes {
			ms := float64(notes[i].Ms) / cfg.TuneTempo
			if ms < 10 {
				ms = 10
			}
			notes[i].Ms = int(ms)
		}
	}
	done := make(chan error, 1)
	go func() { done <- Tune(cfg, notes) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Place applies the config's pitch policy: "auto" (or empty) fits the tune to the band,
// a number is a fixed shift in semitones ("12" an octave up, "0" as written).
func Place(cfg config.SoundConfig, notes []Note) []Note {
	s := strings.TrimSpace(strings.ToLower(cfg.TuneShift))
	if s == "" || s == "auto" {
		out, _ := Fit(notes)
		return out
	}
	if v, err := strconv.Atoi(strings.TrimPrefix(s, "+")); err == nil {
		return Shift(notes, v)
	}
	out, _ := Fit(notes)
	return out
}
