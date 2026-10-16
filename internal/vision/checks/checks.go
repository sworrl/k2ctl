// Package checks holds k2eye's print-quality checks: what to look for, the prompt that
// asks a vision model for it, and the strict verdict every model must answer with.
//
// Clean-room note: these are written from what the K2's stock AI is documented and
// observed to do (which failures it reacts to and when), never from its code or models.
// See docs/vision.md.
package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Check is one question we can ask about a frame.
type Check struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	When  string `json:"when"` // when it makes sense to run it
	ask   string
}

// The camera on the K2 (F021) sits low at the front of the chamber and looks across the
// bed toward the back. The toolhead is often in frame. Parts look foreshortened and the
// textured PEI plate glitters, which models tend to misread as debris.
const System = `You are a 3D print failure inspector for a Creality K2 FDM printer.
You see one frame from the chamber camera. The camera sits low at the front of the chamber and
looks across the build plate toward the back, so parts are foreshortened and the toolhead is
often in view. The plate is textured PEI: its sparkle and speckle is normal, not debris.
Judge only what is visible. If the view is too dark, blurred or blocked to judge, say "unknown".
Answer with ONE JSON object and nothing else, matching:
{"verdict":"ok|warn|fail|unknown","confidence":0.0-1.0,"summary":"one short sentence",
 "issues":[{"type":"<issue type>","severity":"low|medium|high","where":"short location"}]}
Issue types: spaghetti, detached, blob, layer_shift, warping, under_extrusion, over_extrusion,
stringing, gaps, foreign_object, nozzle_clog, empty_plate, other.
"fail" means the print should be stopped now. "warn" means worth a human look. Be conservative
with "fail": a false stop wastes a print, but so does printing into spaghetti.`

var all = []Check{
	{ID: "print", Title: "Print health", When: "any time during a print",
		ask: `Is this print going well? Look for spaghetti (loose tangled extrusion), a part knocked loose
or dragged, a blob of plastic stuck around the nozzle, a layer shift (stepped offset in the walls),
corners lifting off the plate, and missing or thin extrusion.`},
	{ID: "first_layer", Title: "First layer", When: "during the first 1-3 layers",
		ask: `This is the first layer or two. Judge adhesion and squish: lines should be flat, joined and
stuck down. Look for lines that are round and separate (too little squish), lines dragged or
peeling, gaps between lines, missing areas, and edges or corners curling up.`},
	{ID: "bed_clear", Title: "Plate clear", When: "before a print starts",
		ask: `A print is about to start. Is the build plate empty and clear? Look for leftover parts, purge
blobs, tools, scraps of filament or anything else lying on the plate. Do not count the plate's
texture or reflections. Use "fail" if something is on the plate where it could hit the nozzle.`},
	{ID: "nozzle", Title: "Nozzle and toolhead", When: "any time the toolhead is in view",
		ask: `Look closely at the nozzle and the bottom of the toolhead. Is there a blob or "blob of doom"
of plastic building up around the nozzle or heater block, filament wrapped around it, or plastic
curling up from the print toward it? Ignore the rest of the plate unless it explains the nozzle.`},
}

// All returns the checks in a stable order.
func All() []Check { return append([]Check(nil), all...) }

// Get finds a check by id ("" means "print").
func Get(id string) (Check, error) {
	if id == "" {
		id = "print"
	}
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	ids := make([]string, len(all))
	for i, c := range all {
		ids[i] = c.ID
	}
	return Check{}, fmt.Errorf("unknown check %q (have %s)", id, strings.Join(ids, ", "))
}

// Prompt is the user prompt for this check, with what the printer says about the job.
func (c Check) Prompt(context string) string {
	p := "Check: " + c.Title + "\n" + c.ask
	if context != "" {
		p += "\n\nPrinter state when the frame was taken:\n" + context
	}
	return p + "\n\nReply with the JSON object only."
}

// Issue is one problem a model saw.
type Issue struct {
	Type     string `json:"type"`
	Severity string `json:"severity"`
	Where    string `json:"where,omitempty"`
}

// Verdict is one model's answer (or the combined answer).
type Verdict struct {
	Verdict    string   `json:"verdict"` // ok | warn | fail | unknown
	Confidence float64  `json:"confidence"`
	Summary    string   `json:"summary"`
	Issues     []Issue  `json:"issues"`
	Provider   string   `json:"provider,omitempty"`
	Error      string   `json:"error,omitempty"`
	Seconds    float64  `json:"seconds,omitempty"`
	Raw        string   `json:"raw,omitempty"` // only kept when parsing failed
	From       []string `json:"from,omitempty"`
}

var rank = map[string]int{"unknown": 0, "ok": 1, "warn": 2, "fail": 3}

// Parse pulls the verdict JSON out of a model reply (code fences and chatter allowed).
func Parse(text string) (Verdict, error) {
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i < 0 || j <= i {
		return Verdict{}, errors.New("no JSON object in reply")
	}
	var v Verdict
	if err := json.Unmarshal([]byte(text[i:j+1]), &v); err != nil {
		return Verdict{}, fmt.Errorf("bad verdict JSON: %w", err)
	}
	v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
	if _, ok := rank[v.Verdict]; !ok {
		return Verdict{}, fmt.Errorf("verdict %q is not ok/warn/fail/unknown", v.Verdict)
	}
	if v.Confidence < 0 {
		v.Confidence = 0
	}
	if v.Confidence > 1 {
		v.Confidence = 1
	}
	if v.Issues == nil {
		v.Issues = []Issue{}
	}
	return v, nil
}

// Combine merges several providers' verdicts.
//
//	policy "any": the worst verdict wins (more alarms, fewer misses)
//	policy "all": "fail" only when every answering provider says fail, otherwise the
//	              worst of the rest capped at "warn" (fewer false stops)
//
// Providers that errored or answered "unknown" do not vote.
func Combine(vs []Verdict, policy string) Verdict {
	var voting []Verdict
	out := Verdict{Verdict: "unknown", Issues: []Issue{}}
	for _, v := range vs {
		out.From = append(out.From, v.Provider)
		if v.Error == "" && v.Verdict != "unknown" {
			voting = append(voting, v)
		}
	}
	if len(voting) == 0 {
		out.Summary = "no provider could judge this frame"
		return out
	}
	sort.SliceStable(voting, func(a, b int) bool { return rank[voting[a].Verdict] > rank[voting[b].Verdict] })
	worst := voting[0]
	out.Verdict = worst.Verdict
	if policy == "all" && worst.Verdict == "fail" {
		for _, v := range voting {
			if v.Verdict != "fail" {
				out.Verdict = "warn"
				break
			}
		}
	}
	// confidence: mean over the providers that agree with the outcome
	n := 0.0
	for _, v := range voting {
		if v.Verdict == out.Verdict || (out.Verdict == "warn" && v.Verdict == "fail") {
			out.Confidence += v.Confidence
			n++
		}
	}
	if n > 0 {
		out.Confidence /= n
	}
	seen := map[string]bool{}
	for _, v := range voting {
		for _, is := range v.Issues {
			if k := is.Type + "|" + is.Where; !seen[k] {
				seen[k] = true
				out.Issues = append(out.Issues, is)
			}
		}
	}
	var parts []string
	for _, v := range voting {
		parts = append(parts, v.Provider+": "+v.Summary)
	}
	out.Summary = strings.Join(parts, " | ")
	return out
}
