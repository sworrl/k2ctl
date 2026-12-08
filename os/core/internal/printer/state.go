// Package printer keeps the merged Klipper object status k2core subscribes to, and typed
// accessors over it. Values keep Klipper's own types (Creality's objects mix strings and
// numbers), so accessors convert loosely.
package printer

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
)

// Objects k2core subscribes to when Klipper has them.
var Objects = []string{
	"webhooks", "print_stats", "virtual_sdcard", "pause_resume", "idle_timeout",
	"extruder", "heater_bed", "heater_generic chamber_heater",
	"temperature_sensor chamber_temp", "temperature_fan chamber_fan",
	"box", "filament_rack", "motor_control",
	"filament_switch_sensor filament_sensor", "filament_switch_sensor filament_sensor_2",
	"toolhead", "gcode_move", "display_status", "exclude_object", "output_pin LED",
	"output_pin fan0", "output_pin fan1", "output_pin fan2",
	// feed watchdog: live_extruder_velocity, the strain gauge placeholder, the hotend fan
	// (a heater covariate) and fan RPMs (logged)
	"motion_report", "prtouch_v3", "heater_fan hotend_fan", "fan_feedback",
	"gcode_macro PRINTER_PARAM",
	"gcode_macro SDCARD_PRINT_FILE",
}

// HookObject is present in objects/list when the SDCARD_PRINT_FILE hook macro is installed.
const HookObject = "gcode_macro SDCARD_PRINT_FILE"

type State struct {
	mu   sync.RWMutex
	objs map[string]map[string]any
}

func New() *State { return &State{objs: map[string]map[string]any{}} }

// Reset clears everything (Klipper restarted).
func (s *State) Reset() {
	s.mu.Lock()
	s.objs = map[string]map[string]any{}
	s.mu.Unlock()
}

// Merge applies a status update {"obj": {"field": value}}. Nested dicts are replaced as a whole
// except one level down, matching how Klipper sends partial updates.
func (s *State) Merge(status map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, v := range status {
		fields, ok := v.(map[string]any)
		if !ok {
			continue
		}
		cur := s.objs[name]
		if cur == nil {
			cur = map[string]any{}
			s.objs[name] = cur
		}
		for k, fv := range fields {
			if sub, ok := fv.(map[string]any); ok {
				if old, ok := cur[k].(map[string]any); ok {
					merged := make(map[string]any, len(old)+len(sub))
					for a, b := range old {
						merged[a] = b
					}
					for a, b := range sub {
						merged[a] = b
					}
					cur[k] = merged
					continue
				}
			}
			cur[k] = fv
		}
	}
}

// MergeJSON is Merge for a raw JSON object.
func (s *State) MergeJSON(raw json.RawMessage) error {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	s.Merge(m)
	return nil
}

// Snapshot is a read-only copy of the status.
type Snapshot map[string]map[string]any

// Snapshot copies the current state (two levels deep, enough for readers).
func (s *State) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(Snapshot, len(s.objs))
	for k, v := range s.objs {
		c := make(map[string]any, len(v))
		for a, b := range v {
			c[a] = b
		}
		out[k] = c
	}
	return out
}

// Has reports whether an object has been seen.
func (sn Snapshot) Has(obj string) bool { _, ok := sn[obj]; return ok }

// Get returns a field or nil.
func (sn Snapshot) Get(obj, field string) any {
	if o, ok := sn[obj]; ok {
		return o[field]
	}
	return nil
}

func (sn Snapshot) Str(obj, field string) string { return AsString(sn.Get(obj, field)) }

func (sn Snapshot) Num(obj, field string) float64 {
	f, _ := AsFloat(sn.Get(obj, field))
	return f
}

// PrintState is print_stats.state: standby, printing, paused, complete, cancelled, error.
func (sn Snapshot) PrintState() string { return sn.Str("print_stats", "state") }

func (sn Snapshot) Filename() string { return sn.Str("print_stats", "filename") }

// KlippyState is webhooks.state: ready, startup, shutdown, error. "" before the first update.
func (sn Snapshot) KlippyState() string { return sn.Str("webhooks", "state") }

// Active reports a print that is running or paused.
func (sn Snapshot) Active() bool {
	st := sn.PrintState()
	return st == "printing" || st == "paused"
}

// Heaters lists the heater objects present with their targets.
func (sn Snapshot) Heaters() map[string]float64 {
	out := map[string]float64{}
	for _, h := range []string{"extruder", "heater_bed", "heater_generic chamber_heater"} {
		if sn.Has(h) {
			out[h] = sn.Num(h, "target")
		}
	}
	return out
}

// AnyHeaterOn reports a heater target above 0.
func (sn Snapshot) AnyHeaterOn() bool {
	for _, t := range sn.Heaters() {
		if t > 0 {
			return true
		}
	}
	return false
}

// FilamentDetected returns the toolhead runout sensor state and whether it is known.
func (sn Snapshot) FilamentDetected() (bool, bool) {
	v := sn.Get("filament_switch_sensor filament_sensor", "filament_detected")
	b, ok := v.(bool)
	return b, ok
}

// PowerLossPending reads print_stats.power_loss (Creality field). Any truthy value counts.
func (sn Snapshot) PowerLossPending() bool {
	v := sn.Get("print_stats", "power_loss")
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(t))
		return s != "" && s != "0" && s != "false" && s != "none"
	}
	return false
}

// AsString converts Klipper values to a string ("None" stays "None").
func AsString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case json.Number:
		return t.String()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// AsFloat converts numbers and numeric strings. "None", "" and others give ok=false.
func AsFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}
