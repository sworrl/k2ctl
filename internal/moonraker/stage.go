package moonraker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/state"
)

// What the stage (internal/stage) needs beyond the plain object poll: where the first layer of
// the running file starts, the newest start-gcode step Klipper printed, and k2core's status.

// stageWatch is the client's memory for the stage inputs.
type stageWatch struct {
	mu sync.Mutex
	// the file the first-layer offset was found for
	file      string
	size      int64
	first     int64 // -1 unknown or not found
	searching bool
	// the newest start-gcode step from the gcode responses
	h hintSeen
}

type hintSeen struct {
	key, text string
	at        time.Time
}

const firstLayerWindow = 1 << 20 // read at most 1 MB from the gcode start to find the first layer

// watchFile starts the search for the first layer when a new file is loaded.
func (c *Client) watchFile(st map[string]map[string]any) {
	vs, ok := st["virtual_sdcard"]
	if !ok {
		return
	}
	ps := st["print_stats"]
	name, _ := ps["filename"].(string)
	size := int64(num(vs["file_size"]))
	if name == "" {
		return
	}
	start := int64(0)
	if cpd, ok := vs["cur_print_data"].(map[string]any); ok {
		if md, ok := cpd["metadata"].(map[string]any); ok {
			start = int64(num(md["gcode_start_byte"]))
		}
	}
	c.stage.mu.Lock()
	if (c.stage.file == name && c.stage.size == size) || c.stage.searching {
		c.stage.mu.Unlock()
		return
	}
	c.stage.file, c.stage.size, c.stage.first, c.stage.searching = name, size, -1, true
	c.stage.mu.Unlock()
	go func() {
		off := c.findFirstLayer(name, start)
		c.stage.mu.Lock()
		if c.stage.file == name {
			c.stage.first = off
		}
		c.stage.searching = false
		c.stage.mu.Unlock()
	}()
}

func (c *Client) firstLayer() int64 {
	c.stage.mu.Lock()
	defer c.stage.mu.Unlock()
	return c.stage.first
}

// layerMarkers are the comments slicers put at the first layer change: Creality Print, Orca,
// Prusa and Bambu write ;LAYER_CHANGE, Cura ;LAYER:0, Bambu also ; CHANGE_LAYER.
var layerMarkers = [][]byte{[]byte("\n;LAYER_CHANGE"), []byte("\n;LAYER:0"), []byte("\n;LAYER:1"), []byte("\n; CHANGE_LAYER")}

// findFirstLayer reads the start of the gcode (from the slicer's gcode start byte) and returns
// the byte offset of the first layer marker, -1 when there is none in the window.
func (c *Client) findFirstLayer(name string, start int64) int64 {
	resp, err := c.Open(name, fmt.Sprintf("bytes=%d-%d", start, start+firstLayerWindow-1))
	if err != nil {
		return -1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return -1
	}
	if resp.StatusCode == http.StatusOK {
		start = 0 // no range support: the body is the file from byte 0
	}
	buf, _ := io.ReadAll(io.LimitReader(resp.Body, firstLayerWindow+int64(start)))
	return firstLayerIn(buf, start)
}

func firstLayerIn(buf []byte, base int64) int64 {
	best := -1
	for _, m := range layerMarkers {
		if i := bytes.Index(buf, m); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	if best < 0 {
		return -1
	}
	return base + int64(best) + 1
}

// fillProbe copies the stage's raw inputs out of one object query. Caller holds the store lock.
func fillProbe(p *state.Probe, st map[string]map[string]any) {
	if wh, ok := st["webhooks"]; ok {
		p.Klippy, _ = wh["state"].(string)
		msg, _ := wh["state_message"].(string)
		p.KlippyMsg = strings.TrimSpace(msg)
	} else {
		p.Klippy = "ready"
	}
	if th, ok := st["toolhead"]; ok {
		p.HomedAxes, _ = th["homed_axes"].(string)
		if pos, ok := th["position"].([]any); ok && len(pos) >= 3 {
			p.Pos = [3]float64{num(pos[0]), num(pos[1]), num(pos[2])}
			p.HavePos = true
		}
	}
	if ps, ok := st["print_stats"]; ok {
		p.PrintMessage, _ = ps["message"].(string)
	}
	p.DisplayMsg = ""
	if ds, ok := st["display_status"]; ok {
		p.DisplayMsg, _ = ds["message"].(string)
	}
	if it, ok := st["idle_timeout"]; ok {
		p.IdleState, _ = it["state"].(string)
	}
	if vs, ok := st["virtual_sdcard"]; ok {
		p.SDActive, _ = vs["is_active"].(bool)
		p.FilePos = int64(num(vs["file_position"]))
		p.FileSize = int64(num(vs["file_size"]))
		p.SDLayer = int(num(vs["layer"]))
		p.SDLayers = int(num(vs["layer_count"]))
		p.BedMeshing, _ = vs["bed_mesh_calibate_state"].(bool) // sic, Creality's spelling
		p.GcodeStart = 0
		if cpd, ok := vs["cur_print_data"].(map[string]any); ok {
			if md, ok := cpd["metadata"].(map[string]any); ok {
				p.GcodeStart = int64(num(md["gcode_start_byte"]))
			}
		}
	}
	p.BoxModes = nil
	if box, ok := st["box"]; ok {
		var modes []string
		for i := 1; i <= 4; i++ {
			if u, ok := box[fmt.Sprintf("T%d", i)].(map[string]any); ok {
				if m, ok := u["mode"].(string); ok {
					modes = append(modes, m)
				}
			}
		}
		p.BoxModes = modes
	}
}

// ---- start-gcode steps from Klipper's gcode responses ---------------------------------------

// The K2's START_PRINT and the macros it calls echo what they run ("// [GCODE]BOX_NOZZLE_CLEAN",
// "// [NOZZLE_CLEAR] START NOZZLE_CLEAR", "// [NEXT_HOMEZ_UNACCU]OK, ..."), seen in the gcode
// store during a real start on 2026-10-17. The newest step is kept as a hint; the stage only
// trusts it while a job is in its start gcode and the hint is recent.

// hintFor maps one response line to a step, given the current one ("" = no change).
func hintFor(line, cur string) string {
	l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "//"))
	u := strings.ToUpper(l)
	has := func(s string) bool { return strings.Contains(u, s) }
	switch {
	case has("FINISH NOZZLE_CLEAR"):
		return "none"
	case has("START NOZZLE_CLEAR") || has("[NOZZLE_CLEAR] START"):
		return "nozzle_clean"
	case has("BED_MESH_CALIBRATE"):
		return "bed_mesh"
	case has("BED_MESH_PROFILE LOAD"):
		// the mesh is loaded at the end of the Z homes and of a calibration
		if cur == "bed_mesh" || cur == "z_calibration" || cur == "homing" {
			return "none"
		}
		return ""
	case has("NEXT_HOMEZ") || has("G28_RE_CHECK"):
		return "z_calibration"
	case strings.HasPrefix(u, "PROBE AT "):
		if cur == "bed_mesh" || cur == "nozzle_clean" {
			return ""
		}
		return "z_calibration"
	case strings.HasPrefix(u, "X_AXES:") || strings.HasPrefix(u, "G28_NACC") || has("IS_ALREADY_ZODWN"):
		if cur == "z_calibration" || cur == "nozzle_clean" || cur == "bed_mesh" {
			return ""
		}
		return "homing"
	case has("BOX_NOZZLE_CLEAN"):
		if cur == "nozzle_clean" {
			return ""
		}
		return "nozzle_wipe"
	case has("BOX_GO_TO_EXTRUDE_POS"):
		if cur == "nozzle_clean" {
			return ""
		}
		return "purge"
	case has("MATERIAL_CHECK"):
		return "material_check"
	case has("BOX_LOAD_MATERIAL") || has("BOX_EXTRUDE") || has("EXTRUDE_PROCESS") || has("BOX_QUIT_MATERIAL") || has("BOX_MOVE_TO_CUT") || has("BOX_CUT"):
		return "cfs_change"
	case strings.HasPrefix(u, "CUR_TEMP ="):
		return "cooling_wait"
	case has("END_TEMP!"):
		return "none"
	case has("CANCEL_PRINT"):
		return "cancelling"
	case has("[GCODE]RESUME") || strings.HasPrefix(u, "RESUME"):
		return "resuming"
	}
	return ""
}

func (c *Client) onGcodeResponse(line string) {
	c.stage.mu.Lock()
	defer c.stage.mu.Unlock()
	for _, part := range strings.Split(line, "\n") {
		k := hintFor(part, c.stage.h.key)
		switch k {
		case "":
		case "none":
			c.stage.h = hintSeen{key: "", at: time.Now()}
		default:
			c.stage.h = hintSeen{key: k, text: strings.TrimSpace(part), at: time.Now()}
		}
	}
}

func (c *Client) hint() hintSeen {
	c.stage.mu.Lock()
	defer c.stage.mu.Unlock()
	return c.stage.h
}

// ---- k2core -----------------------------------------------------------------------------------

// RunK2Core polls k2core_status through Moonraker (read only) every few seconds, and at once
// when k2core pushes a state event. Without k2core on the printer it backs off and the stage
// works from Klipper alone.
func (c *Client) RunK2Core(ctx context.Context, every time.Duration) {
	wait := every
	for ctx.Err() == nil {
		if c.pollK2Core() {
			wait = every
		} else if wait < 30*time.Second {
			wait *= 2
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-c.k2wake:
		}
	}
}

// k2Wake asks the k2core poller for a fresh status (a k2core:state or k2core:fault event came).
func (c *Client) k2Wake() {
	select {
	case c.k2wake <- struct{}{}:
	default:
	}
}

type k2Status struct {
	Klippy string          `json:"klippy_state"`
	Prep   state.K2Prep    `json:"prep"`
	CFSOp  state.K2CFSOp   `json:"cfs_op"`
	Faults []state.K2Fault `json:"faults"`
	Light  struct {
		Value    *float64 `json:"value"`
		IdleOffS *int     `json:"idle_off_s"`
	} `json:"light"`
	Unclog *state.K2Unclog `json:"unclog"`
}

func (c *Client) pollK2Core() bool {
	var r result[k2Status]
	err := c.post("/server/extensions/request", map[string]any{"agent": "k2core", "method": "k2core_status", "arguments": map[string]any{}}, &r)
	c.store.Update(func(s *state.Status) {
		if err != nil {
			s.Probe.K2 = state.K2Core{}
			return
		}
		s.Probe.K2 = k2From(r.Result)
	})
	return err == nil
}

func k2From(v k2Status) state.K2Core {
	return state.K2Core{Present: true, At: time.Now(), Klippy: v.Klippy, Prep: v.Prep, CFSOp: v.CFSOp, Faults: v.Faults,
		Light: v.Light.Value, LightS: v.Light.IdleOffS, Unclog: v.Unclog}
}

// onAgentEvent takes a k2core:state event's status straight away (it is the same object as
// k2core_status) and wakes the poller for anything else k2core sends.
func (c *Client) onAgentEvent(raw json.RawMessage) {
	var evs []struct {
		Agent string `json:"agent"`
		Event string `json:"event"`
		Data  struct {
			Status *k2Status `json:"status"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &evs) != nil {
		return
	}
	for _, ev := range evs {
		if ev.Agent != "k2core" {
			continue
		}
		if ev.Event == "state" && ev.Data.Status != nil {
			k := k2From(*ev.Data.Status)
			c.store.Update(func(s *state.Status) { s.Probe.K2 = k })
			continue
		}
		c.k2Wake()
	}
}
