package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/faults"
	"github.com/sworrl/k2ctl/os/core/internal/feedwatch"
	"github.com/sworrl/k2ctl/os/core/internal/moon"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// Feed watchdog (STATUS.md change request "feed watchdog, 2026-10-17"). The engine is
// internal/feedwatch; this file feeds it one sample a second from the subscribed status,
// carries out its warn and act decisions, and holds its three agent methods.

func (s *Service) newFeedwatch() *feedwatch.Engine {
	e := feedwatch.New(s.cfg.Feedwatch, filepath.Join(s.cfg.Paths.StateDir, "feedwatch.json"), s.log.Printf)
	s.mr.Handle("k2core_feed_evidence", s.mFeedEvidence)
	s.mr.Handle("k2core_feed_feedback", s.mFeedFeedback)
	s.mr.Handle("k2core_feed_status", func(context.Context, json.RawMessage) (any, error) {
		return s.feed.Status(s.now()), nil
	})
	return e
}

// feedSample reads one feedwatch sample from the status.
func feedSample(now time.Time, sn printer.Snapshot, prep bool) feedwatch.Sample {
	fs := feedwatch.Sample{T: now, State: sn.PrintState(), Prep: prep}
	fs.FilamentUsed, fs.HasUsed = printer.AsFloat(sn.Get("print_stats", "filament_used"))
	fs.Velocity, fs.HasVelocity = printer.AsFloat(sn.Get("motion_report", "live_extruder_velocity"))
	fs.Power, fs.HasPower = printer.AsFloat(sn.Get("extruder", "power"))
	if en, ok := printer.AsFloat(sn.Get("box", "enable")); ok && en == 1 {
		fs.BoxEnable = true
	}
	if box, ok := sn["box"]; ok {
		for id := 1; id <= 4; id++ {
			u, ok := box[fmt.Sprintf("T%d", id)].(map[string]any)
			if !ok || printer.AsString(u["state"]) != "connect" {
				continue
			}
			// A float while filament is fed through this unit, "None" otherwise.
			if w, ok := printer.AsFloat(u["measuring_wheel"]); ok {
				if fs.Wheels == nil {
					fs.Wheels = map[int]float64{}
				}
				fs.Wheels[id] = w
			}
		}
	}
	fs.Filament, fs.HasFilament = sn.FilamentDetected()
	fs.Fans = map[string]float64{}
	for name, src := range map[string][2]string{
		"fan0": {"output_pin fan0", "value"}, "fan1": {"output_pin fan1", "value"}, "fan2": {"output_pin fan2", "value"},
		"hotend_fan": {"heater_fan hotend_fan", "speed"}, "chamber_fan": {"temperature_fan chamber_fan", "speed"},
	} {
		if v, ok := printer.AsFloat(sn.Get(src[0], src[1])); ok {
			fs.Fans[name] = v
		}
	}
	if fb, ok := sn["fan_feedback"]; ok && len(fb) > 0 {
		fs.FanFeedback = fb
	}
	if arr, ok := sn.Get("prtouch_v3", "pres_data").([]any); ok {
		fs.HasPres = true
		for _, v := range arr {
			f, _ := printer.AsFloat(v)
			fs.Pres = append(fs.Pres, f)
		}
	}
	return fs
}

// checkFeed runs in Tick.
func (s *Service) checkFeed(now time.Time, sn printer.Snapshot) {
	res := s.feed.Observe(feedSample(now, sn, s.prepRunning()))
	if res.Warn {
		rec := faults.NewRecord(faults.CodeFeedWarn, now)
		rec.RawMsg = res.Alarm.Detail
		rec.Values = []any{res.Alarm.ID, res.Alarm.Contributors}
		rec.Printing = true
		s.addFault(rec)
		if s.cfg.Feedwatch.WarnSound && !s.cfg.Sound.OnFault {
			go s.playOrBeep(s.cfg.Sound.FaultTune, 0.5)
		}
	}
	if res.Act {
		go s.feedAct(res.Alarm, now)
	}
	if res.Changed {
		s.emit("feed")
	}
}

// feedAct does what feedwatch.action says ("on_problem": what print.on_problem says).
func (s *Service) feedAct(al feedwatch.Alarm, now time.Time) {
	action := s.cfg.Feedwatch.Action
	if action == "on_problem" {
		action = s.cfg.Print.OnProblem
	}
	rec := faults.NewRecord(faults.CodeFeedStopped, now)
	rec.RawMsg = al.Detail
	rec.Values = []any{al.ID, al.Contributors}
	rec.Printing = true
	if action != "warn" {
		ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout())
		if err := s.printAction(ctx, action); err != nil {
			rec.RawMsg += " (" + action + " failed: " + err.Error() + ")"
		} else {
			rec.Action = "k2core_" + map[string]string{"pause": "paused", "cancel": "cancelled"}[action]
		}
		cancel()
	}
	s.log.Printf("feedwatch: acted (%s): %s", action, al.Detail)
	s.addFault(rec)
}

// mFeedEvidence is k2core_feed_evidence: a motion sensor's counter or k2eye's verdict.
func (s *Service) mFeedEvidence(ctx context.Context, raw json.RawMessage) (any, error) {
	var ev feedwatch.Evidence
	if err := decode(raw, &ev); err != nil {
		return nil, err
	}
	if err := s.feed.Evidence(ev, s.now()); err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	return map[string]any{"ok": true}, nil
}

// mFeedFeedback is k2core_feed_feedback: mark the last warning or pause (or alarm id) as a
// false alarm or as real.
func (s *Service) mFeedFeedback(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Verdict string `json:"verdict"`
		ID      int    `json:"id"`
	}
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	al, err := s.feed.Feedback(a.Verdict, a.ID)
	if err != nil {
		return nil, moon.Errf(400, "%v", err)
	}
	s.emit("feed")
	return map[string]any{"alarm": al, "status": s.feed.Status(s.now())}, nil
}
