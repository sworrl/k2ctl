// Package gcodefile reads what k2core needs to know about a job from the gcode file itself:
// slicer, printer model, nozzle, temperatures, max Z, filament types per tool, which tools are
// used and whether START_PRINT or G28 runs before the first move.
package gcodefile

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type Info struct {
	Path            string   `json:"-"`
	Size            int64    `json:"size"`
	Slicer          string   `json:"slicer"`
	PrinterModel    string   `json:"printer_model"`
	NozzleDiameter  float64  `json:"nozzle_diameter"`
	MaxZ            float64  `json:"max_z"`
	ExtruderTemp    float64  `json:"extruder_temp"`
	BedTemp         float64  `json:"bed_temp"`
	ChamberTemp     float64  `json:"chamber_temp"`
	MaxExtruderSeen float64  `json:"max_extruder_seen"`
	MaxBedSeen      float64  `json:"max_bed_seen"`
	MaxChamberSeen  float64  `json:"max_chamber_seen"`
	FilamentTypes   []string `json:"filament_types"`
	FilamentColors  []string `json:"filament_colors"`
	ToolsUsed       []int    `json:"tools_used"`
	// FirstTool is the first T<n> line in file order, -1 when the file has none.
	// ExtrudeBeforeTool is true when an extruding move (G0..G3 with E > 0) comes before
	// that first T<n> (or the file has no T<n> but extrudes): nothing in the file loads a
	// CFS slot before filament is needed (STATUS.md, hub mount print start 2026-10-18).
	FirstTool         int               `json:"first_tool"`
	ExtrudeBeforeTool bool              `json:"extrude_before_tool"`
	MulticolorMethod  int               `json:"multicolor_method"`
	HasStartPrint     bool              `json:"has_start_print"`
	StartPrintTemps   bool              `json:"start_print_has_temps"`
	HomeBeforeMove    bool              `json:"home_before_move"`
	Comments          map[string]string `json:"-"`
}

var (
	reComment   = regexp.MustCompile(`^;\s*([A-Za-z_][A-Za-z0-9_ ]*?)\s*[=:]\s*(.*)$`)
	reTool      = regexp.MustCompile(`^T(\d{1,2})\b`)
	reParamS    = regexp.MustCompile(`\bS(-?\d+(\.\d+)?)`)
	reStartTemp = regexp.MustCompile(`(?i)\b(EXTRUDER_TEMP|BED_TEMP)=(-?\d+(\.\d+)?)`)
	reParamE    = regexp.MustCompile(`\bE(\d*\.?\d+)`)
)

// startScan follows the file from the top until it knows which tool the first extrusion
// uses: the first T<n>, and whether an extruding move came before it.
type startScan struct {
	firstTool int
	extruded  bool // an extruding move before any T<n>
	after     int  // command lines seen since that move
	relE      bool // M83 seen: E is relative, so any E > 0 extrudes
	lastE     float64
}

func newStartScan() startScan { return startScan{firstTool: -1} }

// done reports that the answer is known: the first T<n> is found, or the file extruded
// without one and no T<n> followed within startLookahead command lines (ReadStart stops then;
// Parse reads on and still records a later first T<n>).
func (st *startScan) done() bool {
	return st.firstTool >= 0 || (st.extruded && st.after > startLookahead)
}

const startLookahead = 2000

// line takes one upper-case command line (comment stripped) and its first word.
func (st *startScan) line(word, up string) {
	if st.firstTool >= 0 {
		return
	}
	if st.extruded {
		st.after++
	}
	switch word {
	case "M83":
		st.relE = true
		return
	case "M82":
		st.relE = false
		return
	case "G92":
		if m := reParamE.FindStringSubmatch(up); m != nil {
			st.lastE, _ = strconv.ParseFloat(m[1], 64)
		}
		return
	case "G0", "G1", "G2", "G3":
		m := reParamE.FindStringSubmatch(up)
		if m == nil {
			return
		}
		e, _ := strconv.ParseFloat(m[1], 64)
		if (st.relE && e > 0) || (!st.relE && e > st.lastE) {
			st.extruded = true // stays true: it came before any T<n>
		}
		if !st.relE {
			st.lastE = e
		}
		return
	}
	if m := reTool.FindStringSubmatch(word); m != nil && len(m[0]) == len(word) {
		st.firstTool, _ = strconv.Atoi(m[1])
	}
}

// commandWord strips a comment and returns the upper-case line and its first word, or ""
// for a comment or blank line.
func commandWord(raw string) (string, string) {
	line := strings.TrimSpace(raw)
	if line == "" || line[0] == ';' {
		return "", ""
	}
	if i := strings.IndexByte(line, ';'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	up := strings.ToUpper(line)
	word := up
	if i := strings.IndexAny(up, " \t"); i >= 0 {
		word = up[:i]
	}
	return up, word
}

// ReadStart reads only as far as needed to know the first tool and whether the file extrudes
// before selecting one. Fast on a large file: it stops at the first T<n>, or startLookahead
// command lines after an extruding move with no T<n> before it.
// Used when a print k2core did not start begins and must be checked within seconds.
func ReadStart(path string) (firstTool int, extrudeBeforeTool bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return -1, false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	st := newStartScan()
	for sc.Scan() && !st.done() {
		up, word := commandWord(sc.Text())
		if word != "" {
			st.line(word, up)
		}
	}
	if err := sc.Err(); err != nil {
		return -1, false, err
	}
	return st.firstTool, st.extruded, nil
}

// Read parses a gcode file. It scans every line once, which takes a few seconds for a large
// file on the printer.
func Read(path string) (*Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	info, err := Parse(f)
	if err != nil {
		return nil, err
	}
	info.Path = path
	info.Size = st.Size()
	return info, nil
}

// Parse reads gcode from r.
func Parse(r io.Reader) (*Info, error) {
	in := &Info{Comments: map[string]string{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	tools := map[int]bool{}
	moved := false
	start := newStartScan()
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line[0] == ';' {
			if lineNo <= 5 && in.Slicer == "" {
				low := strings.ToLower(line)
				if strings.Contains(low, "generated by") {
					in.Slicer = strings.TrimSpace(line[strings.Index(low, "generated by")+len("generated by"):])
				}
			}
			if m := reComment.FindStringSubmatch(line); m != nil {
				k := strings.ToLower(strings.TrimSpace(m[1]))
				if _, seen := in.Comments[k]; !seen {
					in.Comments[k] = strings.TrimSpace(m[2])
				}
			}
			continue
		}
		if i := strings.IndexByte(line, ';'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		up := strings.ToUpper(line)
		word := up
		if i := strings.IndexAny(up, " \t"); i >= 0 {
			word = up[:i]
		}
		start.line(word, up)
		switch word {
		case "START_PRINT":
			in.HasStartPrint = true
			if !moved {
				in.HomeBeforeMove = true
			}
			hasE, hasB := false, false
			for _, m := range reStartTemp.FindAllStringSubmatch(up, -1) {
				v, _ := strconv.ParseFloat(m[2], 64)
				if m[1] == "EXTRUDER_TEMP" {
					hasE = true
					in.ExtruderTemp = v
					in.MaxExtruderSeen = max(in.MaxExtruderSeen, v)
				} else {
					hasB = true
					in.BedTemp = v
					in.MaxBedSeen = max(in.MaxBedSeen, v)
				}
			}
			in.StartPrintTemps = hasE && hasB
		case "G28":
			if !moved {
				in.HomeBeforeMove = true
			}
		case "G0", "G1", "G2", "G3":
			moved = true
		case "M104", "M109":
			if v, ok := sValue(up); ok {
				in.MaxExtruderSeen = max(in.MaxExtruderSeen, v)
			}
		case "M140", "M190":
			if v, ok := sValue(up); ok {
				in.MaxBedSeen = max(in.MaxBedSeen, v)
			}
		case "M141", "M191":
			if v, ok := sValue(up); ok {
				in.MaxChamberSeen = max(in.MaxChamberSeen, v)
				if in.ChamberTemp == 0 {
					in.ChamberTemp = v
				}
			}
		default:
			if m := reTool.FindStringSubmatch(word); m != nil && len(m[0]) == len(word) {
				n, _ := strconv.Atoi(m[1])
				tools[n] = true
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	in.fromComments()
	in.FirstTool, in.ExtrudeBeforeTool = start.firstTool, start.extruded
	for n := 0; n < 100; n++ {
		if tools[n] {
			in.ToolsUsed = append(in.ToolsUsed, n)
		}
	}
	return in, nil
}

func sValue(up string) (float64, bool) {
	m := reParamS.FindStringSubmatch(up)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	return v, err == nil
}

func (in *Info) fromComments() {
	c := in.Comments
	in.PrinterModel = first(c, "printer_model", "printer_settings_id")
	in.NozzleDiameter = firstNum(c, "nozzle_diameter")
	in.MaxZ = firstNum(c, "max_z_height", "maxz")
	if in.ExtruderTemp == 0 {
		in.ExtruderTemp = firstNum(c, "nozzle_temperature_initial_layer", "first_layer_temperature")
	}
	if in.BedTemp == 0 {
		in.BedTemp = firstNum(c, "bed_temperature_initial_layer_single", "first_layer_bed_temperature",
			"hot_plate_temp_initial_layer")
	}
	in.FilamentTypes = splitList(first(c, "filament_type"))
	in.FilamentColors = splitList(first(c, "filament_colour", "filament_color"))
	if v := first(c, "multicolor_method"); v != "" {
		in.MulticolorMethod, _ = strconv.Atoi(v)
	}
	in.MaxExtruderSeen = max(in.MaxExtruderSeen, in.ExtruderTemp)
	in.MaxBedSeen = max(in.MaxBedSeen, in.BedTemp)
}

func first(c map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := c[k]; ok && v != "" {
			return v
		}
	}
	return ""
}

func firstNum(c map[string]string, keys ...string) float64 {
	for _, k := range keys {
		v := first(c, k)
		if v == "" {
			continue
		}
		// Lists like "0.4,0.4" or "220;220": take the first value.
		parts := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' })
		if len(parts) == 0 {
			continue
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64); err == nil {
			return f
		}
	}
	return 0
}

func splitList(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == ';' || r == ',' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.Trim(strings.TrimSpace(p), "\""))
	}
	return out
}
