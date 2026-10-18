// Package cfs turns the Klipper "box" and "filament_rack" status (klipper-extras.md section 6
// and 10) into a typed view, and handles tool and slot names.
//
// Tool Tn maps to logical slot T{n/4+1}{A,B,C,D}[n%4]. The box "map" then maps a logical slot
// to a physical one.
package cfs

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

const letters = "ABCD"

var (
	reSlot = regexp.MustCompile(`^T([1-4])([A-D])$`)
	reTool = regexp.MustCompile(`^T(\d{1,2})$`)
	reCode = regexp.MustCompile(`^\d{6}$`)
	reHex  = regexp.MustCompile(`^#?([0-9a-fA-F]{6})$`)
)

// ToolSlot returns the logical slot name for tool n (0..15).
func ToolSlot(n int) (string, error) {
	if n < 0 || n > 15 {
		return "", fmt.Errorf("tool T%d is outside T0..T15", n)
	}
	return fmt.Sprintf("T%d%c", n/4+1, letters[n%4]), nil
}

// ParseSlot splits "T1C" into unit 1 and letter 'C'.
func ParseSlot(s string) (int, byte, bool) {
	m := reSlot.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil {
		return 0, 0, false
	}
	return int(m[1][0] - '0'), m[2][0], true
}

// SlotMask is the bit for a slot letter (A=1, B=2, C=4, D=8).
func SlotMask(letter byte) int {
	i := strings.IndexByte(letters, letter)
	if i < 0 {
		return 0
	}
	return 1 << i
}

// NormalizeMap turns {"T0":"T1C", "T1B":"t1a"} into logical to physical {"T1A":"T1C","T1B":"T1A"}.
func NormalizeMap(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range in {
		key := strings.ToUpper(strings.TrimSpace(k))
		if m := reTool.FindStringSubmatch(key); m != nil {
			var n int
			fmt.Sscan(m[1], &n)
			s, err := ToolSlot(n)
			if err != nil {
				return nil, err
			}
			key = s
		}
		if _, _, ok := ParseSlot(key); !ok {
			return nil, fmt.Errorf("bad tool %q", k)
		}
		val := strings.ToUpper(strings.TrimSpace(v))
		if _, _, ok := ParseSlot(val); !ok {
			return nil, fmt.Errorf("bad slot %q for %s", v, k)
		}
		if prev, dup := out[key]; dup && prev != val {
			return nil, fmt.Errorf("tool %s mapped twice", key)
		}
		out[key] = val
	}
	return out, nil
}

// MaterialCode validates a 6-digit box material code.
func MaterialCode(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, reCode.MatchString(s)
}

// Creality's "Generic <type>" entries in material_database.json, as box codes ("0" + the
// database id). The external spool holder only takes a code (FILAMENT_RACK_MODIFY
// MATERIAL_TYPE=), so a spool without a Creality id is set as the generic of its type: that
// gives the printer the right loading temperature and type checks without pretending it is
// a Creality spool. Read from the K2's database on 2026-10-17.
var genericCodes = map[string]string{
	"PLA": "000001", "PLA-SILK": "000002", "SILK": "000002", "PETG": "000003", "ABS": "000004",
	"TPU": "000005", "PLA-CF": "000006", "ASA": "000007", "PA": "000008", "NYLON": "000008",
	"BVOH": "000010", "PVA": "000011", "PET-CF": "000013", "PETG-CF": "000014",
	"PAHT-CF": "000016", "PA-CF": "000016", "PP": "000019", "PET": "000020", "PETG-GF": "000027",
	"PLA-HT-GF": "000040", "ABS-GF": "000041", "ABS-CF": "000042", "PET-GF15": "000043",
	"PET-GF": "000043", "PC-CF": "000044", "PC": "000044", "ABS-FR": "000045",
}

// GenericName is the type name behind a generic box code ("000005" -> "TPU"), "" for others.
func GenericName(code string) string {
	best := ""
	for k, c := range genericCodes {
		if c == code && (best == "" || len(k) < len(best)) {
			best = k // the shortest alias is the plain type name (PA before NYLON)
		}
	}
	return best
}

// GenericCode is the box code of Creality's generic entry for a material type name
// ("TPU" -> 000005; "TPU 95A", "PLA+" and "PETG-CF" resolve by their family), or "" when
// the type is not in the database.
func GenericCode(typeName string) string {
	t := strings.ToUpper(strings.TrimSpace(typeName))
	t = strings.ReplaceAll(strings.ReplaceAll(t, "_", "-"), " ", "-")
	if c, ok := genericCodes[t]; ok {
		return c
	}
	// longest key that the name starts with or contains as a word: "PETG-CF-BLACK" -> PETG-CF,
	// "HYPER-PLA" -> PLA, "TPU-95A" -> TPU
	best, bestLen := "", 0
	for k, c := range genericCodes {
		if len(k) <= bestLen {
			continue
		}
		if strings.HasPrefix(t, k) || strings.Contains(t, "-"+k) || strings.HasSuffix(t, k) {
			// a plain "PLA" must not claim "PLA-CF" names: those matched their own key above
			best, bestLen = c, len(k)
		}
	}
	return best
}

// BoxColor turns "#1b04ae" or "1b04ae" into the box form "01b04ae".
func BoxColor(s string) (string, bool) {
	m := reHex.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", false
	}
	return "0" + strings.ToLower(m[1]), true
}

// WebColor turns the box form "0ff1e1e" into "#ff1e1e". Anything else gives "".
func WebColor(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 7 && s[0] == '0' {
		s = s[1:]
	}
	if len(s) == 6 && reHex.MatchString(s) {
		return "#" + strings.ToLower(s)
	}
	return ""
}

type Slot struct {
	Slot         string `json:"slot"`
	Name         string `json:"name"`
	MaterialCode string `json:"material_code"`
	MaterialType string `json:"material_type"`
	Color        string `json:"color"`
	Vendor       string `json:"vendor"`
	Remain       string `json:"remain"`
	Loaded       bool   `json:"loaded"`
}

type Unit struct {
	ID        int     `json:"id"`
	Connected bool    `json:"connected"`
	TempC     float64 `json:"temp_c"`
	Humidity  float64 `json:"humidity"`
	Slots     []Slot  `json:"slots"`
}

type Rack struct {
	MaterialCode string `json:"material_code"`
	Color        string `json:"color"`
	Vendor       string `json:"vendor"`
}

type View struct {
	Present    bool              `json:"present"`
	Enable     int               `json:"enable"`
	AutoRefill int               `json:"auto_refill"`
	Map        map[string]string `json:"map"`
	Units      []Unit            `json:"units"`
	Rack       *Rack             `json:"rack,omitempty"`
}

// FromSnapshot builds the view. Missing objects give an empty view.
func FromSnapshot(sn printer.Snapshot) View {
	v := View{Map: map[string]string{}, Units: []Unit{}}
	if r, ok := sn["filament_rack"]; ok {
		v.Rack = &Rack{
			MaterialCode: printer.AsString(r["material_type"]),
			Color:        WebColor(printer.AsString(r["color_value"])),
			Vendor:       printer.AsString(r["vender"]),
		}
	}
	box, ok := sn["box"]
	if !ok {
		return v
	}
	v.Present = printer.AsString(box["state"]) == "connect"
	if f, ok := printer.AsFloat(box["enable"]); ok {
		v.Enable = int(f)
	}
	if f, ok := printer.AsFloat(box["auto_refill"]); ok {
		v.AutoRefill = int(f)
	}
	if m, ok := box["map"].(map[string]any); ok {
		for k, val := range m {
			v.Map[k] = printer.AsString(val)
		}
	}
	types := typeNames(box["same_material"])
	for id := 1; id <= 4; id++ {
		u, ok := box[fmt.Sprintf("T%d", id)].(map[string]any)
		if !ok {
			continue
		}
		unit := Unit{ID: id, Connected: printer.AsString(u["state"]) == "connect"}
		unit.TempC, _ = printer.AsFloat(u["temperature"])
		unit.Humidity, _ = printer.AsFloat(u["dry_and_humidity"])
		codes := strList(u["material_type"])
		colors := strList(u["color_value"])
		vendors := strList(u["vender"])
		remains := strList(u["remain_len"])
		for i := 0; i < 4; i++ {
			name := fmt.Sprintf("T%d%c", id, letters[i])
			s := Slot{Slot: string(letters[i]), Name: name}
			s.MaterialCode = at(codes, i)
			s.Color = WebColor(at(colors, i))
			s.Vendor = at(vendors, i)
			s.Remain = at(remains, i)
			s.MaterialType = types[name]
			s.Loaded = unit.Connected && s.MaterialCode != "" && s.MaterialCode != "-1" && s.MaterialCode != "None"
			unit.Slots = append(unit.Slots, s)
		}
		v.Units = append(v.Units, unit)
	}
	sort.Slice(v.Units, func(i, j int) bool { return v.Units[i].ID < v.Units[j].ID })
	return v
}

// Slot returns a physical slot from the view.
func (v View) Slot(name string) (Unit, Slot, bool) {
	id, letter, ok := ParseSlot(name)
	if !ok {
		return Unit{}, Slot{}, false
	}
	for _, u := range v.Units {
		if u.ID != id {
			continue
		}
		for _, s := range u.Slots {
			if s.Slot[0] == letter {
				return u, s, true
			}
		}
	}
	return Unit{}, Slot{}, false
}

// Mapped returns where logical slot name currently points (identity when unset).
func (v View) Mapped(name string) string {
	if p, ok := v.Map[name]; ok && p != "" {
		return p
	}
	return name
}

// typeNames reads same_material: [[code, colour, [slots], type_name], ...].
func typeNames(v any) map[string]string {
	out := map[string]string{}
	rows, ok := v.([]any)
	if !ok {
		return out
	}
	for _, r := range rows {
		row, ok := r.([]any)
		if !ok || len(row) < 4 {
			continue
		}
		name := printer.AsString(row[3])
		slots, _ := row[2].([]any)
		for _, s := range slots {
			out[printer.AsString(s)] = name
		}
	}
	return out
}

func strList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(arr))
	for i, x := range arr {
		out[i] = printer.AsString(x)
	}
	return out
}

func at(l []string, i int) string {
	if i < len(l) {
		return l[i]
	}
	return ""
}
