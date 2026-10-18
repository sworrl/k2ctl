package core

import (
	"slices"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/faults"
)

// End to end: an ESP32 counter posts through k2core_feed_evidence while a print runs; the
// counter stops, the watchdog warns (fault 9020), then pauses through print.on_problem
// (printer.print.pause, fault 9021), and the alarm can be marked as a false alarm.
func TestFeedWatchdogPausesOnCounterStop(t *testing.T) {
	// observe off: the observed-job checks would pause this job on their own
	h := newHarness(t, func(c *config.Config) { c.Print.Observe = false })
	if c, _ := errCode(h.fm.callAgent("k2core_feed_evidence", map[string]any{"source": "esp32:t", "kind": "verdict", "verdict": "maybe"})); c != 400 {
		t.Fatal("bad verdict accepted")
	}
	if c, _ := errCode(h.fm.callAgent("k2core_feed_feedback", map[string]any{"verdict": "real"})); c != 400 {
		t.Fatal("feedback with no alarm accepted")
	}
	// CFS off (side spool): only the external counter can see the stop.
	setObj(h, "box", map[string]any{"enable": 0})
	setObj(h, "print_stats", map[string]any{"state": "printing", "filename": "two.gcode", "filament_used": 0.0})
	used, measured := 0.0, 0.0
	paused := func() bool { return slices.Contains(h.fm.callList(), "printer.print.pause") }
	for i := 0; i < 600 && !paused(); i++ {
		h.advance(time.Second)
		used += 2
		if i < 240 {
			measured += 2
		}
		h.svc.st.Merge(map[string]any{"print_stats": map[string]any{"filament_used": used},
			"motion_report": map[string]any{"live_extruder_velocity": 2.0}})
		result(t, h.fm.callAgent("k2core_feed_evidence", map[string]any{"source": "esp32:t", "kind": "counter", "mm": measured}))
		h.svc.Tick()
	}
	h.waitFor("pause", paused)
	st := h.svc.feed.Status(h.svc.now())
	if st.State != "acted" || st.LastAlarm == nil || st.LastAlarm.Kind != "act" {
		t.Fatalf("status %+v", st)
	}
	h.waitFor("fault 9021", func() bool {
		var warn, act bool
		for _, r := range h.svc.faults.Active() {
			warn = warn || r.Code == faults.CodeFeedWarn
			act = act || (r.Code == faults.CodeFeedStopped && r.Action == "k2core_paused")
		}
		return warn && act
	})
	h.waitFor("feed state event", func() bool {
		for _, e := range h.fm.eventList() {
			if d, ok := e["data"].(map[string]any); ok && e["event"] == "state" && d["reason"] == "feed" {
				return true
			}
		}
		return false
	})
	res := result(t, h.fm.callAgent("k2core_feed_feedback", map[string]any{"verdict": "false_alarm"}))
	if al, _ := res["alarm"].(map[string]any); al == nil || al["mark"] != "false_alarm" {
		t.Fatalf("feedback %v", res)
	}
	if w := h.svc.feed.LearnedWeight("external"); w >= 0.9 {
		t.Fatalf("learned weight %.3f not lowered", w)
	}
	if _, ok := h.svc.Status()["feedwatch"]; !ok {
		t.Fatal("k2core_status has no feedwatch")
	}
	stat := result(t, h.fm.callAgent("k2core_feed_status", nil))
	if stat["state"] != "acted" || len(stat["sources"].([]any)) != 1 {
		t.Fatalf("k2core_feed_status %v", stat)
	}
}
