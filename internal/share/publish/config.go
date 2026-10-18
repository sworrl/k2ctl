// Package publish is the printer side of "Share my print status" (docs/share.md): it pairs
// with a k2share relay, and while sharing is on it sends a sanitised status, the toolpath,
// camera pictures and timelapse frames to it, as sealed datagrams and sealed blobs. It
// never listens for anything and never sends what the allow-list leaves out.
package publish

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
)

// Config is share.json: what the dashboard and the app can change, plus the pairing.
type Config struct {
	Enabled         bool   `json:"enabled"`
	RelayHost       string `json:"relay_host"`        // host:port of the feed (UDP and TCP)
	ChannelID       string `json:"channel_id"`        // c_... as in the pairing link
	Key             string `json:"key,omitempty"`     // K_... channel key; never shown by the API
	IncludeCamera   bool   `json:"include_camera"`    // the room behind the printer: off until asked
	IncludeLapse    bool   `json:"include_lapse"`     // timelapse frames
	IncludeModel    bool   `json:"include_model"`     // the toolpath
	StatusIntervalS int    `json:"status_interval_s"` // while printing; idle is 10x this
	CameraIntervalS int    `json:"camera_interval_s"`
	// SigningKey is the printer's Ed25519 private key (base64url, 64 bytes); made on first
	// use and kept here, never sent anywhere. The public half goes out in every hello.
	SigningKey string `json:"signing_key,omitempty"`
}

// Public is what GET /api/share returns: the config without secrets, plus the publisher's
// state.
type Public struct {
	Enabled         bool      `json:"enabled"`
	RelayHost       string    `json:"relay_host"`
	ChannelID       string    `json:"channel_id"`
	HasKey          bool      `json:"has_key"`
	Pubkey          string    `json:"pubkey"` // base64url, for the embed snippet (data-pubkey)
	IncludeCamera   bool      `json:"include_camera"`
	IncludeLapse    bool      `json:"include_lapse"`
	IncludeModel    bool      `json:"include_model"`
	StatusIntervalS int       `json:"status_interval_s"`
	CameraIntervalS int       `json:"camera_interval_s"`
	Running         bool      `json:"running"`
	Transport       string    `json:"transport"` // udp, tcp, or "" before the first contact
	LastPublish     time.Time `json:"last_publish"`
	LastAck         time.Time `json:"last_ack"`
	LastError       string    `json:"last_error"`
	Seq             uint64    `json:"seq"`
	Lost            int       `json:"lost"`
	Job             uint32    `json:"job"`
	Sent            Sent      `json:"sent"`
}

// Sent counts what went out for the current job.
type Sent struct {
	Status int `json:"status"`
	Camera int `json:"camera"`
	Lapse  int `json:"lapse"`
	Path   int `json:"path"`
}

func defaults() Config {
	return Config{IncludeModel: true, IncludeLapse: true, StatusIntervalS: 2, CameraIntervalS: 15}
}

// Store reads and writes share.json (0600) under the state directory.
type Store struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

func OpenStore(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "share.json"), cfg: defaults()}
	b, err := os.ReadFile(s.path)
	if err == nil {
		c := defaults()
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, fmt.Errorf("share.json: %w", err)
		}
		s.cfg = c
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.cfg = clampConfig(s.cfg)
	return s, nil
}

func clampConfig(c Config) Config {
	if c.StatusIntervalS < 1 {
		c.StatusIntervalS = 1
	}
	if c.StatusIntervalS > 60 {
		c.StatusIntervalS = 60
	}
	if c.CameraIntervalS < 5 {
		c.CameraIntervalS = 5
	}
	if c.CameraIntervalS > 600 {
		c.CameraIntervalS = 600
	}
	return c
}

func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Update applies f under the lock and writes the file.
func (s *Store) Update(f func(c *Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	f(&c)
	c = clampConfig(c)
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return s.cfg, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return s.cfg, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return s.cfg, err
	}
	s.cfg = c
	return c, nil
}

// Pair stores a pairing link: relay host, channel id and key. Anything else stays.
func (s *Store) Pair(link string) (Config, error) {
	host, ch, key, err := wire.ParseLink(link)
	if err != nil {
		return s.Get(), err
	}
	return s.Update(func(c *Config) {
		c.RelayHost = host
		c.ChannelID = wire.FormatChannel(ch)
		c.Key = wire.FormatKey(key)
	})
}

// Unpair forgets the relay, the channel and the key, and turns sharing off.
func (s *Store) Unpair() (Config, error) {
	return s.Update(func(c *Config) {
		c.Enabled = false
		c.RelayHost = ""
		c.ChannelID = ""
		c.Key = ""
	})
}

// signingKey returns the printer's Ed25519 key, making one on first use.
func (s *Store) signingKey() (ed25519.PrivateKey, error) {
	c := s.Get()
	if c.SigningKey != "" {
		b, err := base64.RawURLEncoding.DecodeString(c.SigningKey)
		if err == nil && len(b) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(b), nil
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if _, err := s.Update(func(c *Config) { c.SigningKey = base64.RawURLEncoding.EncodeToString(priv) }); err != nil {
		return nil, err
	}
	return priv, nil
}

// Pubkey is the printer's public key as the embed snippet wants it, "" before first use.
func (s *Store) Pubkey() string {
	priv, err := s.signingKey()
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
}
