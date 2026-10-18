package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The extrusion check feeds k2core's feed watchdog (detector D5): is plastic still coming
// out of the nozzle? It has its own verdict, separate from ok/warn/fail, because what it
// answers is a measurement for the watchdog, not a decision about the print.

const ExtrusionSystem = `You check whether a Creality K2 FDM printer is still extruding plastic.
The camera sits low at the front of the chamber and looks across the build plate toward the back,
so the part is seen from the side, nearly edge-on, and the nozzle is often small in the frame.
The plate is textured PEI: its sparkle is normal.
Decide only one thing: is new material appearing where the nozzle is working, or is the nozzle
moving with nothing coming out of it?
- "feeding": you can see fresh plastic being laid down at the nozzle, or the part has clearly grown
  where the nozzle works.
- "not_feeding": the nozzle is clearly working over the part (moving, close to the top surface)
  and clearly nothing new is being laid down: no new line, the top of the part unchanged, the
  nozzle dragging over old plastic or printing in the air.
- "unknown": anything else. The nozzle is hidden, too small, blurred, out of frame, the view is
  dark, the part is too low to see from this angle (the first layers usually are), or you are
  not sure. Say "unknown" rather than guess. A wrong "not_feeding" can stop a good print.
Answer with ONE JSON object and nothing else:
{"verdict":"feeding|not_feeding|unknown","confidence":0.0-1.0,"summary":"one short sentence"}`

// ExtrusionPrompt is the user prompt. pairGapS > 0 means the image holds two frames side by
// side, the left one taken pairGapS seconds before the right one.
func ExtrusionPrompt(context string, pairGapS int) string {
	var b strings.Builder
	b.WriteString("Check: is the printer still extruding?\n")
	if pairGapS > 0 {
		fmt.Fprintf(&b, "The image is two frames side by side. LEFT was taken about %d s before RIGHT.\n", pairGapS)
		b.WriteString("Compare them at the nozzle: did new plastic appear between the two, or did the nozzle move\n" +
			"without the part changing? The nozzle moving between frames is expected either way.\n")
	} else {
		b.WriteString("Only one frame is available, so judge from the nozzle and the top of the part. Be\n" +
			"more cautious than usual: one frame rarely proves that nothing is coming out.\n")
	}
	if context != "" {
		b.WriteString("\nPrinter state when the frame was taken:\n" + context + "\n")
	}
	b.WriteString("\nReply with the JSON object only.")
	return b.String()
}

// FeedVerdict is one model's answer to the extrusion check (or the combined answer).
type FeedVerdict struct {
	Verdict    string   `json:"verdict"` // feeding | not_feeding | unknown
	Confidence float64  `json:"confidence"`
	Summary    string   `json:"summary"`
	Provider   string   `json:"provider,omitempty"`
	Error      string   `json:"error,omitempty"`
	Seconds    float64  `json:"seconds,omitempty"`
	Raw        string   `json:"raw,omitempty"` // only kept when parsing failed
	From       []string `json:"from,omitempty"`
}

// ParseFeed pulls the extrusion verdict out of a model reply (code fences and chatter allowed).
// "not feeding" and "not-feeding" are read as not_feeding.
func ParseFeed(text string) (FeedVerdict, error) {
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i < 0 || j <= i {
		return FeedVerdict{}, errors.New("no JSON object in reply")
	}
	var v FeedVerdict
	if err := json.Unmarshal([]byte(text[i:j+1]), &v); err != nil {
		return FeedVerdict{}, fmt.Errorf("bad verdict JSON: %w", err)
	}
	s := strings.ToLower(strings.TrimSpace(v.Verdict))
	s = strings.NewReplacer(" ", "_", "-", "_").Replace(s)
	switch s {
	case "feeding", "not_feeding", "unknown":
		v.Verdict = s
	default:
		return FeedVerdict{}, fmt.Errorf("verdict %q is not feeding/not_feeding/unknown", v.Verdict)
	}
	if v.Confidence < 0 {
		v.Confidence = 0
	}
	if v.Confidence > 1 {
		v.Confidence = 1
	}
	if v.Verdict == "unknown" {
		v.Confidence = 0
	}
	return v, nil
}

// CombineFeed merges several providers' answers. Errors and "unknown" do not vote. When the
// voters disagree, the side with more total confidence wins, with its confidence reduced by
// the other side's, so a split vote ends up weak.
func CombineFeed(vs []FeedVerdict) FeedVerdict {
	out := FeedVerdict{Verdict: "unknown"}
	sum := map[string]float64{}
	n := 0
	var parts []string
	for _, v := range vs {
		out.From = append(out.From, v.Provider)
		if v.Error != "" || v.Verdict == "unknown" {
			continue
		}
		sum[v.Verdict] += v.Confidence
		n++
		parts = append(parts, v.Provider+": "+v.Summary)
	}
	if n == 0 {
		out.Summary = "no provider could tell"
		return out
	}
	f, nf := sum["feeding"], sum["not_feeding"]
	switch {
	case f > nf:
		out.Verdict, out.Confidence = "feeding", (f-nf)/float64(n)
	case nf > f:
		out.Verdict, out.Confidence = "not_feeding", (nf-f)/float64(n)
	default:
		out.Verdict = "unknown"
	}
	out.Summary = strings.Join(parts, " | ")
	return out
}

// EarlyCap is the most confidence an extrusion verdict may carry at this point of the print.
// The camera looks across the plate from low at the front, so the first layers are barely
// visible: the cap grows from 0.1 at layer 1 to 1.0 at fullLayer. Without a layer number it
// grows with the elapsed time instead (fullLayer minutes to reach 1.0).
func EarlyCap(layer, elapsedS float64, fullLayer int) float64 {
	if fullLayer < 1 {
		fullLayer = 10
	}
	var c float64
	switch {
	case layer > 0:
		c = layer / float64(fullLayer)
	case elapsedS > 0:
		c = elapsedS / (60 * float64(fullLayer))
	}
	if c < 0.1 {
		c = 0.1
	}
	if c > 1 {
		c = 1
	}
	return c
}
