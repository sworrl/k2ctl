package devsock

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

// BoxsInfo builds the device-socket "boxsInfo" reply (network-cloud.md appendix A) from the
// Klipper box and filament_rack status. Fields Klipper doesn't publish (temperature ranges,
// pressure advance, percent, selected, editStatus) are sent as 0. The unit serial is never sent.
func BoxsInfo(sn printer.Snapshot) map[string]any {
	v := cfs.FromSnapshot(sn)
	boxes := []map[string]any{}
	if v.Rack != nil {
		code := v.Rack.MaterialCode
		loaded := code != "" && code != "-1" && code != "None"
		// Klipper publishes no type for the rack; a generic code names its own type
		boxes = append(boxes, map[string]any{
			"id": 0, "type": 1,
			"materials": []map[string]any{material(0, v.Rack.Vendor, cfs.GenericName(code), code, v.Rack.Color, loaded)},
		})
	}
	for _, u := range v.Units {
		// Only units that are there, like stock (box 0 plus connected units).
		if !u.Connected {
			continue
		}
		mats := []map[string]any{}
		for i, sl := range u.Slots {
			typ := sl.MaterialType
			if typ == "" {
				typ = cfs.GenericName(sl.MaterialCode)
			}
			mats = append(mats, material(i, sl.Vendor, typ, sl.MaterialCode, sl.Color, sl.Loaded))
		}
		state := 0
		if u.Connected {
			state = 1
		}
		boxes = append(boxes, map[string]any{
			"id": u.ID, "type": 0, "materialBoxName": fmt.Sprintf("CFS%d", u.ID), "sn": "",
			"temp": u.TempC, "humidity": u.Humidity, "state": state, "materials": mats,
		})
	}
	match := []map[string]any{}
	logical := make([]string, 0, len(v.Map))
	for k := range v.Map {
		logical = append(logical, k)
	}
	sort.Strings(logical)
	for _, k := range logical {
		if _, _, ok := cfs.ParseSlot(k); !ok {
			continue
		}
		if box, mat, ok := slotIDs(v.Map[k]); ok {
			match = append(match, map[string]any{"id": k, "boxId": box, "materialId": mat})
		}
	}
	same := []any{}
	if rows, ok := sn.Get("box", "same_material").([]any); ok {
		for _, r := range rows {
			row, ok := r.([]any)
			if !ok || len(row) < 4 {
				continue
			}
			slots := []map[string]any{}
			names, _ := row[2].([]any)
			for _, n := range names {
				if box, mat, ok := slotIDs(printer.AsString(n)); ok {
					slots = append(slots, map[string]any{"boxId": box, "materialId": mat})
				}
			}
			same = append(same, []any{printer.AsString(row[0]), printer.AsString(row[1]), slots, printer.AsString(row[3])})
		}
	}
	return map[string]any{"enable": v.Enable, "colorMatch": match, "same_material": same, "materialBoxs": boxes}
}

func slotIDs(name string) (int, int, bool) {
	unit, letter, ok := cfs.ParseSlot(name)
	if !ok {
		return 0, 0, false
	}
	return unit, strings.IndexByte("ABCD", letter), true
}

// material builds one bay. rfid is the box material code without its leading 0 ("006001" ->
// "06001"); colour is "#0rrggbb".
func material(id int, vendor, typ, code, color string, loaded bool) map[string]any {
	rfid := ""
	if len(code) == 6 && code[0] == '0' {
		rfid = code[1:]
	}
	col := ""
	if strings.HasPrefix(color, "#") && len(color) == 7 {
		col = "#0" + color[1:]
	}
	state := 0
	if loaded {
		state = 1
	}
	if vendor == "-1" || vendor == "None" {
		vendor = ""
	}
	return map[string]any{
		"id": id, "vendor": vendor, "type": typ, "name": typ, "rfid": rfid, "color": col,
		"minTemp": 0, "maxTemp": 0, "pressure": 0, "percent": 0, "selected": 0, "editStatus": 0,
		"state": state,
	}
}
