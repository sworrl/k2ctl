// Package eye is k2eye: a token-gated API and MCP server that lets AI agents (Claude Code,
// Antigravity, anything that speaks MCP or HTTP) see the K2's camera and judge the print,
// plus a watcher that runs the checks on its own during a print.
//
// It runs on a computer next to the printer, not on the printer: model API keys and CLI
// logins stay off the printer, and ffmpeg (for live WebRTC frames) is not available there.
package eye

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sworrl/k2ctl/internal/vision/llm"
)

// Config is ~/.config/k2eye/config.json.
type Config struct {
	Printer string `json:"printer"`            // printer IP or host
	K2ctl   string `json:"k2ctl"`              // k2ctl base URL, default http://<printer>:8085
	Listen  string `json:"listen"`             // default 127.0.0.1:8090 (this machine only)
	TLSCert string `json:"tls_cert,omitempty"` // serve HTTPS when both are set
	TLSKey  string `json:"tls_key,omitempty"`
	FFmpeg  string `json:"ffmpeg,omitempty"` // "" = look on PATH; "off" = printer captures only
	// SnapshotURL is the camera service's plain JPEG snapshot, tried first (3 s timeout).
	// "" = http://<printer>:8000/snapshot.jpg, "off" = skip it.
	SnapshotURL string                `json:"snapshot_url,omitempty"`
	Width       int                   `json:"frame_width"` // stills are scaled to this width, default 1280
	Default     []string              `json:"default_providers"`
	Policy      string                `json:"policy"` // any | all, for several providers at once
	Provider    map[string]llm.Config `json:"providers"`
	Watch       WatchConfig           `json:"watch"`
	Feed        FeedConfig            `json:"feed"`
	Limits      Limits                `json:"limits"`

	dir string
}

// WatchConfig drives the background checks during a print.
type WatchConfig struct {
	Enabled       bool     `json:"enabled"`
	IntervalS     int      `json:"interval_s"`           // between "print" checks, default 180
	Providers     []string `json:"providers"`            // default: default_providers
	Policy        string   `json:"policy"`               // default "all"
	FirstLayer    bool     `json:"first_layer"`          // one first_layer check at layer 2, default true
	PauseOnFail   bool     `json:"pause_on_fail"`        // pause the print through k2ctl
	FailStreak    int      `json:"fail_streak"`          // consecutive fails before pausing, default 2
	MinConfidence float64  `json:"min_confidence"`       // a fail below this counts as warn, default 0.7
	Notify        bool     `json:"notify"`               // desktop notification on warn/fail
	KeepFrames    int      `json:"keep_frames"`          // warn/fail frames kept on disk, default 200
	NotifyCmd     string   `json:"notify_cmd,omitempty"` // custom notifier, gets the message as $1
}

// FeedConfig drives the extrusion check that posts camera verdicts to k2core's feed
// watchdog (detector D5). It only ever posts evidence; it never pauses anything.
type FeedConfig struct {
	Enabled     bool     `json:"enabled"`               // default false
	IntervalS   int      `json:"interval_s"`            // between checks while printing, default 90
	PairGapS    int      `json:"pair_gap_s"`            // seconds between the two frames compared, default 5
	Providers   []string `json:"providers"`             // default: watch.providers
	K2core      string   `json:"k2core"`                // Moonraker base URL, default http://<printer>:7125
	Method      string   `json:"method"`                // default k2core_feed_evidence
	Agent       string   `json:"agent"`                 // default k2core
	APIKeyEnv   string   `json:"api_key_env,omitempty"` // env var with a Moonraker API key, if it wants one
	FullLayer   int      `json:"full_confidence_layer"` // confidence is capped low until this layer, default 10
	PostUnknown bool     `json:"post_unknown"`          // also post "unknown" verdicts (confidence 0), default true
}

// Limits protects paid model calls from a runaway client.
type Limits struct {
	AnalyzePerHour int `json:"analyze_per_hour"` // per token, default 60
}

// Dir is the config directory (~/.config/k2eye unless K2EYE_DIR is set).
func Dir() string {
	if d := os.Getenv("K2EYE_DIR"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config", "k2eye")
}

// Defaults is the starting config: both CLIs and a local model slot, nothing that spends
// money until it is asked to, the watcher off.
func Defaults() Config {
	return Config{
		Listen:  "127.0.0.1:8090",
		Width:   1280,
		Default: []string{"claude"},
		Policy:  "all",
		Provider: map[string]llm.Config{
			"claude":     {Kind: "claude-cli", Model: "haiku"},
			"gemini":     {Kind: "agy-cli", Model: "gemini-3.8-flash-low"},
			"claude-api": {Kind: "anthropic", Model: "claude-haiku-5-5", KeyEnv: "ANTHROPIC_API_KEY"},
			"gemini-api": {Kind: "gemini", Model: "gemini-flash-latest", KeyEnv: "GEMINI_API_KEY"},
			"local":      {Kind: "openai", BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen2.5vl:7b"},
		},
		Watch: WatchConfig{IntervalS: 180, Policy: "all", FirstLayer: true, FailStreak: 2,
			MinConfidence: 0.7, Notify: true, KeepFrames: 200},
		Feed: FeedConfig{IntervalS: 90, PairGapS: 5, Method: "k2core_feed_evidence", Agent: "k2core",
			FullLayer: 10, PostUnknown: true},
		Limits: Limits{AnalyzePerHour: 60},
	}
}

// Load reads the config, filling gaps from Defaults.
func Load(dir string) (*Config, error) {
	c := Defaults()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, fmt.Errorf("%w (run: k2eye init -printer <ip>)", err)
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("config.json: %w", err)
	}
	c.dir = dir
	if c.Printer == "" {
		return nil, errors.New("config.json: printer is not set")
	}
	if c.K2ctl == "" {
		c.K2ctl = "http://" + c.Printer + ":8085"
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8090"
	}
	if c.Width <= 0 {
		c.Width = 1280
	}
	if c.Policy == "" {
		c.Policy = "all"
	}
	w := &c.Watch
	if w.IntervalS < 30 {
		w.IntervalS = 180
	}
	if len(w.Providers) == 0 {
		w.Providers = c.Default
	}
	if w.Policy == "" {
		w.Policy = c.Policy
	}
	if w.FailStreak < 1 {
		w.FailStreak = 2
	}
	if w.MinConfidence <= 0 {
		w.MinConfidence = 0.7
	}
	if w.KeepFrames <= 0 {
		w.KeepFrames = 200
	}
	f := &c.Feed
	if f.IntervalS < 30 {
		f.IntervalS = 90
	}
	if f.PairGapS < 0 || f.PairGapS > 30 {
		f.PairGapS = 5
	}
	if len(f.Providers) == 0 {
		f.Providers = w.Providers
	}
	if f.K2core == "" {
		f.K2core = "http://" + c.Printer + ":7125"
	}
	if f.Method == "" {
		f.Method = "k2core_feed_evidence"
	}
	if f.Agent == "" {
		f.Agent = "k2core"
	}
	if f.FullLayer < 1 {
		f.FullLayer = 10
	}
	if c.Limits.AnalyzePerHour <= 0 {
		c.Limits.AnalyzePerHour = 60
	}
	for name := range c.Provider {
		if _, err := llm.New(c.Provider[name]); err != nil {
			return nil, fmt.Errorf("provider %s: %w", name, err)
		}
	}
	return &c, nil
}

// Save writes the config back (0600: it may name key commands).
func (c *Config) Save() error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(c.dir, "config.json"), append(b, '\n'))
}

// SetDir sets where Save writes.
func (c *Config) SetDir(d string) { c.dir = d }

func writePrivate(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
