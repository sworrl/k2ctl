// Package safety holds the duties Klipper doesn't cover on the K2 (core-ui.md section 11):
// heaters off after a cancel, after a long idle and after a long pause, and noticing Klipper
// shutdowns, runouts and pending power-loss resumes. Monitor is pure: the service feeds it
// snapshots and runs the actions it returns, so it can be tested with a fake clock.
package safety

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

const (
	ActHeatersOff = "heaters_off"
	ActFault      = "fault"
)

type Action struct {
	Kind   string
	Code   int    // fault code for ActFault and the record that goes with ActHeatersOff
	Reason string // plain sentence
}

type Monitor struct {
	cfg config.SafetyConfig

	lastPrint   string
	lastKlippy  string
	cancelAt    time.Time
	heatSig     string
	heatSince   time.Time
	idleFired   bool
	pausedSince time.Time
	pauseFired  bool
	lastFil     *bool
	runoutAt    time.Time // sensor went empty mid-file; waiting for Klipper to pause
	powerLoss   bool
}

// RunoutConfirm is how long after the sensor goes empty Klipper has to pause for k2core to
// call it a runout.
const RunoutConfirm = 60 * time.Second

// fileFinished reports a job whose file has been read to the end (the end gcode, which
// retracts and cuts filament back into the CFS, empties the toolhead sensor on purpose).
func fileFinished(sn printer.Snapshot) bool {
	if p, ok := printer.AsFloat(sn.Get("virtual_sdcard", "progress")); ok && p >= 0.995 {
		return true
	}
	pos, ok1 := printer.AsFloat(sn.Get("virtual_sdcard", "file_position"))
	size, ok2 := printer.AsFloat(sn.Get("virtual_sdcard", "file_size"))
	return ok1 && ok2 && size > 0 && size-pos < 4096
}

func New(cfg config.SafetyConfig) *Monitor { return &Monitor{cfg: cfg} }

// Tick looks at one snapshot. busy is true while k2core runs a print prep (heaters are on
// on purpose then).
func (m *Monitor) Tick(now time.Time, sn printer.Snapshot, busy bool) []Action {
	var out []Action
	if len(sn) == 0 {
		return nil
	}

	ks := sn.KlippyState()
	if ks != m.lastKlippy {
		if (ks == "shutdown" || ks == "error") && m.lastKlippy != "shutdown" && m.lastKlippy != "error" {
			msg := strings.TrimSpace(sn.Str("webhooks", "state_message"))
			out = append(out, Action{Kind: ActFault, Code: faults.CodeKlippyShutdown, Reason: msg})
		}
		m.lastKlippy = ks
	}
	if ks != "" && ks != "ready" {
		// Klipper is not running: heater targets are meaningless and gcode can't be sent.
		m.heatSig = ""
		return out
	}

	ps := sn.PrintState()
	if ps != m.lastPrint {
		switch ps {
		case "cancelled", "error":
			// Only on a real transition, not on the first snapshot after k2core starts.
			if m.lastPrint != "" {
				m.cancelAt = now.Add(time.Duration(m.cfg.HeatersOffAfterCancelS) * time.Second)
			}
		case "printing":
			m.cancelAt = time.Time{}
		}
		if ps == "paused" {
			m.pausedSince = now
			m.pauseFired = false
		}
		m.lastPrint = ps
	}
	active := sn.Active()

	if !m.cancelAt.IsZero() && !now.Before(m.cancelAt) {
		m.cancelAt = time.Time{}
		if !active && !busy && sn.AnyHeaterOn() {
			out = append(out, Action{Kind: ActHeatersOff, Code: faults.CodeHeatersOff,
				Reason: fmt.Sprintf("Heaters turned off %d s after the print was %s.", m.cfg.HeatersOffAfterCancelS, ps)})
		}
	}

	// Idle heater timeout. The clock restarts whenever a target changes.
	if !active && !busy && sn.AnyHeaterOn() {
		sig := heaterSig(sn)
		if sig != m.heatSig {
			m.heatSig, m.heatSince, m.idleFired = sig, now, false
		}
		lim := time.Duration(m.cfg.IdleHeaterTimeoutMin) * time.Minute
		if lim > 0 && !m.idleFired && now.Sub(m.heatSince) >= lim {
			m.idleFired = true
			out = append(out, Action{Kind: ActHeatersOff, Code: faults.CodeHeatersOff,
				Reason: fmt.Sprintf("Heaters were on for %d min with no print. Turned off.", m.cfg.IdleHeaterTimeoutMin)})
		}
	} else {
		m.heatSig = ""
	}

	// Paused heater timeout.
	if ps == "paused" && sn.AnyHeaterOn() {
		lim := time.Duration(m.cfg.PausedHeaterTimeoutMin) * time.Minute
		if lim > 0 && !m.pauseFired && now.Sub(m.pausedSince) >= lim {
			m.pauseFired = true
			out = append(out, Action{Kind: ActHeatersOff, Code: faults.CodeHeatersOff,
				Reason: fmt.Sprintf("The print was paused for %d min. Heaters turned off. Reheat before resuming.", m.cfg.PausedHeaterTimeoutMin)})
		}
	}

	// Runout at the toolhead sensor. Klipper pauses by itself (pause_on_runout); k2core
	// only reports it, and only when it is real: the sensor went empty while the file was
	// mid-way (not during the end gcode, not during k2core's own load or unload) and Klipper
	// then paused within RunoutConfirm. A sensor that refills cancels it.
	if det, ok := sn.FilamentDetected(); ok {
		if m.lastFil != nil && *m.lastFil && !det && ps == "printing" && !busy && !fileFinished(sn) {
			m.runoutAt = now
		}
		if det {
			m.runoutAt = time.Time{}
		}
		m.lastFil = &det
	}
	if !m.runoutAt.IsZero() {
		switch {
		case ps == "paused":
			m.runoutAt = time.Time{}
			out = append(out, Action{Kind: ActFault, Code: faults.CodeRunout, Reason: "Toolhead filament sensor reports no filament; Klipper paused the print."})
		case now.Sub(m.runoutAt) > RunoutConfirm || ps != "printing":
			m.runoutAt = time.Time{}
		}
	}

	pl := sn.PowerLossPending()
	if pl && !m.powerLoss && !active {
		out = append(out, Action{Kind: ActFault, Code: faults.CodePowerLoss, Reason: "Klipper reports an interrupted print that could be resumed."})
	}
	m.powerLoss = pl
	return out
}

func heaterSig(sn printer.Snapshot) string {
	h := sn.Heaters()
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%.1f;", k, h[k])
	}
	return b.String()
}
