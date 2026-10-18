// Package config loads /mnt/UDISK/openk2/core.json. Every field has a default, so a missing
// file or a partial file is fine. Unknown keys are an error, to catch typos.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultPath is where the install scripts put the file on the printer.
const DefaultPath = "/mnt/UDISK/openk2/core.json"

type Config struct {
	// Path is where Load read the file from, for Patch; not a key in the file.
	Path      string          `json:"-"`
	Moonraker MoonrakerConfig `json:"moonraker"`
	// KlippyUDS is Klipper's API socket. k2core uses it only for the few Klipper endpoints
	// Moonraker doesn't expose (filament_conflict_check and the pause_resume ones).
	KlippyUDS string        `json:"klippy_uds"`
	Paths     PathsConfig   `json:"paths"`
	Print     PrintConfig   `json:"print"`
	Safety    SafetyConfig  `json:"safety"`
	Faults    FaultsConfig  `json:"faults"`
	Wifi      WifiConfig    `json:"wifi"`
	NTP       NTPConfig     `json:"ntp"`
	System    SystemConfig  `json:"system"`
	Sound     SoundConfig   `json:"sound"`
	Light     LightConfig   `json:"light"`
	CFS       CFSConfig     `json:"cfs"`
	Unclog    UnclogConfig  `json:"unclog"`
	DevSock   DevSockConfig `json:"devsock"`
	Log       LogConfig     `json:"log"`
	// Feedwatch is the feed watchdog (feedwatch.go, internal/feedwatch).
	Feedwatch FeedwatchConfig `json:"feedwatch"`
}

type MoonrakerConfig struct {
	URL    string `json:"url"`
	APIKey string `json:"api_key"`
	// ReconnectMaxS caps the reconnect backoff.
	ReconnectMaxS int `json:"reconnect_max_s"`
	// CallTimeoutS bounds normal calls. Gcode scripts use print.step_timeout_s instead.
	CallTimeoutS int `json:"call_timeout_s"`
}

type PathsConfig struct {
	Gcodes      string `json:"gcodes"`
	StateDir    string `json:"state_dir"`
	LogDir      string `json:"log_dir"`
	PrinterLogs string `json:"printer_logs"`
	MCUVersion  string `json:"mcu_version"`
}

// PA is a pressure advance entry used by the stock-mode pressure_advance step.
type PA struct {
	Advance    float64 `json:"advance"`
	SmoothTime float64 `json:"smooth_time"`
}

type PrintConfig struct {
	// Mode "macro": k2core runs checks, CFS and resets, the file's START_PRINT does homing,
	// Z reference, cleaning and heating. Mode "stock": k2core runs the full stock sequence.
	Mode string   `json:"mode"`
	Skip []string `json:"skip"`
	// RequireStartPrint blocks files with no START_PRINT and no G28 before the first move.
	RequireStartPrint bool `json:"require_start_print"`
	// ModelMatch: the file's printer_model must contain one of these (case-insensitive).
	// Empty list turns the check off.
	ModelMatch     []string `json:"model_match"`
	MaxHeightMM    float64  `json:"max_height_mm"`
	MaxBedC        float64  `json:"max_bed_c"`
	MaxExtruderC   float64  `json:"max_extruder_c"`
	MaxChamberC    float64  `json:"max_chamber_c"`
	NozzleDiameter float64  `json:"nozzle_diameter"`
	// AllowMaterialMismatch turns material mismatches into warnings.
	AllowMaterialMismatch bool `json:"allow_material_mismatch"`
	// CFS "auto" (use it when a unit is connected), "on", "off" (external rack).
	CFS string `json:"cfs"`
	// BedMesh adds the regional mesh step in stock mode (off: the saved mesh is used).
	BedMesh         bool          `json:"bed_mesh"`
	PressureAdvance map[string]PA `json:"pressure_advance"`
	// HookMacro is the renamed SDCARD_PRINT_FILE when the hook macro is installed.
	HookMacro    string `json:"hook_macro"`
	StepTimeoutS int    `json:"step_timeout_s"`
	// EndpointTimeoutS bounds each Klipper API endpoint call (pause_resume/*,
	// filament_conflict_check, platform_board_state_get).
	EndpointTimeoutS int `json:"endpoint_timeout_s"`
	// Observe runs the read-only checks on prints started by other Moonraker clients.
	Observe bool `json:"observe"`
	// OnProblem is what happens when an observed job fails a blocking check:
	// "warn", "pause" or "cancel".
	OnProblem string `json:"on_problem"`
	// EmptyHeadPause pauses a print k2core did not start when the CFS is on, the toolhead
	// sensor reads empty and the file extrudes before any T<n> (fault 9010), and offers
	// k2core_print_load_resume. Never acts while the toolhead holds filament.
	EmptyHeadPause bool `json:"empty_head_pause"`
}

type SafetyConfig struct {
	HeatersOffAfterCancelS int `json:"heaters_off_after_cancel_s"`
	IdleHeaterTimeoutMin   int `json:"idle_heater_timeout_min"`
	PausedHeaterTimeoutMin int `json:"paused_heater_timeout_min"`
	// PowerLossResume enables k2core_power_loss resume. Off until verified on a printer.
	PowerLossResume bool `json:"power_loss_resume"`
}

type FaultsConfig struct {
	HistoryMax int `json:"history_max"`
	// PauseIfNotPaused lists fault keys ("key784") for which k2core pauses the print when
	// Klipper hasn't paused by itself within PauseWaitS. Empty by default: stock leaves
	// pausing to Klipper.
	PauseIfNotPaused []string `json:"pause_if_not_paused"`
	PauseWaitS       int      `json:"pause_wait_s"`
}

type WifiConfig struct {
	Enabled bool   `json:"enabled"`
	Iface   string `json:"iface"`
	// CtrlDir is wpa_supplicant's ctrl_interface directory; the socket is <CtrlDir>/<Iface>.
	CtrlDir string `json:"ctrl_dir"`
	// LocalDir is where k2core binds its reply socket for each control command.
	LocalDir        string `json:"local_dir"`
	SupplicantConf  string `json:"supplicant_conf"`
	StartSupplicant bool   `json:"start_supplicant"`
	WpaSupplicant   string `json:"wpa_supplicant"`
	Udhcpc          string `json:"udhcpc"`
}

type NTPConfig struct {
	Manage  bool     `json:"manage"`
	Servers []string `json:"servers"`
}

type SystemConfig struct {
	AllowLocalUpdate bool     `json:"allow_local_update"`
	UpdateScript     string   `json:"update_script"`
	UpdateDirs       []string `json:"update_dirs"`
	LogArchivesKeep  int      `json:"log_archives_keep"`
}

// CFSConfig sets CFS load and unload (stock BOX_LOAD_MATERIAL_* steps, BOX_QUIT_MATERIAL).
type CFSConfig struct {
	LoadUnloadEnabled bool `json:"load_unload_enabled"`
	// StepTimeoutS bounds each load/unload gcode step (they heat and move the toolhead).
	StepTimeoutS int `json:"step_timeout_s"`
}

// LightConfig sets the chamber light fades (SET_PIN PIN=LED steps, timed by k2core).
type LightConfig struct {
	// Transport for fade steps: "http" posts each step to Moonraker's /printer/gcode/script
	// (k2ctl's path, measured smooth), "ws" uses printer.gcode.script on the agent socket.
	Transport string `json:"transport"`
	// Readback queries output_pin LED after every step and logs it (debug).
	Readback  bool    `json:"readback"`
	RampMS    int     `json:"ramp_ms"`
	StepsPerS float64 `json:"steps_per_s"`
	Gamma     float64 `json:"gamma"`
	// IdleOffMin fades the light off after this many minutes on while no print is running or
	// paused. 0 disables.
	IdleOffMin int `json:"idle_off_min"`
}

type SoundConfig struct {
	Enabled    bool   `json:"enabled"`
	BeepScript string `json:"beep_script"`
	OnFault    bool   `json:"on_fault"`
	OnComplete bool   `json:"on_complete"`
	// CompleteTune is played instead of the plain beep when a print finishes: a preset name
	// (sysinfo.Tunes: done, zarathustra, axelf, boingo, ode, tetris, granvals, williamtell,
	// charge, encounters, wahwah) or notes as "E6:90 G6:90 R:60 C7:200" (sysinfo.ParseTune).
	// Empty means the beep.
	CompleteTune string `json:"complete_tune"`
	// TuneShift: "auto" moves a tune by whole octaves into the buzzer's clear band (about
	// 1.8 to 4.8 kHz; a piezo is thin below it), a number is a fixed shift in semitones.
	TuneShift string `json:"tune_shift"`
	// TuneTempo scales every tune's speed: 1 as written, 1.25 a quarter faster.
	TuneTempo float64 `json:"tune_tempo"`
	// TuneVolume is the PWM duty cycle in percent, 1..50: 50 is the loudest, 10 is quiet.
	TuneVolume int `json:"tune_volume"`
	// StartTune plays when a print starts (OnStart), FaultTune on a fault instead of the
	// beep (OnFault). Preset names or notes; "random" and "random:alert" pick one.
	OnStart   bool   `json:"on_start"`
	StartTune string `json:"start_tune"`
	FaultTune string `json:"fault_tune"`
	// LoadTune plays when a filament load (k2core_cfs_action load, CFS bay or spool holder)
	// finishes well (OnLoad).
	OnLoad   bool   `json:"on_load"`
	LoadTune string `json:"load_tune"`
	// UnclogTune plays when a heat-and-unclog routine starts (pull out, purge, cold pull,
	// cut, cool down), never for plain heat or jog commands. "" plays nothing.
	UnclogTune string `json:"unclog_tune"`
}

// UnclogMaterial is one heat-and-unclog preset: the hot temperature (pull out, purge, the
// first half of a cold pull), the cold-pull temperature (0: no cold pull for this material)
// and the slow extrude speed used by the purge.
type UnclogMaterial struct {
	Name    string  `json:"name"`
	HotC    float64 `json:"hot_c"`
	PullC   float64 `json:"pull_c"`
	SlowMMS float64 `json:"slow_mm_s"`
}

// UnclogConfig sets the heat-and-unclog mode (STATUS.md change request 2026-10-17).
type UnclogConfig struct {
	// IdleOffMin turns the nozzle off when it was heated through the unclog methods and
	// nothing was commanded or answered for this long. 0 disables (the general idle heater
	// timeout still runs).
	IdleOffMin int `json:"idle_off_min"`
	// MinExtrudeC mirrors Klipper's extruder min_extrude_temp: jogs are refused below it.
	MinExtrudeC float64 `json:"min_extrude_c"`
	// SegmentS caps one extruder segment's duration; a stop takes effect after the
	// segment that is running.
	SegmentS float64 `json:"segment_s"`
	// Pull out: push PullPushMM, then retract at PullSpeedMMS until PullAfterClearMM past the
	// point where the toolhead sensor cleared, or PullMaxMM in all.
	PullPushMM       float64 `json:"pull_push_mm"`
	PullSpeedMMS     float64 `json:"pull_speed_mm_s"`
	PullAfterClearMM float64 `json:"pull_after_clear_mm"`
	PullMaxMM        float64 `json:"pull_max_mm"`
	// SlipMM: when the toolhead sensor still sees filament after this much retract in one
	// pull pass, the gears are turning without moving the filament (wound or chewed): pull
	// out stops and reports "extruder slipping". 0 disables the check.
	SlipMM float64 `json:"slip_mm"`
	// UnlockWarnC: Unlock head (M84) warns when the nozzle is at or above this.
	UnlockWarnC float64 `json:"unlock_warn_c"`
	// PurgeMM is the purge length when the caller gives none.
	PurgeMM float64 `json:"purge_mm"`
	// Cold pull: push ColdPushMM hot, cool to the material's pull_c, retract ColdPullMM at
	// ColdPullSpeedMMS. ColdPullMove "force_move" retracts with FORCE_MOVE (an E move below
	// min_extrude_temp is refused by Klipper); if Klipper refuses FORCE_MOVE, or with
	// "motor_off", the extruder motor is released and the user pulls by hand.
	ColdPushMM       float64 `json:"cold_push_mm"`
	ColdPullMM       float64 `json:"cold_pull_mm"`
	ColdPullSpeedMMS float64 `json:"cold_pull_speed_mm_s"`
	ColdPullMove     string  `json:"cold_pull_move"`
	// CoolDownC: cool down ends (part fan off) below this nozzle temperature.
	CoolDownC float64 `json:"cool_down_c"`
	// Wait limits for heating and cooling steps.
	HeatTimeoutS int `json:"heat_timeout_s"`
	CoolTimeoutS int `json:"cool_timeout_s"`
	// Access position: head to AccessX/AccessY, bed lowered to at least AccessZ.
	AccessX   float64          `json:"access_x"`
	AccessY   float64          `json:"access_y"`
	AccessZ   float64          `json:"access_z"`
	Materials []UnclogMaterial `json:"materials"`
}

// Material finds a preset by name (case-insensitive).
func (u UnclogConfig) Material(name string) (UnclogMaterial, bool) {
	for _, m := range u.Materials {
		if strings.EqualFold(m.Name, strings.TrimSpace(name)) {
			return m, true
		}
	}
	return UnclogMaterial{}, false
}

// DefaultUnclogMaterials are the owner's table from the change request.
func DefaultUnclogMaterials() []UnclogMaterial {
	return []UnclogMaterial{
		{Name: "PLA", HotC: 210, PullC: 90, SlowMMS: 2},
		{Name: "PETG", HotC: 240, PullC: 110, SlowMMS: 2},
		{Name: "ABS/ASA", HotC: 250, PullC: 130, SlowMMS: 2},
		{Name: "PC", HotC: 270, PullC: 150, SlowMMS: 1.5},
		{Name: "Nylon", HotC: 250, PullC: 140, SlowMMS: 1.5},
		// TPU stretches: no cold pull, use pull out. 2 mm3/s is under 1 mm/s of filament.
		{Name: "TPU", HotC: 230, PullC: 0, SlowMMS: 0.8},
	}
}

// ValidateMaterial checks one preset against the nozzle limit.
func ValidateMaterial(m UnclogMaterial, minC, maxC float64) error {
	if strings.TrimSpace(m.Name) == "" || len(m.Name) > 16 {
		return errors.New("name must be 1..16 characters")
	}
	if m.HotC < minC || m.HotC > maxC {
		return fmt.Errorf("%s: hot_c must be %.0f..%.0f", m.Name, minC, maxC)
	}
	if m.PullC != 0 && (m.PullC < 40 || m.PullC >= m.HotC) {
		return fmt.Errorf("%s: pull_c must be 0 (no cold pull) or 40..hot_c", m.Name)
	}
	if m.SlowMMS < 0.5 || m.SlowMMS > 8 {
		return fmt.Errorf("%s: slow_mm_s must be 0.5..8", m.Name)
	}
	return nil
}

type DevSockConfig struct {
	Enabled        bool   `json:"enabled"`
	Bind           string `json:"bind"`
	WSPort         int    `json:"ws_port"`
	HTTPPort       int    `json:"http_port"`
	LANOnly        bool   `json:"lan_only"`
	RequireConfirm bool   `json:"require_confirm"`
	ConfirmTimeout int    `json:"confirm_timeout_s"`
	// ExposeIdentity puts the real serial and MAC in /info. Off: placeholders.
	ExposeIdentity bool `json:"expose_identity"`
	AllowUpload    bool `json:"allow_upload"`
	// AllowPrintStart lets Creality Print's "send and print" (colorMatch, multiColorPrint,
	// opGcodeFile printprt:) start a file through k2core's own print start and checks.
	AllowPrintStart bool `json:"allow_print_start"`
}

type LogConfig struct {
	File     string `json:"file"`
	MaxBytes int64  `json:"max_bytes"`
	Debug    bool   `json:"debug"`
}

// Default returns the documented defaults (DESIGN.md "Configuration").
func Default() *Config {
	return &Config{
		Moonraker: MoonrakerConfig{
			URL:           "ws://127.0.0.1:7125/websocket",
			ReconnectMaxS: 30,
			CallTimeoutS:  30,
		},
		KlippyUDS: "/tmp/klippy_uds",
		Paths: PathsConfig{
			Gcodes:      "/mnt/UDISK/printer_data/gcodes",
			StateDir:    "/mnt/UDISK/openk2/state",
			LogDir:      "/mnt/UDISK/openk2/logs",
			PrinterLogs: "/mnt/UDISK/printer_data/logs",
			MCUVersion:  "/tmp/.mcu_version",
		},
		Print: PrintConfig{
			Mode:              "macro",
			Skip:              []string{},
			RequireStartPrint: true,
			ModelMatch:        []string{"K2", "F021"},
			MaxHeightMM:       270,
			MaxBedC:           115,
			MaxExtruderC:      350,
			MaxChamberC:       60,
			CFS:               "auto",
			PressureAdvance:   map[string]PA{},
			HookMacro:         "_K2CORE_SDCARD_PRINT_FILE",
			StepTimeoutS:      1800,
			EndpointTimeoutS:  10,
			Observe:           true,
			OnProblem:         "pause",
			EmptyHeadPause:    true,
		},
		Safety: SafetyConfig{
			HeatersOffAfterCancelS: 60,
			IdleHeaterTimeoutMin:   30,
			PausedHeaterTimeoutMin: 60,
		},
		Faults: FaultsConfig{
			HistoryMax:       200,
			PauseIfNotPaused: []string{},
			PauseWaitS:       10,
		},
		Wifi: WifiConfig{
			Enabled:         true,
			Iface:           "wlan0",
			CtrlDir:         "/etc/wifi/wpa_supplicant/sockets",
			LocalDir:        "/tmp",
			SupplicantConf:  "/etc/wifi/wpa_supplicant/wpa_supplicant.conf",
			StartSupplicant: false,
			WpaSupplicant:   "wpa_supplicant",
			Udhcpc:          "udhcpc",
		},
		NTP: NTPConfig{
			Manage:  false,
			Servers: []string{"0.openwrt.pool.ntp.org", "1.openwrt.pool.ntp.org"},
		},
		System: SystemConfig{
			UpdateScript:    "/etc/ota_bin/local_ota_update.sh",
			UpdateDirs:      []string{"/mnt/exUDISK", "/mnt/UDISK/openk2/update"},
			LogArchivesKeep: 5,
		},
		Sound: SoundConfig{
			Enabled:      true,
			BeepScript:   "/usr/bin/beep.sh",
			OnFault:      true,
			OnComplete:   true,
			CompleteTune: "done", // a preset; see SoundConfig
			// one octave up: on the K2's piezo the written pitch was thin and two octaves up
			// was shrill; the owner picked this by ear on 2026-10-17
			TuneShift:  "12",
			TuneTempo:  1.05,
			TuneVolume: 50,
			OnStart:    true,
			StartTune:  "charge",
			FaultTune:  "wahwah",
			OnLoad:     true,
			LoadTune:   "caissons",
			UnclogTune: "taps",
		},
		Light: LightConfig{Transport: "http", RampMS: 800, StepsPerS: 25, Gamma: 2.2, IdleOffMin: 10},
		CFS:   CFSConfig{LoadUnloadEnabled: true, StepTimeoutS: 300},
		// feed watchdog defaults: feedwatch.go
		Feedwatch: DefaultFeedwatch(),
		Unclog: UnclogConfig{
			IdleOffMin: 15, MinExtrudeC: 170, SegmentS: 5,
			PullPushMM: 5, PullSpeedMMS: 2, PullAfterClearMM: 30, PullMaxMM: 150, SlipMM: 60, UnlockWarnC: 50,
			PurgeMM: 50, ColdPushMM: 10, ColdPullMM: 50, ColdPullSpeedMMS: 5, ColdPullMove: "force_move",
			CoolDownC: 60, HeatTimeoutS: 600, CoolTimeoutS: 1200,
			AccessX: 130, AccessY: 10, AccessZ: 100,
			Materials: DefaultUnclogMaterials(),
		},
		DevSock: DevSockConfig{
			Enabled:        true,
			Bind:           "0.0.0.0",
			WSPort:         9999,
			HTTPPort:       80,
			LANOnly:        true,
			RequireConfirm: true,
			ConfirmTimeout: 60,
			AllowUpload:    true,
			// Creality Print uploads a file, then starts it over the device socket. The start
			// goes through k2core_print_start, so the same checks apply as from the screen.
			AllowPrintStart: true,
			// Creality Print and k2ctl's dashboard read the serial from /info to match the printer
			// they found, so the real identity is served on the LAN (the handler still limits it to
			// loopback and private addresses).
			ExposeIdentity: true,
		},
		Log: LogConfig{
			File:     "/mnt/UDISK/openk2/logs/k2core.log",
			MaxBytes: 2 << 20,
		},
	}
}

// Patch changes keys in the file at path and writes it back atomically, keeping everything
// else as the owner wrote it (only the keys they set are in the file; the rest are defaults).
// section is a top-level object such as "sound"; values replace keys in it. The caller
// validates the values first and updates its own in-memory Config.
func Patch(path, section string, values map[string]any) error {
	m := map[string]any{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	sec, _ := m[section].(map[string]any)
	if sec == nil {
		sec = map[string]any{}
	}
	for k, v := range values {
		sec[k] = v
	}
	m[section] = sec
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Load reads path over the defaults. A missing file returns the defaults and no error.
func Load(path string) (*Config, error) {
	c := Default()
	c.Path = path
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate checks the values that would make k2core behave unsafely or not at all.
func (c *Config) Validate() error {
	switch c.Print.Mode {
	case "macro", "stock":
	default:
		return fmt.Errorf("print.mode must be \"macro\" or \"stock\", got %q", c.Print.Mode)
	}
	switch c.Print.CFS {
	case "auto", "on", "off":
	default:
		return fmt.Errorf("print.cfs must be auto, on or off, got %q", c.Print.CFS)
	}
	switch c.Print.OnProblem {
	case "warn", "pause", "cancel":
	default:
		return fmt.Errorf("print.on_problem must be warn, pause or cancel, got %q", c.Print.OnProblem)
	}
	if c.Print.StepTimeoutS <= 0 {
		return errors.New("print.step_timeout_s must be > 0")
	}
	if strings.ContainsAny(c.Print.HookMacro, " \n'\"") || c.Print.HookMacro == "" {
		return errors.New("print.hook_macro must be one word")
	}
	if c.Safety.HeatersOffAfterCancelS < 0 || c.Safety.IdleHeaterTimeoutMin < 0 || c.Safety.PausedHeaterTimeoutMin < 0 {
		return errors.New("safety timeouts must be >= 0")
	}
	if c.Light.RampMS < 0 || c.Light.RampMS > 10000 || c.Light.StepsPerS < 1 || c.Light.StepsPerS > 50 || c.Light.Gamma < 1 || c.Light.Gamma > 4 {
		return errors.New("light: ramp_ms 0..10000, steps_per_s 1..50, gamma 1..4")
	}
	if c.Light.IdleOffMin < 0 || c.Light.IdleOffMin > 1440 {
		return errors.New("light.idle_off_min must be 0..1440 (0 disables)")
	}
	if c.Print.EndpointTimeoutS < 1 || c.Print.EndpointTimeoutS > 120 {
		return errors.New("print.endpoint_timeout_s must be 1..120")
	}
	if c.Light.Transport != "http" && c.Light.Transport != "ws" {
		return errors.New("light.transport must be http or ws")
	}
	if c.CFS.StepTimeoutS < 30 || c.CFS.StepTimeoutS > 1800 {
		return errors.New("cfs.step_timeout_s must be 30..1800")
	}
	if err := c.Feedwatch.validate(); err != nil {
		return err
	}
	if err := c.Unclog.validate(c.Print.MaxExtruderC); err != nil {
		return err
	}
	if c.Moonraker.CallTimeoutS <= 0 {
		c.Moonraker.CallTimeoutS = 30
	}
	if c.Moonraker.ReconnectMaxS <= 0 {
		c.Moonraker.ReconnectMaxS = 30
	}
	return nil
}

// Redacted returns a copy safe to hand to clients.
func (c *Config) Redacted() *Config {
	cp := *c
	if cp.Moonraker.APIKey != "" {
		cp.Moonraker.APIKey = "<set>"
	}
	return &cp
}

func (u *UnclogConfig) validate(maxC float64) error {
	if u.IdleOffMin < 0 || u.IdleOffMin > 240 {
		return errors.New("unclog.idle_off_min must be 0..240 (0 disables)")
	}
	if u.MinExtrudeC < 100 || u.MinExtrudeC > 300 {
		return errors.New("unclog.min_extrude_c must be 100..300")
	}
	if u.SegmentS < 0.5 || u.SegmentS > 5 {
		return errors.New("unclog.segment_s must be 0.5..5")
	}
	for name, v := range map[string]float64{"pull_push_mm": u.PullPushMM, "pull_after_clear_mm": u.PullAfterClearMM,
		"pull_max_mm": u.PullMaxMM, "purge_mm": u.PurgeMM, "cold_push_mm": u.ColdPushMM, "cold_pull_mm": u.ColdPullMM,
		"slip_mm": u.SlipMM} {
		if v < 0 || v > 150 {
			return fmt.Errorf("unclog.%s must be 0..150", name)
		}
	}
	for name, v := range map[string]float64{"pull_speed_mm_s": u.PullSpeedMMS, "cold_pull_speed_mm_s": u.ColdPullSpeedMMS} {
		if v < 0.5 || v > 8 {
			return fmt.Errorf("unclog.%s must be 0.5..8", name)
		}
	}
	if u.ColdPullMove != "force_move" && u.ColdPullMove != "motor_off" {
		return errors.New("unclog.cold_pull_move must be force_move or motor_off")
	}
	if u.CoolDownC < 30 || u.CoolDownC > 150 || u.HeatTimeoutS < 30 || u.CoolTimeoutS < 30 {
		return errors.New("unclog: cool_down_c 30..150, heat_timeout_s and cool_timeout_s at least 30")
	}
	if u.UnlockWarnC < 30 || u.UnlockWarnC > 150 {
		return errors.New("unclog.unlock_warn_c must be 30..150")
	}
	if u.AccessZ < 0 || u.AccessZ > 270 || u.AccessX < 0 || u.AccessY < 0 || u.AccessX > 400 || u.AccessY > 400 {
		return errors.New("unclog: access_x/access_y 0..400, access_z 0..270")
	}
	seen := map[string]bool{}
	for _, m := range u.Materials {
		if err := ValidateMaterial(m, u.MinExtrudeC, maxC); err != nil {
			return fmt.Errorf("unclog.materials: %w", err)
		}
		k := strings.ToLower(m.Name)
		if seen[k] {
			return fmt.Errorf("unclog.materials: %s twice", m.Name)
		}
		seen[k] = true
	}
	return nil
}
