package config

import (
	"errors"
	"fmt"
)

// FeedDetector is one feed watchdog detector's switch and base weight.
type FeedDetector struct {
	Enable bool    `json:"enable"`
	Weight float64 `json:"weight"`
}

// FeedDetectors are the six detectors of the feed watchdog (STATUS.md change request
// "feed watchdog, 2026-10-17"): D1 CFS measuring wheel, D2 external motion sensors, D3 heater
// power, D4 strain gauge (placeholder), D5 camera verdicts, D6 toolhead filament sensor.
type FeedDetectors struct {
	CFSWheel    FeedDetector `json:"cfs_wheel"`
	External    FeedDetector `json:"external"`
	Heater      FeedDetector `json:"heater"`
	StrainGauge FeedDetector `json:"strain_gauge"`
	Camera      FeedDetector `json:"camera"`
	Toolhead    FeedDetector `json:"toolhead"`
}

// FeedwatchConfig sets the feed watchdog (internal/feedwatch).
type FeedwatchConfig struct {
	Enable bool `json:"enable"`
	// WindowS is the rolling window, EvalS how often a window is evaluated.
	WindowS int `json:"window_s"`
	EvalS   int `json:"eval_s"`
	// Windows with less commanded filament than MinCommandedMM are skipped.
	MinCommandedMM float64 `json:"min_commanded_mm"`
	// StartGraceS: no windows this long after the print's first extrusion (purge, prime).
	StartGraceS int `json:"start_grace_s"`
	// Warn and Act are thresholds on the smoothed score; WarnWindows and ActWindows are how
	// many evaluated windows in a row it must stay above them.
	Warn        float64 `json:"warn"`
	Act         float64 `json:"act"`
	WarnWindows int     `json:"warn_windows"`
	ActWindows  int     `json:"act_windows"`
	// Smoothing is the weight of the newest window in the smoothed score (1: no smoothing).
	Smoothing float64 `json:"smoothing"`
	// Score "mean": S is the weighted mean of the evidence of the detectors that have an
	// opinion (sum w*c*e / sum w*c), so it spans -1..+1 whichever detectors are present.
	// "sum": the plain sum w*c*e as written in the change request.
	Score string `json:"score"`
	// MinMass: in "mean" scoring the divisor is at least this, so a detector alone speaks with
	// its learned weight (heater 0.15 at full confidence: S 1.0; after false alarms lower it
	// to 0.075: S 0.5, no longer a warning).
	MinMass float64 `json:"min_mass"`
	// LowWeight: detectors whose learned weight is below this are low-weight. Low-weight
	// detectors alone can warn, but act only when two of them agree for twice ActWindows.
	LowWeight float64 `json:"low_weight"`
	// Action when the score acts: "on_problem" (do what print.on_problem says), "warn",
	// "pause" or "cancel".
	Action string `json:"action"`
	// WarnSound plays sound.fault_tune on a warning even when sound.on_fault is off.
	WarnSound bool `json:"warn_sound"`
	// FilamentDiameterMM converts commanded mm/s to volumetric flow for the heater detector.
	FilamentDiameterMM float64 `json:"filament_diameter_mm"`
	// HeaterWindowS is the heater detector's own window: minutes, because the heater's
	// control loop cycles power over about 5 min even at steady flow. HeaterMinFlow: under
	// this commanded volumetric flow (mm3/s) the heater detector has no opinion.
	HeaterWindowS int     `json:"heater_window_s"`
	HeaterMinFlow float64 `json:"heater_min_flow_mm3_s"`
	// CameraValidS: a camera verdict stays valid this long. ExternalStaleS: an external
	// counter that has not posted for this long has no opinion.
	CameraValidS   int `json:"camera_valid_s"`
	ExternalStaleS int `json:"external_stale_s"`
	// CalibrationWindows: windows with enough flow needed to learn a wheel or counter scale.
	CalibrationWindows int           `json:"calibration_windows"`
	Detectors          FeedDetectors `json:"detectors"`
}

// DefaultFeedwatch is the change request's defaults.
func DefaultFeedwatch() FeedwatchConfig {
	return FeedwatchConfig{
		Enable: true, WindowS: 30, EvalS: 5, MinCommandedMM: 3, StartGraceS: 60,
		Warn: 0.5, Act: 0.8, WarnWindows: 2, ActWindows: 3, Smoothing: 0.5, Score: "mean", MinMass: 0.15,
		LowWeight: 0.5, Action: "on_problem", WarnSound: true, FilamentDiameterMM: 1.75,
		HeaterWindowS: 300, HeaterMinFlow: 3,
		CameraValidS: 120, ExternalStaleS: 5, CalibrationWindows: 3,
		Detectors: FeedDetectors{
			CFSWheel:    FeedDetector{Enable: true, Weight: 0.9},
			External:    FeedDetector{Enable: true, Weight: 0.9},
			Heater:      FeedDetector{Enable: true, Weight: 0.15},
			StrainGauge: FeedDetector{Enable: false, Weight: 0},
			Camera:      FeedDetector{Enable: true, Weight: 0.3},
			Toolhead:    FeedDetector{Enable: true, Weight: 1.0},
		},
	}
}

func (f *FeedwatchConfig) validate() error {
	if f.WindowS < 10 || f.WindowS > 300 || f.EvalS < 1 || f.EvalS > f.WindowS {
		return errors.New("feedwatch: window_s 10..300, eval_s 1..window_s")
	}
	if f.MinCommandedMM < 0 || f.MinCommandedMM > 100 || f.StartGraceS < 0 || f.StartGraceS > 3600 {
		return errors.New("feedwatch: min_commanded_mm 0..100, start_grace_s 0..3600")
	}
	if f.Warn <= 0 || f.Act < f.Warn || f.WarnWindows < 1 || f.ActWindows < 1 || f.WarnWindows > 60 || f.ActWindows > 60 {
		return errors.New("feedwatch: 0 < warn <= act, warn_windows and act_windows 1..60")
	}
	if f.Smoothing <= 0 || f.Smoothing > 1 || f.LowWeight < 0 || f.LowWeight > 2 {
		return errors.New("feedwatch: smoothing 0..1 (not 0), low_weight 0..2")
	}
	if f.MinMass < 0 || f.MinMass > 5 {
		return errors.New("feedwatch.min_mass must be 0..5")
	}
	if f.Score != "mean" && f.Score != "sum" {
		return errors.New("feedwatch.score must be mean or sum")
	}
	switch f.Action {
	case "on_problem", "warn", "pause", "cancel":
	default:
		return fmt.Errorf("feedwatch.action must be on_problem, warn, pause or cancel, got %q", f.Action)
	}
	if f.FilamentDiameterMM < 1 || f.FilamentDiameterMM > 3.5 {
		return errors.New("feedwatch.filament_diameter_mm must be 1..3.5")
	}
	if f.HeaterWindowS < 60 || f.HeaterWindowS > 900 || f.HeaterMinFlow < 0 || f.HeaterMinFlow > 50 {
		return errors.New("feedwatch: heater_window_s 60..900, heater_min_flow_mm3_s 0..50")
	}
	if f.CameraValidS < 5 || f.CameraValidS > 3600 || f.ExternalStaleS < 1 || f.ExternalStaleS > 60 {
		return errors.New("feedwatch: camera_valid_s 5..3600, external_stale_s 1..60")
	}
	if f.CalibrationWindows < 1 || f.CalibrationWindows > 60 {
		return errors.New("feedwatch.calibration_windows must be 1..60")
	}
	d := f.Detectors
	for name, w := range map[string]float64{"cfs_wheel": d.CFSWheel.Weight, "external": d.External.Weight,
		"heater": d.Heater.Weight, "strain_gauge": d.StrainGauge.Weight, "camera": d.Camera.Weight, "toolhead": d.Toolhead.Weight} {
		if w < 0 || w > 2 {
			return fmt.Errorf("feedwatch.detectors.%s.weight must be 0..2", name)
		}
	}
	return nil
}
