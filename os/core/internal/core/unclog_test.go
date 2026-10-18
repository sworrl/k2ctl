package core

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// simHeater makes the fake Moonraker follow M104 targets at once.
func simHeater(h *harness) {
	h.fm.mu.Lock()
	h.fm.onScript = func(g string) {
		if strings.HasPrefix(g, "M104 S") {
			t, _ := strconv.ParseFloat(strings.TrimPrefix(g, "M104 S"), 64)
			temp := t
			if t == 0 {
				temp = 25
			}
			fields := map[string]any{"target": t, "temperature": temp}
			h.svc.st.Merge(map[string]any{"extruder": fields})
			h.fm.setStatus("extruder", fields)
		}
	}
	h.fm.mu.Unlock()
}

func setObj(h *harness, obj string, fields map[string]any) {
	h.svc.st.Merge(map[string]any{obj: fields})
	h.fm.setStatus(obj, fields)
}

func errCode(r map[string]any) (float64, string) {
	e, _ := r["error"].(map[string]any)
	if e == nil {
		return 0, ""
	}
	c, _ := e["code"].(float64)
	return c, fmt.Sprint(e["message"])
}

func waitUnclogIdle(h *harness) {
	h.waitFor("unclog finished", func() bool { return !h.svc.unclog.Busy() })
}

// Jogs are refused below min_extrude_temp with a clear error, and run once hot.
func TestUnclogColdRefusal(t *testing.T) {
	h := newHarness(t, nil)
	r := h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "extrude", "mm": 10, "speed": 3})
	if c, msg := errCode(r); c != 409 || !strings.Contains(msg, "heat to 170 C first") {
		t.Fatalf("cold jog: %v", r)
	}
	setObj(h, "extruder", map[string]any{"temperature": 169.4})
	if c, _ := errCode(h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "extrude", "mm": 10})); c != 409 {
		t.Fatal("169 C must be refused")
	}
	setObj(h, "extruder", map[string]any{"temperature": 171.0, "target": 210.0})
	res := result(t, h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "retract", "mm": 25, "speed": 3}))
	if res["started"] != true || res["segments"] != 2.0 {
		t.Fatalf("hot jog: %v", res)
	}
	waitUnclogIdle(h)
	var segs []string
	for _, s := range h.fm.scriptList() {
		if strings.HasPrefix(s, "G1 E") {
			segs = append(segs, s)
		}
	}
	if strings.Join(segs, "|") != "G1 E-15.000 F180\nM400|G1 E-10.000 F180\nM400" {
		t.Fatalf("segments %q", segs)
	}
	// Bad arguments.
	for _, a := range []map[string]any{{"action": "extrude", "mm": 0.5}, {"action": "extrude", "mm": 151}, {"action": "extrude", "mm": 5, "speed": 9}, {"action": "spin", "mm": 5}} {
		if c, _ := errCode(h.fm.callAgent("k2core_unclog_jog", a)); c != 400 {
			t.Errorf("%v: want 400", a)
		}
	}
}

// Nothing while printing; while paused only heat, jogs and the purge chute.
func TestUnclogPrintingAndPausedGuards(t *testing.T) {
	h := newHarness(t, nil)
	simHeater(h)
	setObj(h, "toolhead", map[string]any{"homed_axes": "xyz"})
	setObj(h, "extruder", map[string]any{"temperature": 220.0, "target": 220.0})
	setObj(h, "print_stats", map[string]any{"state": "printing", "filename": "x.gcode"})
	for m, a := range map[string]map[string]any{
		"k2core_unclog_heat":    {"temp_c": 200},
		"k2core_unclog_jog":     {"action": "extrude", "mm": 5},
		"k2core_unclog_move":    {"to": "purge"},
		"k2core_unclog_home":    {},
		"k2core_unclog_routine": {"name": "cool_down"},
	} {
		if c, msg := errCode(h.fm.callAgent(m, a)); c != 409 || !strings.Contains(msg, "printing") {
			t.Errorf("%s while printing: %v %s", m, c, msg)
		}
	}
	if c, _ := errCode(h.fm.callAgent("k2core_unclog_heat", map[string]any{"temp_c": 0})); c != 409 {
		t.Error("off mid-print must be refused")
	}
	if st := h.svc.Status()["unclog"].(map[string]any); st["allowed"] != "none" {
		t.Errorf("allowed %v", st["allowed"])
	}

	setObj(h, "print_stats", map[string]any{"state": "paused"})
	h.waitFor("paused", func() bool { return h.svc.st.Snapshot().PrintState() == "paused" })
	res := result(t, h.fm.callAgent("k2core_unclog_heat", map[string]any{"material": "PETG"}))
	if res["target_c"] != 240.0 {
		t.Fatalf("heat while paused: %v", res)
	}
	result(t, h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "extrude", "mm": 5}))
	waitUnclogIdle(h)
	result(t, h.fm.callAgent("k2core_unclog_move", map[string]any{"to": "purge"}))
	waitUnclogIdle(h)
	for m, a := range map[string]map[string]any{
		"k2core_unclog_move":    {"to": "access"},
		"k2core_unclog_home":    {},
		"k2core_unclog_routine": {"name": "pull_out", "material": "PLA"},
	} {
		if c, msg := errCode(h.fm.callAgent(m, a)); c != 409 || !strings.Contains(msg, "paused") {
			t.Errorf("%s while paused: %v %s", m, c, msg)
		}
	}
	if !strings.Contains(strings.Join(h.fm.scriptList(), "|"), "BOX_GO_TO_EXTRUDE_POS") {
		t.Fatal("purge chute move not sent")
	}
	if st := h.svc.Status()["unclog"].(map[string]any); st["allowed"] != "heat_jog" {
		t.Errorf("allowed %v", st["allowed"])
	}

	// Idle again: positions need homing, the heat clamp applies, home works.
	setObj(h, "print_stats", map[string]any{"state": "standby"})
	setObj(h, "toolhead", map[string]any{"homed_axes": ""})
	if c, msg := errCode(h.fm.callAgent("k2core_unclog_move", map[string]any{"to": "access"})); c != 409 || !strings.Contains(msg, "not homed") {
		t.Fatalf("access unhomed: %v %s", c, msg)
	}
	result(t, h.fm.callAgent("k2core_unclog_home", map[string]any{}))
	waitUnclogIdle(h)
	setObj(h, "toolhead", map[string]any{"homed_axes": "xyz", "position": []any{10.0, 10.0, 20.0, 0.0}})
	result(t, h.fm.callAgent("k2core_unclog_move", map[string]any{"to": "access"}))
	waitUnclogIdle(h)
	all := strings.Join(h.fm.scriptList(), "|")
	if !strings.Contains(all, "|G28|") || !strings.Contains(all, "G1 Z100.0 F600\nG1 X130.0 Y10.0 F6000") {
		t.Fatalf("home/access: %s", all)
	}
	res = result(t, h.fm.callAgent("k2core_unclog_heat", map[string]any{"temp_c": 500}))
	if res["target_c"] != 350.0 || res["clamped"] != true {
		t.Fatalf("clamp: %v", res)
	}
	// A print start is refused while an unclog operation runs.
	setObj(h, "extruder", map[string]any{"temperature": 25.0, "target": 0.0})
	result(t, h.fm.callAgent("k2core_unclog_routine", map[string]any{"name": "cut"}))
	h.waitFor("cut prompt", func() bool { return h.svc.unclog.Status().Prompt != nil })
	if c, msg := errCode(h.fm.callAgent("k2core_print_start", map[string]any{"filename": "two.gcode"})); c != 409 || !strings.Contains(msg, "unclog") {
		t.Fatalf("print start during unclog: %v %s", c, msg)
	}
	result(t, h.fm.callAgent("k2core_unclog_answer", map[string]any{"answer": "cancel"}))
	waitUnclogIdle(h)
	if st := h.svc.unclog.Status(); st.State != "cancelled" {
		t.Fatal(st.State)
	}
}

// The unclog watchdog turns the nozzle off after unclog.idle_off_min with no command.
func TestUnclogWatchdog(t *testing.T) {
	h := newHarness(t, nil)
	simHeater(h)
	result(t, h.fm.callAgent("k2core_unclog_heat", map[string]any{"temp_c": 230}))
	h.waitFor("timer", func() bool {
		s, _ := h.svc.Status()["unclog"].(map[string]any)["idle_off_s"].(int64)
		return s > 890 && s <= 900
	})
	h.advance(14 * time.Minute)
	time.Sleep(1200 * time.Millisecond)
	for _, s := range h.fm.scriptList() {
		if s == "M104 S0" {
			t.Fatal("off too early")
		}
	}
	h.advance(time.Minute + time.Second)
	h.waitFor("heater off", func() bool {
		s := h.fm.scriptList()
		return len(s) > 0 && s[len(s)-1] == "M104 S0"
	})
	if st := h.svc.Status()["unclog"].(map[string]any); st["idle_off_s"] != nil {
		t.Fatalf("disarmed after firing: %v", st["idle_off_s"])
	}
}

// A routine start asks for sound.unclog_tune in the background; "" plays nothing; plain heat
// and jogs never play it.
func TestUnclogTune(t *testing.T) {
	h := newHarness(t, nil)
	simHeater(h)
	var mu sync.Mutex
	var played []string
	h.svc.mu.Lock()
	h.svc.tuneHook = func(tune string) {
		mu.Lock()
		played = append(played, tune)
		mu.Unlock()
	}
	h.svc.mu.Unlock()
	get := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, played...) }

	result(t, h.fm.callAgent("k2core_unclog_heat", map[string]any{"temp_c": 200}))
	result(t, h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "extrude", "mm": 2}))
	waitUnclogIdle(h)
	time.Sleep(50 * time.Millisecond)
	if len(get()) != 0 {
		t.Fatalf("heat/jog played %v", get())
	}
	result(t, h.fm.callAgent("k2core_unclog_routine", map[string]any{"name": "cool_down"}))
	h.waitFor("tune requested", func() bool { return len(get()) == 1 })
	if get()[0] != "taps" {
		t.Fatalf("tune %v", get())
	}
	waitUnclogIdle(h)

	result(t, h.fm.callAgent("k2core_sound", map[string]any{"unclog_tune": ""}))
	result(t, h.fm.callAgent("k2core_unclog_routine", map[string]any{"name": "cool_down"}))
	waitUnclogIdle(h)
	time.Sleep(50 * time.Millisecond)
	if len(get()) != 1 {
		t.Fatalf("empty unclog_tune played %v", get())
	}
	// cool down left the fan off
	all := h.fm.scriptList()
	if all[len(all)-1] != "SET_PIN PIN=fan0 VALUE=0" {
		t.Fatalf("last %q", all[len(all)-1])
	}
}

func TestUnclogDefaults(t *testing.T) {
	d := config.Default()
	if d.Sound.UnclogTune != "taps" || d.Unclog.IdleOffMin != 15 || d.Unclog.MinExtrudeC != 170 || len(d.Unclog.Materials) != 6 {
		t.Fatalf("%+v %+v", d.Sound, d.Unclog)
	}
	tpu, ok := d.Unclog.Material("tpu")
	if !ok || tpu.HotC != 230 || tpu.PullC != 0 {
		t.Fatal(tpu)
	}
}

// Unlock head: needs confirm, refused while printing or paused, sends M84, marks the axes
// unhomed at once and warns when the nozzle is hot.
func TestUnclogUnlock(t *testing.T) {
	h := newHarness(t, nil)
	setObj(h, "toolhead", map[string]any{"homed_axes": "xyz"})
	setObj(h, "extruder", map[string]any{"temperature": 212.0, "target": 0.0})
	if c, msg := errCode(h.fm.callAgent("k2core_unclog_unlock", map[string]any{})); c != 400 || !strings.Contains(msg, "confirm") {
		t.Fatalf("no confirm: %v %s", c, msg)
	}
	for _, st := range []string{"printing", "paused"} {
		setObj(h, "print_stats", map[string]any{"state": st, "filename": "x.gcode"})
		if c, msg := errCode(h.fm.callAgent("k2core_unclog_unlock", map[string]any{"confirm": true})); c != 409 || !strings.Contains(msg, st) {
			t.Fatalf("%s: %v %s", st, c, msg)
		}
	}
	for _, g := range h.fm.scriptList() {
		if g == "M84" {
			t.Fatal("M84 sent while a print ran")
		}
	}
	setObj(h, "print_stats", map[string]any{"state": "cancelled"})
	res := result(t, h.fm.callAgent("k2core_unclog_unlock", map[string]any{"confirm": true}))
	if res["ok"] != true || res["homed"] != false || !strings.Contains(fmt.Sprint(res["warning"]), "212 C") {
		t.Fatalf("hot unlock: %v", res)
	}
	all := h.fm.scriptList()
	if all[len(all)-1] != "M84" {
		t.Fatalf("last %q", all[len(all)-1])
	}
	if st := h.svc.Status()["unclog"].(map[string]any); st["homed"] != false {
		t.Fatalf("still homed: %v", st["homed"])
	}
	setObj(h, "extruder", map[string]any{"temperature": 31.0})
	res = result(t, h.fm.callAgent("k2core_unclog_unlock", map[string]any{"confirm": true}))
	if _, warned := res["warning"]; warned {
		t.Fatalf("cold unlock warned: %v", res)
	}
}

// syncBuf is a log sink the test can read while the service writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Every k2core_unclog_* call is logged with its arguments and its result or error.
func TestUnclogCallLog(t *testing.T) {
	h := newHarness(t, nil)
	simHeater(h)
	var buf syncBuf
	h.svc.log.SetOutput(&buf)
	result(t, h.fm.callAgent("k2core_unclog_heat", map[string]any{"material": "TPU"}))
	setObj(h, "extruder", map[string]any{"temperature": 30.0})
	h.fm.callAgent("k2core_unclog_jog", map[string]any{"action": "retract", "mm": 10, "speed": 2})
	h.fm.callAgent("k2core_unclog_stop", nil)
	out := buf.String()
	for _, want := range []string{
		`unclog call k2core_unclog_heat {"material":"TPU"} -> {"clamped":false,"ok":true,"target_c":230}`,
		`unclog call k2core_unclog_jog {"action":"retract","mm":10,"speed":2} -> error: 409: nozzle is 30 C`,
		`unclog call k2core_unclog_stop {} -> {"stopping":false}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
}

// Pull out on the service: the sensor never clears, the run fails as slipping and the status
// offers Unlock head and the hand guide.
func TestUnclogPullOutSlippingStatus(t *testing.T) {
	h := newHarness(t, nil)
	simHeater(h)
	setObj(h, "filament_switch_sensor filament_sensor", map[string]any{"filament_detected": true})
	result(t, h.fm.callAgent("k2core_unclog_routine", map[string]any{"name": "pull_out", "material": "TPU"}))
	waitUnclogIdle(h)
	op := h.svc.unclog.Status()
	if op.State != "failed" || !op.Slipping || len(op.Offer) != 2 {
		t.Fatalf("%+v", op)
	}
	st := h.svc.Status()["unclog"].(map[string]any)
	if st["slip_mm"] != 60.0 || st["unlock_warn_c"] != 50.0 {
		t.Fatalf("status %v %v", st["slip_mm"], st["unlock_warn_c"])
	}
}

// A request for a method k2core does not have is answered with -32601 instead of never: a
// newer screen calling an older k2core must hear back.
func TestUnknownMethodAnswered(t *testing.T) {
	h := newHarness(t, nil)
	if c, msg := errCode(h.fm.callAgent("k2core_unclog_no_such_thing", map[string]any{})); c != -32601 || !strings.Contains(msg, "k2core_unclog_no_such_thing") {
		t.Fatalf("%v %s", c, msg)
	}
}
