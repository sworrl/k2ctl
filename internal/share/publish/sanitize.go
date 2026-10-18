package publish

import (
	"math"

	"github.com/sworrl/k2ctl/internal/share/wire"
	"github.com/sworrl/k2ctl/internal/state"
)

// The status, filament and model shapes are the wire package's: that is the allow-list of
// docs/share.md, and the relay parses into the same types, so a field cannot exist on one
// side only. There is no field for a file name, a host, a cost or a time of day on purpose;
// adding one is a change to the contract, not a convenience.
type (
	Status   = wire.Status
	Filament = wire.Filament
	Model    = wire.Model
)

// stateName maps k2ctl's print state to the five the widget knows.
func stateName(s string) string {
	switch s {
	case "printing", "paused", "complete", "cancelled", "error":
		return s
	default:
		return "idle"
	}
}

// Sanitize builds the status from a snapshot and what the publisher knows about the job.
// Temperatures are rounded and the progress kept to one decimal: enough for a widget,
// nothing that fingerprints a machine.
func Sanitize(snap state.Status, fil []Filament, model *Model, hasPath, hasCamera bool, lapse int) Status {
	st := Status{
		State:       stateName(snap.Job.State),
		Progress:    math.Round(clamp(snap.Job.Progress, 0, 100)*10) / 10,
		Layer:       snap.Job.Layer,
		TotalLayers: snap.Job.TotalLayers,
		ElapsedS:    int64(snap.Job.Elapsed),
		TimeLeftS:   int64(snap.Job.TimeLeft),
		NozzleC:     int(math.Round(snap.Temps["nozzle"].Actual)),
		BedC:        int(math.Round(snap.Temps["bed"].Actual)),
		ChamberC:    int(math.Round(snap.Temps["chamber"].Actual)),
		Filament:    fil,
		Model:       model,
		HasPath:     hasPath,
		HasCamera:   hasCamera,
		LapseFrames: lapse,
	}
	if st.State == "idle" {
		st.Progress, st.Layer, st.TotalLayers, st.ElapsedS, st.TimeLeftS = 0, 0, 0, 0, 0
	}
	if st.State == "complete" {
		st.Progress, st.TimeLeftS = 100, 0
	}
	if st.Filament == nil {
		st.Filament = []Filament{}
	}
	st.Normalize()
	return st
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Changed reports whether two statuses differ in anything the widget shows (seq and
// updated are left out), so a quiet printer does not send a datagram it does not need to.
func Changed(a, b Status) bool {
	if a.State != b.State || a.Progress != b.Progress || a.Layer != b.Layer || a.TotalLayers != b.TotalLayers ||
		a.ElapsedS != b.ElapsedS || a.TimeLeftS != b.TimeLeftS || a.NozzleC != b.NozzleC || a.BedC != b.BedC ||
		a.ChamberC != b.ChamberC || a.HasPath != b.HasPath || a.HasCamera != b.HasCamera || a.LapseFrames != b.LapseFrames {
		return true
	}
	if len(a.Filament) != len(b.Filament) {
		return true
	}
	for i := range a.Filament {
		if a.Filament[i] != b.Filament[i] {
			return true
		}
	}
	if (a.Model == nil) != (b.Model == nil) {
		return true
	}
	return a.Model != nil && *a.Model != *b.Model
}
