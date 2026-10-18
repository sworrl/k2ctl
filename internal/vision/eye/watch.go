package eye

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"time"
)

// The watcher is k2eye's stand-in for the printer's own AI: while a print runs it checks
// the camera on a timer, runs a first-layer check once early in the job, and (only when
// pause_on_fail is set) pauses after fail_streak confident fails in a row. Same idea as
// the stock "AI pause print" switch, different eyes.

type watchState struct {
	Running    bool      `json:"running"`
	Job        string    `json:"job"`
	LastCheck  time.Time `json:"last_check"`
	LastResult string    `json:"last_result"`
	Streak     int       `json:"fail_streak_now"`
	FirstDone  string    `json:"first_layer_done_for"`
	PausedFor  string    `json:"paused_for"`
	LastError  string    `json:"last_error,omitempty"`
}

// WatchPatch changes some watcher settings; nil fields stay as they are.
type WatchPatch struct {
	Enabled       *bool     `json:"enabled"`
	IntervalS     *int      `json:"interval_s"`
	Providers     *[]string `json:"providers"`
	Policy        *string   `json:"policy"`
	PauseOnFail   *bool     `json:"pause_on_fail"`
	FailStreak    *int      `json:"fail_streak"`
	MinConfidence *float64  `json:"min_confidence"`
	FeedEnabled   *bool     `json:"feed_enabled"`    // the extrusion check for k2core (feed.enabled)
	FeedIntervalS *int      `json:"feed_interval_s"` // feed.interval_s
}

func (e *Eye) PatchWatch(p WatchPatch) error {
	e.watchMu.Lock()
	defer e.watchMu.Unlock()
	w := e.Cfg.Watch
	if p.Enabled != nil {
		w.Enabled = *p.Enabled
	}
	if p.IntervalS != nil {
		if *p.IntervalS < 30 {
			return errors.New("interval_s must be at least 30")
		}
		w.IntervalS = *p.IntervalS
	}
	if p.Providers != nil {
		for _, n := range *p.Providers {
			if _, ok := e.Cfg.Provider[n]; !ok {
				return fmt.Errorf("no provider %q", n)
			}
		}
		if len(*p.Providers) == 0 {
			return errors.New("providers cannot be empty")
		}
		w.Providers = *p.Providers
	}
	if p.Policy != nil {
		if *p.Policy != "any" && *p.Policy != "all" {
			return errors.New("policy must be any or all")
		}
		w.Policy = *p.Policy
	}
	if p.PauseOnFail != nil {
		w.PauseOnFail = *p.PauseOnFail
	}
	if p.FailStreak != nil && *p.FailStreak >= 1 {
		w.FailStreak = *p.FailStreak
	}
	if p.MinConfidence != nil && *p.MinConfidence > 0 && *p.MinConfidence <= 1 {
		w.MinConfidence = *p.MinConfidence
	}
	f := e.Cfg.Feed
	if p.FeedEnabled != nil {
		f.Enabled = *p.FeedEnabled
	}
	if p.FeedIntervalS != nil {
		if *p.FeedIntervalS < 30 {
			return errors.New("feed_interval_s must be at least 30")
		}
		f.IntervalS = *p.FeedIntervalS
	}
	e.Cfg.Watch = w
	e.Cfg.Feed = f
	return e.Cfg.Save()
}

func (e *Eye) watchView() map[string]any {
	e.watchMu.Lock()
	v := map[string]any{"config": e.Cfg.Watch, "state": e.watch}
	e.watchMu.Unlock()
	v["feed"] = e.feedView()
	return v
}

// RunWatch loops until ctx ends. It wakes every 15 s, but only spends model calls while a
// print is running and the watcher is enabled.
func (e *Eye) RunWatch(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		e.watchMu.Lock()
		cfg := e.Cfg.Watch
		ws := e.watch
		e.watchMu.Unlock()
		if !cfg.Enabled {
			e.setWatch(func(s *watchState) { s.Running = false })
			continue
		}
		st, err := e.Status(ctx)
		if err != nil {
			e.setWatch(func(s *watchState) { s.LastError = err.Error() })
			continue
		}
		state, _ := st.Job["state"].(string)
		file, _ := st.Job["file"].(string)
		layer, _ := st.Job["layer"].(float64)
		if state != "printing" {
			e.setWatch(func(s *watchState) { s.Running = false; s.Streak = 0 })
			continue
		}
		if ws.Job != file {
			ws = watchState{Job: file}
			e.setWatch(func(s *watchState) { *s = ws })
		}
		e.setWatch(func(s *watchState) { s.Running = true })

		check := ""
		switch {
		case cfg.FirstLayer && ws.FirstDone != file && layer >= 2 && layer <= 4:
			check = "first_layer"
		case time.Since(ws.LastCheck) >= time.Duration(cfg.IntervalS)*time.Second:
			check = "print"
		default:
			continue
		}
		e.watchOnce(ctx, check, file, cfg)
	}
}

func (e *Eye) setWatch(fn func(*watchState)) {
	e.watchMu.Lock()
	fn(&e.watch)
	e.watchMu.Unlock()
}

func (e *Eye) watchOnce(ctx context.Context, check, file string, cfg WatchConfig) {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	ev, err := e.Analyze(cctx, "watch", check, cfg.Providers, cfg.Policy, "")
	if err != nil {
		e.Log.Printf("watch: %s check failed: %v", check, err)
		e.setWatch(func(s *watchState) { s.LastCheck = time.Now(); s.LastError = err.Error() })
		return
	}
	v := ev.Verdict
	confident := v.Verdict == "fail" && v.Confidence >= cfg.MinConfidence
	var streak int
	e.setWatch(func(s *watchState) {
		s.LastCheck, s.LastResult, s.LastError = time.Now(), v.Verdict, ""
		if check == "first_layer" {
			s.FirstDone = file
		}
		if confident {
			s.Streak++
		} else {
			s.Streak = 0
		}
		streak = s.Streak
	})
	e.Log.Printf("watch: %s on %s: %s (%.2f) %s", check, file, v.Verdict, v.Confidence, v.Summary)

	if v.Verdict == "warn" || v.Verdict == "fail" {
		msg := fmt.Sprintf("%s: %s. %s", check, v.Verdict, clip(v.Summary, 160))
		if confident && cfg.PauseOnFail && streak >= cfg.FailStreak {
			if err := e.Pause(ctx); err != nil {
				msg += " PAUSE FAILED: " + err.Error()
			} else {
				ev.Action = "paused"
				e.record(&Event{ID: newID(), At: time.Now().UTC(), Check: check, By: "watch", Verdict: v, Action: "paused", Job: ev.Job, FrameURL: ev.FrameURL})
				e.setWatch(func(s *watchState) { s.PausedFor = file; s.Streak = 0 })
				msg = "PAUSED the print. " + msg
			}
		}
		if cfg.Notify {
			e.notify("k2eye", msg)
		}
	}
}

// notify shows a desktop notification (macOS: osascript, Linux: notify-send) or runs
// notify_cmd with the message as $1.
func (e *Eye) notify(title, msg string) {
	var cmd *exec.Cmd
	switch {
	case e.Cfg.Watch.NotifyCmd != "":
		cmd = exec.Command("/bin/sh", "-c", e.Cfg.Watch.NotifyCmd+` "$1"`, "notify", title+": "+msg)
	case runtime.GOOS == "darwin":
		cmd = exec.Command("osascript", "-e", "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv)\nend run", title, msg)
	default:
		cmd = exec.Command("notify-send", title, msg)
	}
	if err := cmd.Run(); err != nil {
		e.Log.Printf("notify: %v", err)
	}
}
