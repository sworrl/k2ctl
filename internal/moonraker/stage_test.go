package moonraker

import "testing"

// The gcode responses of a real K2 start (gcode store, 2026-10-17 23:30, Moonraker job started
// through k2core, CFS off), in order, with the step each line should leave as the hint.
func TestHintSequence(t *testing.T) {
	seq := []struct{ line, want string }{
		{"// MATERIAL_CHECK: CFS off (external spool), not checked", "material_check"},
		{"// print prepared 111", "material_check"},
		{"// x_axes: xy", "homing"},
		{"// temp_pos:0.9815279640024528", "homing"},
		{"// g28_nacc = 0", "homing"},
		{"// is_already_zodwn:False zdown_switch_enable:0", "homing"},
		{"// [GCODE]BED_MESH_CLEAR", "homing"},
		{"// [GCODE]BED_MESH_PROFILE LOAD=\"default\"", ""},
		{"// [NOZZLE_CLEAR] START NOZZLE_CLEAR COUNT:0", "nozzle_clean"},
		{"// [GCODE]BOX_GO_TO_EXTRUDE_POS", "nozzle_clean"},
		{"// [GCODE]TEMPERATURE_WAIT SENSOR=extruder MINIMUM=175 MAXIMUM=185", "nozzle_clean"},
		{"// [GCODE]BOX_NOZZLE_CLEAN", "nozzle_clean"},
		{"// [GCODE]M109 S140", "nozzle_clean"},
		{"// [NOZZLE_CLEAR]FINISH NOZZLE_CLEAR", ""},
		{"// [NEXT_HOMEZ_UNACCU]OK, the next Z-axis reset, using coarse detection mode.", "z_calibration"},
		{"// x_axes: xyz", "z_calibration"},
		{"// probe at 130.000,130.000 is z=-0.001563 z_compensation=0.025000", "z_calibration"},
		{"// [G28_RE_CHECK]\n// Try Times=1", "z_calibration"},
		{"// [GCODE]BED_MESH_PROFILE LOAD=\"default\"", ""},
		{"B:49.2 /50.0 T0:140.8 /230.0", ""},
		{"// [GCODE]BOX_GO_TO_EXTRUDE_POS", "purge"},
		{"// [GCODE]BOX_NOZZLE_CLEAN", "nozzle_wipe"},
		{"// [GCODE]BED_MESH_CALIBRATE GCODE_FILE='cube.gcode'", "bed_mesh"},
		{"// probe at 30.000,30.000 is z=0.01", "bed_mesh"},
		{"// [GCODE]BED_MESH_PROFILE LOAD=\"default\"", ""},
		{"// cur_temp = 152.91", "cooling_wait"},
		{"// end_temp!", ""},
	}
	c := New("http://x", nil, nil)
	for i, s := range seq {
		c.onGcodeResponse(s.line)
		if got := c.hint().key; got != s.want {
			t.Fatalf("line %d %q: hint %q, want %q", i, s.line, got, s.want)
		}
	}
}

func TestFirstLayerIn(t *testing.T) {
	buf := []byte("\nM73 P0 R393\nSTART_PRINT EXTRUDER_TEMP=230 BED_TEMP=50\nG1 Z.24 F7200\n;LAYER_CHANGE\n;Z:0.24\n")
	got := firstLayerIn(buf, 11669)
	want := int64(11669 + 69)
	if got != want || string(buf[got-11669:got-11669+13]) != ";LAYER_CHANGE" {
		t.Fatalf("got %d want %d", got, want)
	}
	if firstLayerIn([]byte("G1 X1\n"), 0) != -1 {
		t.Fatal("no marker should be -1")
	}
	if firstLayerIn([]byte("x\n;LAYER:0\n"), 10) != 12 {
		t.Fatal("cura marker")
	}
}
