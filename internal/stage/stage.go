// Package stage works out what the printer is doing right now, as one machine key, a group and
// a plain sentence ("Preheating nozzle 182/230 C", "Probing bed", "Printing layer 3/22, 14 %"),
// from everything k2ctl sees: Moonraker's objects, Klipper's own state, the start gcode's echoes,
// the file position against the first layer, and k2core's prep, CFS, unclog and fault status.
//
// It is computed once here so the tray, the dashboard and anything else read the same answer
// from /api/status (field "stage") instead of each guessing from the raw fields.
package stage

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/state"
)

// Groups, the coarse kinds an icon draws.
const (
	Offline    = "offline"    // the printer (Moonraker) does not answer
	Klipper    = "klipper"    // Moonraker answers, Klipper is starting, shut down or in error
	Idle       = "idle"       // nothing runs
	Busy       = "busy"       // a routine runs outside a print: CFS load/unload, heat and unclog, a macro
	Heating    = "heating"    // a heater is on outside a print (manual preheat, held hot)
	Cooling    = "cooling"    // waiting for the nozzle to cool
	Setup      = "setup"      // a print started and is still in its start gcode (or k2core prep)
	Printing   = "printing"   // on the layers
	Pausing    = "pausing"    // a pause was asked for, Klipper has not paused yet
	Paused     = "paused"     //
	Resuming   = "resuming"   // just resumed, moving back
	Cancelling = "cancelling" // a cancel was asked for, the print has not ended yet
	Cancelled  = "cancelled"
	Complete   = "complete"
	Error      = "error" // the print stopped with an error
	Fault      = "fault" // idle with an active (unacknowledged) fault
)

// Tracker remembers what a single status cannot show: when the current stage began, when a
// paused print went back to printing, and the pause/resume/cancel k2ctl itself sent.
type Tracker struct {
	mu        sync.Mutex
	key       string
	since     time.Time
	prevJob   string
	jobFile   string
	jobSince  time.Time
	resumedAt time.Time
	busySince time.Time            // idle_timeout has said Printing with no job since then
	asked     map[string]time.Time // pause, resume, cancel sent through k2ctl
}

func New() *Tracker { return &Tracker{asked: map[string]time.Time{}} }

// Asked records a print action k2ctl sent (pause, resume, cancel), so the stage can say
// "Pausing" or "Cancelling" until Klipper's state follows.
func (t *Tracker) Asked(action string) {
	t.mu.Lock()
	t.asked[action] = time.Now()
	t.mu.Unlock()
}

// Stage computes the stage for one status snapshot.
func (t *Tracker) Stage(st state.Status, now time.Time) state.Stage {
	t.mu.Lock()
	defer t.mu.Unlock()
	js := st.Job.State
	if js == "printing" && (t.prevJob != "printing" || st.Job.File != t.jobFile) && t.prevJob != "paused" {
		t.jobSince, t.jobFile = now, st.Job.File
	}
	if js == "printing" && t.prevJob == "paused" {
		t.resumedAt = now
		delete(t.asked, "resume")
	}
	if js == "paused" {
		delete(t.asked, "pause")
	}
	if js != "printing" && js != "paused" {
		// an action that never took effect does not hang on
		for k, at := range t.asked {
			if k != "cancel" || now.Sub(at) > 2*time.Minute {
				delete(t.asked, k)
			}
		}
	}
	if js != "" {
		t.prevJob = js
	}
	if js != "printing" && js != "paused" && st.Probe.IdleState == "Printing" {
		if t.busySince.IsZero() {
			t.busySince = now
		}
	} else {
		t.busySince = time.Time{}
	}
	in := input{st: st, now: now, jobSince: t.jobSince, resumedAt: t.resumedAt, asked: t.asked}
	if !t.busySince.IsZero() {
		in.busyFor = now.Sub(t.busySince)
	}
	s := compute(in)
	if s.Key != t.key {
		t.key, t.since = s.Key, now
	}
	s.Since = t.since
	return s
}

type input struct {
	st        state.Status
	now       time.Time
	jobSince  time.Time
	resumedAt time.Time
	busyFor   time.Duration // how long Klipper has been running something outside a job
	asked     map[string]time.Time
}

func (in input) recent(action string, d time.Duration) bool {
	at, ok := in.asked[action]
	return ok && in.now.Sub(at) < d
}

// hint is the start-gcode step from the gcode responses, when it belongs to this job and is
// recent enough to trust.
func (in input) hint(maxAge time.Duration) string {
	p := in.st.Probe
	if p.Hint == "" || in.now.Sub(p.HintAt) > maxAge {
		return ""
	}
	if !in.jobSince.IsZero() && p.HintAt.Before(in.jobSince.Add(-30*time.Second)) {
		return ""
	}
	return p.Hint
}

func deg(v float64) string { return fmt.Sprintf("%.0f", v) }

// heater words: "nozzle 182/230 C"
func hv(name string, t state.Temp) string {
	return fmt.Sprintf("%s %s/%s C", name, deg(t.Actual), deg(t.Target))
}

func frac(t state.Temp) float64 {
	if t.Target <= 0 {
		return -1
	}
	return math.Max(0, math.Min(1, t.Actual/t.Target))
}

func compute(in input) state.Stage {
	st := in.st
	p := st.Probe
	noz, bed := st.Temps["nozzle"], st.Temps["bed"]
	js := st.Job.State
	active := js == "printing" || js == "paused"
	s := state.Stage{Progress: -1, NozzleC: math.Round(noz.Actual*10) / 10}
	s.Faults = len(p.K2.Faults)
	if s.Faults > 0 {
		s.Fault = p.K2.Faults[0].Message
	}
	s.Hot = !active && noz.Actual >= 50
	s.Light = st.Light || (p.K2.Light != nil && *p.K2.Light > 0)
	if p.K2.LightS != nil {
		s.LightOffS = *p.K2.LightS
	}
	if u := p.K2.Unclog; u != nil && u.Op.Prompt != nil && u.Op.State == "running" {
		s.Prompt, s.PromptWait = u.Op.Prompt.Text, u.Op.Prompt.Waiting
	}
	set := func(group, key, src, text string) {
		s.Group, s.Key, s.Source, s.Text = group, key, src, text
	}

	// ---- reachability and Klipper
	switch {
	case st.UpdatedAt.IsZero():
		set(Offline, "connecting", "k2ctl", "Connecting to the printer")
		return s
	case !st.Sources["moonraker"] && p.Klippy != "" && p.Klippy != "ready":
		klipper(&s, p)
		return s
	case !st.Sources["moonraker"] && !st.Sources["cxws"]:
		set(Offline, "unreachable", "moonraker", "Printer not answering")
		s.Detail = "Moonraker on the printer does not answer"
		return s
	case !st.Sources["moonraker"]:
		set(Offline, "moonraker_down", "moonraker", "Moonraker not answering")
		s.Detail = "only the device socket answers; temperatures and job may be stale"
		return s
	case p.Klippy != "" && p.Klippy != "ready":
		klipper(&s, p)
		return s
	}

	// ---- k2core routines (they own the printer while they run)
	if u := p.K2.Unclog; u != nil && u.Op.State == "running" {
		unclog(&s, u, noz)
		return s
	}
	if pr := p.K2.Prep; pr.Running {
		prep(&s, pr)
		return s
	}
	if op := p.K2.CFSOp; op.Running {
		cfsOp(&s, op, noz)
		return s
	}

	// ---- the job
	pct := st.Job.Progress
	// Creality's virtual_sdcard counts layers from the file itself; the device socket's numbers
	// were seen at 0/10000 on a Moonraker-started job, so they only fill in when it has none
	layer, layers := p.SDLayer, p.SDLayers
	if layers <= 0 && st.Job.TotalLayers > 0 && st.Job.TotalLayers < 10000 {
		layer, layers = st.Job.Layer, st.Job.TotalLayers
	}
	where := ""
	if layers > 0 && layer > 0 {
		where = fmt.Sprintf("layer %d/%d, %.0f %%", layer, layers, pct)
	} else if pct > 0 {
		where = fmt.Sprintf("%.0f %%", pct)
	}
	switch js {
	case "printing":
		s.Progress = pct / 100
		switch {
		case in.recent("cancel", 2*time.Minute) || in.hint(time.Minute) == "cancelling":
			set(Cancelling, "cancelling", "k2ctl", "Cancelling the print")
			return s
		case in.recent("pause", time.Minute):
			set(Pausing, "pausing", "k2ctl", "Pausing")
			s.Detail = "parking the nozzle, then waits for Resume"
			return s
		case (!in.resumedAt.IsZero() && in.now.Sub(in.resumedAt) < 25*time.Second) || in.recent("resume", 25*time.Second):
			set(Resuming, "resuming", "klipper", "Resuming")
			if where != "" {
				s.Text += " at " + where
			}
			return s
		case inSetup(st):
			setup(&s, in)
			return s
		}
		set(Printing, "printing", "moonraker", "Printing")
		if where != "" {
			s.Text += " " + where
		}
		if layers > 0 && layer > 0 {
			s.Step, s.Steps = layer, layers
		}
		return s
	case "paused":
		s.Progress = pct / 100
		if in.recent("cancel", 2*time.Minute) {
			set(Cancelling, "cancelling", "k2ctl", "Cancelling the print")
			return s
		}
		set(Paused, "paused", "moonraker", "Paused")
		if where != "" {
			s.Text += " at " + where
		}
		switch {
		case strings.TrimSpace(p.PrintMessage) != "":
			s.Detail = strings.TrimSpace(p.PrintMessage)
		case s.Fault != "":
			s.Detail = s.Fault
		default:
			s.Detail = "waits for Resume"
		}
		return s
	case "complete":
		set(Complete, "complete", "moonraker", "Print complete")
		s.Progress = 1
		s.Detail = jobName(st.Job.File)
		return s
	case "cancelled":
		set(Cancelled, "cancelled", "moonraker", "Print cancelled")
		s.Detail = jobName(st.Job.File)
		return s
	case "error":
		set(Error, "error", "moonraker", "Print stopped with an error")
		s.Detail = strings.TrimSpace(p.PrintMessage)
		if s.Detail == "" {
			s.Detail = s.Fault
		}
		return s
	}

	// ---- no job: what else is going on
	h := in.hint(20 * time.Second)
	switch {
	case h == "cooling_wait":
		set(Cooling, "cooling_wait", "gcode", "Waiting for the nozzle to cool, "+deg(noz.Actual)+" C")
		return s
	case p.IdleState == "Printing" && (in.busyFor >= 4*time.Second || macroWords[in.hint(time.Minute)] != ""):
		// a macro runs (load or unload from the screen, homing, a calibration); a light fade's
		// short SET_PIN burst does not count
		macro(&s, in.hint(2*time.Minute), noz)
		return s
	case boxBusy(p.BoxModes):
		set(Busy, "cfs_preload", "klipper", "CFS feeding filament")
		return s
	}
	nh := noz.Target > 0 && noz.Actual < noz.Target-3
	bh := bed.Target > 0 && bed.Actual < bed.Target-2
	switch {
	case nh && bh:
		set(Heating, "heating", "temps", "Heating "+hv("bed", bed)+", "+hv("nozzle", noz))
		s.Progress = math.Min(frac(noz), frac(bed))
		return s
	case nh:
		set(Heating, "heating_nozzle", "temps", "Heating "+hv("nozzle", noz))
		s.Progress = frac(noz)
		return s
	case bh:
		set(Heating, "heating_bed", "temps", "Heating "+hv("bed", bed))
		s.Progress = frac(bed)
		return s
	case noz.Target > 0 && noz.Actual > noz.Target+5:
		set(Cooling, "cooling_nozzle", "temps", "Nozzle cooling to "+deg(noz.Target)+" C, now "+deg(noz.Actual)+" C")
		return s
	case noz.Target > 0 || bed.Target > 0:
		parts := []string{}
		if noz.Target > 0 {
			parts = append(parts, "nozzle "+deg(noz.Target)+" C")
		}
		if bed.Target > 0 {
			parts = append(parts, "bed "+deg(bed.Target)+" C")
		}
		set(Heating, "holding", "temps", "Heaters on: "+strings.Join(parts, ", "))
		s.Progress = 1
		return s
	case s.Faults > 0:
		set(Fault, "fault", "k2core", "Fault: "+s.Fault)
		if s.Faults > 1 {
			s.Detail = fmt.Sprintf("%d active faults", s.Faults)
		}
		return s
	case s.Hot:
		set(Idle, "idle_hot", "temps", "Idle, nozzle hot "+deg(noz.Actual)+" C")
		return s
	}
	set(Idle, "idle", "moonraker", "Idle")
	if s.Light {
		s.Detail = "chamber light on"
	}
	return s
}

func jobName(f string) string {
	f = f[strings.LastIndex(f, "/")+1:]
	return strings.TrimSuffix(f, ".gcode")
}

func klipper(s *state.Stage, p state.Probe) {
	s.Group, s.Source = Klipper, "klipper"
	msg := strings.TrimSpace(strings.SplitN(p.KlippyMsg, "\n", 2)[0])
	switch p.Klippy {
	case "startup":
		s.Key, s.Text = "klipper_startup", "Klipper is starting"
	case "shutdown":
		s.Key, s.Text = "klipper_shutdown", "Klipper shut down"
	case "error":
		s.Key, s.Text = "klipper_error", "Klipper error"
	default:
		s.Key, s.Text = "klipper_disconnected", "Klipper is not running"
	}
	s.Detail = msg
}

// ---- the start gcode -------------------------------------------------------------------------

// inSetup: the job runs but has not reached its first layer. The file position against the
// first layer marker decides when both are known; else the layer counters (0 before the first
// layer change).
func inSetup(st state.Status) bool {
	p := st.Probe
	if p.FirstLayer > 0 && p.FilePos > 0 {
		return p.FilePos < p.FirstLayer
	}
	if p.SDLayers > 0 {
		return p.SDLayer <= 0
	}
	if st.Job.TotalLayers > 0 && st.Job.TotalLayers < 10000 {
		return st.Job.Layer <= 0
	}
	return false
}

// atChute: the toolhead over the purge chute at the back (about X 115, Y 291: past the bed's
// Y limit, which BOX_GO_TO_EXTRUDE_POS lifts with SET_LIMITS).
func atChute(p state.Probe) bool {
	return p.HavePos && p.Pos[1] > 270
}

var setupWords = map[string]string{
	"homing":         "Homing",
	"z_calibration":  "Calibrating Z",
	"nozzle_clean":   "Cleaning the nozzle",
	"nozzle_wipe":    "Wiping the nozzle",
	"purge":          "Purging at the chute",
	"bed_mesh":       "Probing bed",
	"material_check": "Checking the material",
	"cfs_change":     "Loading filament",
}

func setup(s *state.Stage, in input) {
	st := in.st
	p := st.Probe
	noz, bed := st.Temps["nozzle"], st.Temps["bed"]
	s.Group, s.Setup = Setup, true
	nh := noz.Target > 0 && noz.Actual < noz.Target-2.5
	bh := bed.Target > 0 && bed.Actual < bed.Target-2
	nc := noz.Target > 0 && noz.Actual > noz.Target+5
	heat := ""
	switch {
	case nh && bh:
		heat = "heating " + hv("bed", bed) + ", " + hv("nozzle", noz)
	case nh:
		heat = "heating " + hv("nozzle", noz)
	case bh:
		heat = "heating " + hv("bed", bed)
	case nc:
		heat = "nozzle cooling to " + deg(noz.Target) + " C, now " + deg(noz.Actual) + " C"
	}
	h := in.hint(2 * time.Minute)
	set := func(key, src, text string) { s.Key, s.Source, s.Text = key, src, text }
	// a step that moves the head wins over a heater that is still coming up (the temperatures
	// go in the detail line); a purge hint ends when the head leaves the chute
	moving := h == "homing" || h == "z_calibration" || h == "nozzle_clean" || h == "nozzle_wipe" || h == "cfs_change" ||
		(h == "purge" && (!p.HavePos || atChute(p)))
	switch {
	case p.BedMeshing || h == "bed_mesh":
		set("probing_bed", "klipper", "Probing bed")
		if h == "bed_mesh" {
			s.Source = "gcode"
		}
		s.Detail = heat
		return
	case moving:
		set(h, "gcode", setupWords[h])
		s.Detail = heat
		if nh {
			s.Progress = frac(noz)
		}
		return
	}
	switch {
	case nh && bh:
		set("preheating", "temps", "Preheating "+hv("bed", bed)+", "+hv("nozzle", noz))
		s.Progress = math.Min(frac(noz), frac(bed))
	case bh:
		set("preheating_bed", "temps", "Preheating "+hv("bed", bed))
		s.Progress = frac(bed)
	case nh:
		set("preheating_nozzle", "temps", "Preheating "+hv("nozzle", noz))
		s.Progress = frac(noz)
	case nc:
		set("cooling_nozzle", "temps", "Cooling the nozzle to "+deg(noz.Target)+" C, now "+deg(noz.Actual)+" C")
	case h == "material_check":
		set("material_check", "gcode", setupWords[h])
	case !strings.Contains(p.HomedAxes, "x") || !strings.Contains(p.HomedAxes, "y") || !strings.Contains(p.HomedAxes, "z"):
		set("homing", "klipper", "Homing")
	case atChute(p):
		set("purge", "motion", "Purging at the chute")
	case p.HavePos && p.Pos[1] < 2 && p.FilePos > p.GcodeStart:
		set("prime", "motion", "Priming the nozzle (purge line)")
	default:
		set("preparing", "file", "Preparing to print")
		if m := strings.TrimSpace(p.DisplayMsg); m != "" {
			s.Detail = m
		}
	}
}

// ---- k2core ----------------------------------------------------------------------------------

var prepWords = map[string]string{
	"checking":         "checking the file",
	"validate":         "checking the file",
	"material_check":   "checking the material",
	"power_loss_clear": "clearing the power-loss record",
	"cfs_enable":       "setting up the CFS",
	"cfs_map":          "mapping CFS slots",
	"conflict_check":   "checking the slots",
	"light":            "turning the light on",
	"reset":            "resetting speed and flow",
	"home_xy":          "homing X and Y",
	"platform_check":   "checking the bed plate",
	"heat":             "heating",
	"home_z":           "homing Z",
	"nozzle_clean":     "cleaning the nozzle",
	"wait_temp":        "waiting for temperatures",
	"home_z_accurate":  "calibrating Z",
	"bed_mesh":         "probing bed",
	"pressure_advance": "setting pressure advance",
	"prepared":         "finishing",
	"start":            "starting the file",
	"starting":         "starting the file",
}

func prep(s *state.Stage, pr state.K2Prep) {
	s.Group, s.Key, s.Source, s.Setup = Setup, "prep", "k2core", true
	cur := pr.Stage
	for i, st := range pr.Steps {
		if st.State == "running" {
			cur = st.Name
			s.Step = i + 1
		}
	}
	s.Steps = len(pr.Steps)
	if s.Step == 0 {
		for i, st := range pr.Steps {
			if st.State == "done" || st.State == "skipped" {
				s.Step = i + 1
			}
		}
	}
	w := prepWords[cur]
	if w == "" {
		w = strings.ReplaceAll(cur, "_", " ")
	}
	s.Text = "Preparing print: " + w
	if s.Steps > 0 && s.Step > 0 {
		s.Text += fmt.Sprintf(" (%d/%d)", s.Step, s.Steps)
		s.Progress = float64(s.Step-1) / float64(s.Steps)
	}
	s.Detail = jobName(pr.Filename)
}

var cfsWords = map[string]string{
	"BOX_LOAD_MATERIAL_HEATING":          "heating",
	"BOX_LOAD_MATERIAL_CUT_MATERIAL":     "cutting the old filament",
	"BOX_LOAD_MATERIAL_RETRUDE_MATERIAL": "pulling the old filament back",
	"BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL": "feeding",
	"BOX_LOAD_MATERIAL_MATERIAL_FLUSH":   "purging",
	"BOX_LOAD_MATERIAL_END":              "finishing",
	"BOX_QUIT_MATERIAL":                  "cutting and pulling back",
	"LOAD_MATERIAL":                      "heating and purging",
	"QUIT_MATERIAL":                      "heating, cutting and backing out",
}

func cfsOp(s *state.Stage, op state.K2CFSOp, noz state.Temp) {
	s.Group, s.Source = Busy, "k2core"
	verb := "Loading filament"
	s.Key = "cfs_load"
	switch op.Action {
	case "unload":
		verb, s.Key = "Unloading filament", "cfs_unload"
	case "dry":
		verb, s.Key = "Drying filament", "cfs_dry"
	}
	slot := op.Slot
	if slot == "rack" || slot == "EXT" || slot == "0" {
		slot = "from the spool holder"
	}
	s.Text = verb
	if slot != "" {
		s.Text += " " + slot
	}
	step := op.Step
	for i, n := range op.Steps {
		if n == op.Step || strings.HasPrefix(op.Step, n+" ") {
			s.Step = i + 1
		}
	}
	s.Steps = len(op.Steps)
	w := cfsWords[strings.Fields(step + " x")[0]]
	if w == "" && step != "" {
		w = strings.ToLower(strings.ReplaceAll(strings.Fields(step)[0], "_", " "))
	}
	if w != "" {
		s.Text += ": " + w
	}
	if s.Steps > 1 && s.Step > 0 {
		s.Text += fmt.Sprintf(" (%d/%d)", s.Step, s.Steps)
		s.Progress = float64(s.Step-1) / float64(s.Steps)
	}
	if noz.Target > 0 && noz.Actual < noz.Target-3 {
		s.Detail = "heating " + hv("nozzle", noz)
	}
}

var unclogWords = map[string]string{
	"pull_out":  "Pull out",
	"purge":     "Purge",
	"cold_pull": "Cold pull",
	"cut":       "Cut",
	"cool_down": "Cool down",
}

func unclog(s *state.Stage, u *state.K2Unclog, noz state.Temp) {
	op := u.Op
	s.Group, s.Source = Busy, "k2core"
	switch op.Kind {
	case "routine":
		s.Key = "unclog_" + op.Name
		n := unclogWords[op.Name]
		if n == "" {
			n = strings.ReplaceAll(op.Name, "_", " ")
		}
		s.Text = "Heat & unclog: " + n
	case "jog":
		s.Key = "unclog_jog"
		if op.Name == "retract" {
			s.Text = "Retracting filament"
		} else {
			s.Text = "Extruding filament"
		}
	case "move":
		s.Key = "unclog_move"
		if op.Name == "access" {
			s.Text = "Moving to the access position"
		} else {
			s.Text = "Moving to the purge chute"
		}
	case "home":
		s.Key, s.Text = "unclog_home", "Homing"
	case "heat":
		s.Key, s.Text = "unclog_heat", "Heating for unclog "+hv("nozzle", noz)
	default:
		s.Key, s.Text = "unclog", "Heat & unclog"
	}
	if op.Step != "" && op.Kind == "routine" {
		s.Text += ": " + strings.ReplaceAll(op.Step, "_", " ")
	}
	for i, n := range op.Steps {
		if n == op.Step {
			s.Step = i + 1
		}
	}
	s.Steps = len(op.Steps)
	if op.Progress > 0 {
		s.Progress = math.Min(1, op.Progress)
	}
	s.Detail = op.Detail
	if op.Prompt != nil && op.Prompt.Waiting {
		s.Key = "unclog_prompt"
		s.Detail = "Waiting for you: " + op.Prompt.Text
	} else if op.Prompt != nil && op.Prompt.Text != "" {
		s.Detail = op.Prompt.Text
	}
	if s.Detail == "" && noz.Target > 0 {
		s.Detail = hv("nozzle", noz)
	}
}

var macroWords = map[string]string{
	"homing":        "Homing",
	"z_calibration": "Calibrating Z",
	"nozzle_clean":  "Cleaning the nozzle",
	"nozzle_wipe":   "Wiping the nozzle",
	"purge":         "Purging at the chute",
	"bed_mesh":      "Probing bed",
	"cfs_change":    "Changing filament",
}

func macro(s *state.Stage, h string, noz state.Temp) {
	s.Group, s.Source = Busy, "klipper"
	if w := macroWords[h]; w != "" {
		s.Key, s.Text, s.Source = "macro_"+h, w, "gcode"
	} else {
		s.Key, s.Text = "macro", "Busy: running a command"
	}
	if noz.Target > 0 && noz.Actual < noz.Target-3 {
		s.Detail = "heating " + hv("nozzle", noz)
		s.Progress = frac(noz)
	}
}

// boxBusy: a CFS unit reports PRELOADING (1) or WRAPPERING (3) outside a print
// (klipper-extras.md, box modes).
func boxBusy(modes []string) bool {
	for _, m := range modes {
		if m == "1" || m == "3" {
			return true
		}
	}
	return false
}
