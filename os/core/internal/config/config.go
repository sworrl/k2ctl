// Package config loads /mnt/UDISK/openk2/core.json. Every field has a default, so a missing
// file or a partial file is fine. Unknown keys are an error, to catch typos.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// DefaultPath is where the install scripts put the file on the printer.
const DefaultPath = "/mnt/UDISK/openk2/core.json"

type Config struct {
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
	DevSock   DevSockConfig `json:"devsock"`
	Log       LogConfig     `json:"log"`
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
			Enabled:    true,
			BeepScript: "/usr/bin/beep.sh",
			OnFault:    true,
			OnComplete: true,
		},
		Light: LightConfig{Transport: "http", RampMS: 800, StepsPerS: 25, Gamma: 2.2, IdleOffMin: 10},
		CFS:   CFSConfig{LoadUnloadEnabled: true, StepTimeoutS: 300},
		DevSock: DevSockConfig{
			Enabled:        true,
			Bind:           "0.0.0.0",
			WSPort:         9999,
			HTTPPort:       80,
			LANOnly:        true,
			RequireConfirm: true,
			ConfirmTimeout: 60,
			AllowUpload:    true,
		},
		Log: LogConfig{
			File:     "/mnt/UDISK/openk2/logs/k2core.log",
			MaxBytes: 2 << 20,
		},
	}
}

// Load reads path over the defaults. A missing file returns the defaults and no error.
func Load(path string) (*Config, error) {
	c := Default()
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
