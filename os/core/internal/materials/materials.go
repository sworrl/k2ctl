// Package materials is what k2core knows about filament families and the K2's limits on
// them: which ones the CFS can feed, which must come off the external spool holder, what
// nozzle temperatures each is normally printed at, and which need drying or a hardened
// nozzle. Every check that looks at a filament type goes through here, so the rules live in
// one place (prep, the slot setter, the standing CFS fault, and the k2core_material_rules
// method that hands the table to the screen and the dashboard).
//
// The CFS rule comes from Creality's own compatibility list for the K2 CFS: flexible
// filament (TPU, TPE, TPC, "flex", "soft") is not supported in the CFS. It compresses and
// buckles instead of pushing through the metres of PTFE, the buffer and the four-way hub,
// and when it binds it does so inside the hub. Everything else goes through, including the
// carbon and glass filled kinds, which only want the hardened nozzle the K2 ships with.
package materials

import (
	"strings"
)

// Family is one kind of filament and the K2's rules for it.
type Family struct {
	Name string `json:"name"` // what k2core calls it: PLA, PETG, TPU, PA-CF ...
	// Keys are matched (case-insensitive, whole token or prefix) against a slicer's or the
	// CFS's type name. Order matters across families: more specific families come first.
	Keys []string `json:"keys"`
	// CFS says the CFS can feed it. CFSReason is why not.
	CFS       bool   `json:"cfs"`
	CFSReason string `json:"cfs_reason,omitempty"`
	// Flexible: must print from the external spool holder.
	Flexible bool `json:"flexible"`
	// NozzleLowC..NozzleHighC is the usual range; a file far outside it gets a warning.
	NozzleLowC  float64 `json:"nozzle_low_c"`
	NozzleHighC float64 `json:"nozzle_high_c"`
	// Hygroscopic: a damp CFS (humidity above CFSHumidityWarn) gets a warning.
	Hygroscopic bool `json:"hygroscopic"`
	// Abrasive: wants the hardened nozzle (the K2's stock nozzle is hardened steel).
	Abrasive bool `json:"abrasive"`
	// Enclosure: wants the door shut and a warm chamber.
	Enclosure bool   `json:"enclosure"`
	Note      string `json:"note,omitempty"`
}

// CFSHumidityWarn is the CFS relative humidity above which hygroscopic filament gets a
// warning.
const CFSHumidityWarn = 40.0

const flexReason = "flexible filament bends and binds in the CFS tubes and hub; the K2 CFS does not support it. Load it on the external spool holder"

// families, most specific first so "PLA-CF" is not read as plain PLA.
var families = []Family{
	{Name: "TPU", Keys: []string{"TPU", "TPE", "TPC", "FLEX", "SOFT", "ELASTIC", "RUBBER"}, CFS: false, CFSReason: flexReason, Flexible: true,
		NozzleLowC: 200, NozzleHighC: 250, Hygroscopic: true, Note: "external spool holder only; slow (20-30 mm/s), direct drive"},
	{Name: "PA-CF", Keys: []string{"PA-CF", "PA6-CF", "PA12-CF", "PAHT-CF", "NYLON-CF", "PA-GF", "NYLON-GF", "PACF", "PAGF"}, CFS: true,
		NozzleLowC: 260, NozzleHighC: 320, Hygroscopic: true, Abrasive: true, Enclosure: true, Note: "dry before use; hardened nozzle"},
	{Name: "PA", Keys: []string{"PA", "NYLON", "PA6", "PA12", "PAHT"}, CFS: true,
		NozzleLowC: 240, NozzleHighC: 300, Hygroscopic: true, Enclosure: true, Note: "dry before use"},
	{Name: "PC-CF", Keys: []string{"PC-CF", "PCCF"}, CFS: true, NozzleLowC: 260, NozzleHighC: 310, Hygroscopic: true, Abrasive: true, Enclosure: true},
	{Name: "PC", Keys: []string{"PC", "POLYCARBONATE"}, CFS: true, NozzleLowC: 250, NozzleHighC: 310, Hygroscopic: true, Enclosure: true},
	{Name: "PET-CF", Keys: []string{"PET-CF", "PETG-CF", "PETCF", "PETGCF", "PETG-GF"}, CFS: true, NozzleLowC: 230, NozzleHighC: 280, Abrasive: true},
	{Name: "PETG", Keys: []string{"PETG", "PCTG", "PET", "PETT"}, CFS: true, NozzleLowC: 220, NozzleHighC: 260},
	{Name: "PLA-CF", Keys: []string{"PLA-CF", "PLACF", "PLA-GF", "PLA-WOOD", "WOOD"}, CFS: true, NozzleLowC: 190, NozzleHighC: 240, Abrasive: true},
	{Name: "PLA", Keys: []string{"PLA", "PLA+", "HYPER PLA", "SILK", "MATTE PLA"}, CFS: true, NozzleLowC: 185, NozzleHighC: 235},
	{Name: "ABS", Keys: []string{"ABS", "ABS-GF", "ABS-CF"}, CFS: true, NozzleLowC: 230, NozzleHighC: 280, Enclosure: true},
	{Name: "ASA", Keys: []string{"ASA", "ASA-CF"}, CFS: true, NozzleLowC: 240, NozzleHighC: 280, Enclosure: true},
	{Name: "PVA", Keys: []string{"PVA", "BVOH"}, CFS: true, NozzleLowC: 180, NozzleHighC: 225, Hygroscopic: true, Note: "support material; dry before use"},
	{Name: "HIPS", Keys: []string{"HIPS"}, CFS: true, NozzleLowC: 220, NozzleHighC: 260, Enclosure: true},
	{Name: "PP", Keys: []string{"PP", "POLYPROPYLENE"}, CFS: true, NozzleLowC: 220, NozzleHighC: 260, Note: "poor bed adhesion; PP tape or a PP sheet"},
	{Name: "PEEK", Keys: []string{"PEEK", "PEI", "ULTEM", "PEKK", "PPS", "PPSU"}, CFS: true, NozzleLowC: 360, NozzleHighC: 450,
		Hygroscopic: true, Enclosure: true, Note: "beyond the K2 hotend and chamber"},
}

// Classify finds the family for a type name as a slicer or the CFS writes it ("PLA",
// "Hyper PLA", "TPU 95A", "PETG-CF", "eSUN PLA+"). The second result is false for an
// unknown or empty name.
func Classify(typeName string) (Family, bool) {
	t := strings.ToUpper(strings.TrimSpace(typeName))
	if t == "" {
		return Family{}, false
	}
	t = strings.NewReplacer("_", "-", "  ", " ").Replace(t)
	tokens := strings.FieldsFunc(t, func(r rune) bool { return r == ' ' || r == '/' || r == ',' || r == '(' || r == ')' })
	for _, f := range families {
		for _, k := range f.Keys {
			if t == k || strings.HasPrefix(t, k+" ") || strings.HasPrefix(t, k+"-") && !strings.Contains(k, "-") && f.hasKey(t) {
				return f, true
			}
			for _, tok := range tokens {
				if tok == k {
					return f, true
				}
			}
		}
	}
	// a filled or branded name that still contains a family word ("PolyLite PLA Pro")
	for _, f := range families {
		for _, k := range f.Keys {
			if len(k) >= 3 && strings.Contains(t, k) {
				return f, true
			}
		}
	}
	return Family{}, false
}

func (f Family) hasKey(t string) bool {
	for _, k := range f.Keys {
		if strings.HasPrefix(t, k) {
			return true
		}
	}
	return false
}

// Flexible reports whether a type name is a flexible filament (external spool only).
func Flexible(typeName string) bool {
	f, ok := Classify(typeName)
	return ok && f.Flexible
}

// CFSAllowed reports whether the CFS may feed this type, and why not. Unknown names are
// allowed: the CFS's own RFID and the slicer agree on the common names, and refusing what we
// do not know would block ordinary spools.
func CFSAllowed(typeName string) (bool, string) {
	f, ok := Classify(typeName)
	if !ok {
		return true, ""
	}
	if !f.CFS {
		return false, f.CFSReason
	}
	return true, ""
}

// Rules is the whole table, for the API and the docs.
func Rules() []Family {
	out := make([]Family, len(families))
	copy(out, families)
	return out
}

// TempNote returns a warning when a file's nozzle temperature is well outside the usual
// range for the type (15 C of slack either side), "" otherwise.
func TempNote(typeName string, nozzleC float64) string {
	f, ok := Classify(typeName)
	if !ok || nozzleC <= 0 || f.NozzleLowC == 0 {
		return ""
	}
	if nozzleC < f.NozzleLowC-15 || nozzleC > f.NozzleHighC+15 {
		return strings.TrimSpace(f.Name + " is usually printed at " + itoa(int(f.NozzleLowC)) + "-" + itoa(int(f.NozzleHighC)) + " C, the file says " + itoa(int(nozzleC)) + " C")
	}
	return ""
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [12]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
