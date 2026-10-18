package prep

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sworrl/k2ctl/os/core/internal/cfs"
	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/gcodefile"
	"github.com/sworrl/k2ctl/os/core/internal/printer"
)

const box = `{"box":{"state":"connect","enable":1,"auto_refill":1,
 "same_material":[["009001","0ff0000",["T1A"],"PLA"],["006001","000ff00",["T1C"],"PETG"]],
 "map":{"T1A":"T1A","T1B":"T1B","T1C":"T1C","T1D":"T1D"},
 "T1":{"state":"connect","color_value":["0ff0000","0000000","000ff00","0000000"],
       "material_type":["009001","-1","006001","-1"],"vender":["a","b","c","d"],"remain_len":["0","0","0","0"]}}}`

func view(t *testing.T) cfs.View {
	var m map[string]any
	json.Unmarshal([]byte(box), &m)
	st := printer.New()
	st.Merge(m)
	return cfs.FromSnapshot(st.Snapshot())
}

func file() *gcodefile.Info {
	return &gcodefile.Info{PrinterModel: "Creality K2", NozzleDiameter: 0.4, MaxZ: 20, ExtruderTemp: 220, BedTemp: 60,
		MaxExtruderSeen: 220, MaxBedSeen: 60, FilamentTypes: []string{"PLA", "PETG"}, ToolsUsed: []int{0, 1},
		HasStartPrint: true, StartPrintTemps: true, HomeBeforeMove: true}
}

func gcodes(p *Plan) []string {
	var out []string
	for _, s := range p.Steps {
		for _, c := range s.Cmds {
			if c.Gcode != "" {
				out = append(out, c.Gcode)
			} else if c.Op != "" {
				out = append(out, "#"+c.Op+" "+c.Args["slot"].(string))
			} else {
				out = append(out, "@"+c.Endpoint)
			}
		}
	}
	return out
}

func TestMacroPlanWithMap(t *testing.T) {
	p, err := Build(Input{Filename: "a.gcode", File: file(), CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"},
		Cfg: config.Default().Print})
	if err != nil {
		t.Fatal(err)
	}
	if p.Blocked() {
		t.Fatalf("blocked: %v", p.Problems)
	}
	got := strings.Join(gcodes(p), "|")
	want := "@pause_resume/cancel_continue_print|BOX_ENABLE_CFS_PRINT ENABLE=1|BOX_MODIFY_TN T1B=T1C|#load_slot T1A|" +
		"SET_PIN PIN=LED VALUE=1|WAIT_TEMP_END|M220 S100 SAVE1|M221 S100 SAVE1|M106 S0|SDCARD_PRINT_FILE FILENAME='a.gcode'"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestStockPlanAndSkip(t *testing.T) {
	c := config.Default().Print
	c.Mode = "stock"
	c.Skip = []string{StepLight}
	f := file()
	f.ToolsUsed = []int{0}
	p, err := Build(Input{Filename: "a.gcode", File: f, CFS: view(t), Cfg: c, Skip: []string{StepNozzleClean}, StartCmd: "_K2CORE_SDCARD_PRINT_FILE"})
	if err != nil || p.Blocked() {
		t.Fatal(err, p.Problems)
	}
	names := strings.Join(p.StepNames(), ",")
	if strings.Contains(names, StepLight) || strings.Contains(names, StepNozzleClean) {
		t.Errorf("skipped steps present: %s", names)
	}
	if strings.Contains(names, StepZReference) {
		t.Error("z_reference must not be built (ZDOWN does not exist)")
	}
	for _, s := range []string{StepHomeXY, StepHeat, StepHomeZAccurate, StepPrepared, StepStart} {
		if !strings.Contains(names, s) {
			t.Errorf("missing %s in %s", s, names)
		}
	}
	all := strings.Join(gcodes(p), "|")
	for _, bad := range []string{"ZDOWN", "SET_POSITION", "CXSAVE_CONFIG"} {
		if strings.Contains(all, bad) {
			t.Errorf("%s must not be sent", bad)
		}
	}
	for _, s := range []string{"G28 Z", "NEXT_HOMEZ_NACCU", "PRINT_TEMP_SET EXTRUDER_TEMP=220 BED_TEMP=60 WAIT_TEMP=1",
		"_K2CORE_SDCARD_PRINT_FILE FILENAME='a.gcode'", "M140 S60"} {
		if !strings.Contains(all, s) {
			t.Errorf("missing %q", s)
		}
	}
	if strings.Contains(all, "BOX_MODIFY_TN") {
		t.Error("identity map should send no BOX_MODIFY_TN")
	}
}

func TestBlocked(t *testing.T) {
	cases := map[string]func(f *gcodefile.Info, in *Input){
		"tall":       func(f *gcodefile.Info, _ *Input) { f.MaxZ = 300 },
		"hot":        func(f *gcodefile.Info, _ *Input) { f.MaxExtruderSeen = 400 },
		"model":      func(f *gcodefile.Info, _ *Input) { f.PrinterModel = "Bambu X1C" },
		"no temps":   func(f *gcodefile.Info, _ *Input) { f.StartPrintTemps = false },
		"no home":    func(f *gcodefile.Info, _ *Input) { f.HomeBeforeMove = false; f.HasStartPrint = false },
		"material":   func(f *gcodefile.Info, in *Input) { in.SlotMap = map[string]string{"T1B": "T1A"} },
		"empty slot": func(f *gcodefile.Info, in *Input) { in.SlotMap = map[string]string{"T1B": "T1D"} },
		"no unit":    func(f *gcodefile.Info, in *Input) { in.SlotMap = map[string]string{"T1B": "T2A"} },
	}
	for name, mod := range cases {
		f := file()
		in := Input{Filename: "a.gcode", File: f, CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print}
		mod(f, &in)
		p, err := Build(in)
		if err != nil {
			t.Fatal(name, err)
		}
		if !p.Blocked() {
			t.Errorf("%s: not blocked: %v", name, p.Problems)
		}
	}
	// Skipping a check removes its problems.
	f := file()
	f.MaxZ = 300
	p, _ := Build(Input{Filename: "a.gcode", File: f, CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print, Skip: []string{StepValidate}})
	if p.Blocked() {
		t.Errorf("skip validate: %v", p.Problems)
	}
	if _, err := Build(Input{Filename: "a'b.gcode", File: file(), Cfg: config.Default().Print}); err == nil {
		t.Error("quote in name accepted")
	}
}

func TestNoCFSMultiTool(t *testing.T) {
	p, _ := Build(Input{Filename: "a.gcode", File: file(), CFS: cfs.View{}, Cfg: config.Default().Print})
	if !p.Blocked() {
		t.Fatal("two tools without CFS must block")
	}
	f := file()
	f.ToolsUsed = nil
	f.FilamentTypes = []string{"PLA"}
	p, _ = Build(Input{Filename: "a.gcode", File: f, CFS: cfs.View{}, Cfg: config.Default().Print})
	if p.Blocked() || strings.Contains(strings.Join(gcodes(p), "|"), "BOX_") {
		t.Fatalf("rack job: %v %v", p.Problems, gcodes(p))
	}
}

func TestSameMaterial(t *testing.T) {
	if !sameMaterial("PLA", "Hyper PLA") || !sameMaterial("petg", "PETG") || sameMaterial("PLA-CF", "PLA") || sameMaterial("PLA", "PETG") {
		t.Error("sameMaterial")
	}
}

type fakeExec struct {
	sent   []string
	failOn string
	res    map[string]map[string]any
}

func (f *fakeExec) Script(ctx context.Context, g string) error {
	f.sent = append(f.sent, g)
	if g == f.failOn {
		return errors.New("boom")
	}
	return nil
}

func (f *fakeExec) Op(ctx context.Context, op string, args map[string]any) error {
	f.sent = append(f.sent, "#"+op)
	return nil
}

func (f *fakeExec) Endpoint(ctx context.Context, m string, p map[string]any) (map[string]any, error) {
	f.sent = append(f.sent, "@"+m)
	if r, ok := f.res[m]; ok {
		return r, nil
	}
	return map[string]any{}, nil
}

func TestRunnerStopsOnError(t *testing.T) {
	p, _ := Build(Input{Filename: "a.gcode", File: file(), CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print})
	fe := &fakeExec{failOn: "M220 S100 SAVE1", res: map[string]map[string]any{"filament_conflict_check": {"conflict": false}}}
	var states []string
	r := &Runner{Exec: fe, OnStep: func(s, st string) { states = append(states, s+":"+st) }}
	err := r.Run(context.Background(), p)
	var se *StepError
	if !errors.As(err, &se) || se.Step != StepReset {
		t.Fatalf("err %v", err)
	}
	if fe.sent[len(fe.sent)-1] != "M220 S100 SAVE1" {
		t.Errorf("kept sending after error: %v", fe.sent)
	}
	if states[len(states)-1] != "reset:failed" {
		t.Errorf("states %v", states)
	}
}

func TestRunnerConflictStops(t *testing.T) {
	// the conflict check only runs when load_slot is skipped
	p, _ := Build(Input{Filename: "a.gcode", File: file(), CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print,
		Skip: []string{StepLoadSlot}})
	fe := &fakeExec{res: map[string]map[string]any{"filament_conflict_check": {"conflict": true, "extruder": false, "five_way": false}}}
	err := (&Runner{Exec: fe}).Run(context.Background(), p)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("err %v", err)
	}
	for _, s := range fe.sent {
		if strings.HasPrefix(s, "SDCARD_PRINT_FILE") {
			t.Fatal("started despite conflict")
		}
	}
}

func TestRunnerCancel(t *testing.T) {
	p, _ := Build(Input{Filename: "a.gcode", File: file(), CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fe := &fakeExec{}
	if err := (&Runner{Exec: fe}).Run(ctx, p); !errors.Is(err, context.Canceled) || len(fe.sent) != 0 {
		t.Fatalf("%v %v", err, fe.sent)
	}
}

// Flexible filament (TPU) never goes through the CFS: a single-tool TPU job prints from the
// external spool holder with the CFS switched off for it, a multi-tool one is blocked, and
// a bay holding TPU blocks any job mapped to it.
func TestFlexibleFilament(t *testing.T) {
	f := file()
	f.ToolsUsed = []int{0}
	f.FilamentTypes = []string{"TPU 95A"}
	f.ExtruderTemp = 230
	p, err := Build(Input{Filename: "feet.gcode", File: f, CFS: view(t), Cfg: config.Default().Print})
	if err != nil {
		t.Fatal(err)
	}
	if p.Blocked() || p.UseCFS {
		t.Fatalf("TPU job must go to the rack: blocked=%v usecfs=%v %v", p.Blocked(), p.UseCFS, p.Problems)
	}
	joined := strings.Join(gcodes(p), "|")
	if !strings.Contains(joined, "BOX_ENABLE_CFS_PRINT ENABLE=0") || strings.Contains(joined, "ENABLE=1") {
		t.Fatalf("CFS must be switched off for the job: %v", gcodes(p))
	}
	found := false
	for _, pr := range p.Problems {
		if pr.Severity == "warning" && strings.Contains(pr.Message, "external spool holder") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected the external spool warning: %v", p.Problems)
	}
	// forced CFS: blocked
	cfg := config.Default().Print
	cfg.CFS = "on"
	p, _ = Build(Input{Filename: "feet.gcode", File: f, CFS: view(t), Cfg: cfg})
	if !p.Blocked() {
		t.Fatalf("print.cfs on with TPU must block: %v", p.Problems)
	}
	// two tools, one flexible: blocked
	f2 := file()
	f2.FilamentTypes = []string{"PLA", "TPU"}
	p, _ = Build(Input{Filename: "a.gcode", File: f2, CFS: view(t), Cfg: config.Default().Print})
	if !p.Blocked() {
		t.Fatalf("multi-tool with TPU must block: %v", p.Problems)
	}
	// a bay holding TPU blocks a job mapped to it and warns in every other job
	v := view(t)
	v.Units[0].Slots[0].MaterialType = "TPU"
	p, _ = Build(Input{Filename: "a.gcode", File: file(), CFS: v, SlotMap: v.Map, Cfg: config.Default().Print})
	if !p.Blocked() {
		t.Fatalf("T0 mapped to a TPU bay must block: %v", p.Problems)
	}
	f3 := file()
	f3.ToolsUsed = []int{1}
	f3.FilamentTypes = []string{"PLA", "PETG"}
	p, _ = Build(Input{Filename: "a.gcode", File: f3, CFS: v, SlotMap: v.Map, Cfg: config.Default().Print})
	warned := false
	for _, pr := range p.Problems {
		if strings.Contains(pr.Message, "CFS bay T1A holds TPU") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("expected the bay warning: %v", p.Problems)
	}
	// temperature sanity: PLA at 280 warns
	f4 := file()
	f4.ExtruderTemp = 280
	p, _ = Build(Input{Filename: "a.gcode", File: f4, CFS: view(t), Cfg: config.Default().Print})
	hot := false
	for _, pr := range p.Problems {
		if strings.Contains(pr.Message, "usually printed at") {
			hot = true
		}
	}
	if !hot {
		t.Fatalf("expected a temperature note: %v", p.Problems)
	}
}

// A file with no T<n> (Creality Print from our presets): T0 still goes through the slot map,
// so the cfs_map step is there, load_slot loads the mapped slot, the conflict check is left
// out with a note, and the first tool of a multi-tool file decides the slot.
func TestLoadSlotNoTool(t *testing.T) {
	f := file()
	f.ToolsUsed = nil
	f.FirstTool = -1
	f.FilamentTypes = []string{"PETG"}
	p, err := Build(Input{Filename: "hub.gcode", File: f, CFS: view(t), SlotMap: map[string]string{"T1A": "T1C"}, Cfg: config.Default().Print})
	if err != nil || p.Blocked() {
		t.Fatal(err, p.Problems)
	}
	got := strings.Join(gcodes(p), "|")
	if !strings.Contains(got, "BOX_MODIFY_TN T1A=T1C|#load_slot T1C|SET_PIN") || strings.Contains(got, "filament_conflict_check") {
		t.Fatalf("plan %s", got)
	}
	if p.LoadSlot != "T1C" {
		t.Fatalf("load slot %q", p.LoadSlot)
	}
	notes := strings.Join(p.Notes, "\n")
	if !strings.Contains(notes, "conflict_check left out") || !strings.Contains(notes, "the file has no T<n>, so T0") {
		t.Fatalf("notes %s", notes)
	}
	// mapped to an empty bay: blocked, as for a file with T0
	p, _ = Build(Input{Filename: "hub.gcode", File: f, CFS: view(t), SlotMap: map[string]string{"T1A": "T1B"}, Cfg: config.Default().Print})
	if !p.Blocked() {
		t.Fatalf("T0 -> empty T1B must block: %v", p.Problems)
	}
	// no map given, identity box map: no cfs_map step, a note says why
	p, _ = Build(Input{Filename: "hub.gcode", File: f, CFS: view(t), Cfg: config.Default().Print})
	if strings.Contains(strings.Join(p.StepNames(), ","), StepCFSMap) || !strings.Contains(strings.Join(p.Notes, "|"), "cfs_map left out") {
		t.Fatalf("steps %v notes %v", p.StepNames(), p.Notes)
	}
	// load_slot skipped: the conflict check is back
	p, _ = Build(Input{Filename: "hub.gcode", File: f, CFS: view(t), Cfg: config.Default().Print, Skip: []string{StepLoadSlot}})
	if !strings.Contains(strings.Join(gcodes(p), "|"), "@filament_conflict_check") || strings.Contains(strings.Join(gcodes(p), "|"), "#load_slot") {
		t.Fatalf("skip load_slot: %v", gcodes(p))
	}
	// first tool in file order: T1 first -> T1B mapped to T1C
	f2 := file()
	f2.FirstTool = 1
	p, _ = Build(Input{Filename: "a.gcode", File: f2, CFS: view(t), SlotMap: map[string]string{"T1B": "T1C"}, Cfg: config.Default().Print})
	if p.LoadSlot != "T1C" {
		t.Fatalf("first tool T1: load slot %q", p.LoadSlot)
	}
}
