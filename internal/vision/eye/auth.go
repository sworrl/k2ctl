package eye

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Scopes. A token gets only what it needs:
//
//	view     camera frames, printer status, past verdicts
//	analyze  run vision models (costs money or CLI quota)
//	control  pause the print, change the watcher
var knownScopes = map[string]bool{"view": true, "analyze": true, "control": true}

// Token is one stored client credential. Only the SHA-256 of the secret is kept.
type Token struct {
	Name    string    `json:"name"`
	Hash    string    `json:"hash"`
	Scopes  []string  `json:"scopes"`
	Created time.Time `json:"created"`
}

func (t Token) has(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Tokens is tokens.json (0600) in the config dir.
type Tokens struct {
	path string
	mu   sync.Mutex
	list []Token
	hits map[string][]time.Time // analyze calls per token name, for the hourly limit
}

func LoadTokens(dir string) (*Tokens, error) {
	t := &Tokens{path: filepath.Join(dir, "tokens.json"), hits: map[string][]time.Time{}}
	b, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(t.path); err == nil && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is readable by others; chmod 600 it", t.path)
	}
	return t, json.Unmarshal(b, &t.list)
}

func hashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Add creates a token and returns its secret. The secret is shown once and never stored.
func (t *Tokens) Add(name string, scopes []string) (string, error) {
	if name == "" || strings.ContainsAny(name, " \t\n") {
		return "", errors.New("token name must be one word")
	}
	for _, s := range scopes {
		if !knownScopes[s] {
			return "", fmt.Errorf("unknown scope %q (view, analyze, control)", s)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.list {
		if x.Name == name {
			return "", fmt.Errorf("token %q exists; revoke it first", name)
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	secret := "k2e_" + base64.RawURLEncoding.EncodeToString(raw)
	sort.Strings(scopes)
	t.list = append(t.list, Token{Name: name, Hash: hashSecret(secret), Scopes: scopes, Created: time.Now().UTC()})
	return secret, t.save()
}

// Revoke deletes a token by name.
func (t *Tokens) Revoke(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, x := range t.list {
		if x.Name == name {
			t.list = append(t.list[:i], t.list[i+1:]...)
			return t.save()
		}
	}
	return fmt.Errorf("no token %q", name)
}

// List returns the tokens without hashes.
func (t *Tokens) List() []Token {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Token, len(t.list))
	for i, x := range t.list {
		x.Hash = ""
		out[i] = x
	}
	return out
}

func (t *Tokens) save() error {
	b, _ := json.MarshalIndent(t.list, "", "  ")
	return writePrivate(t.path, append(b, '\n'))
}

// Check finds the token for a presented secret. Every stored hash is compared in constant
// time so the answer does not leak which prefix matched.
func (t *Tokens) Check(secret string) (Token, bool) {
	if !strings.HasPrefix(secret, "k2e_") {
		return Token{}, false
	}
	h := []byte(hashSecret(secret))
	t.mu.Lock()
	defer t.mu.Unlock()
	var found Token
	ok := false
	for _, x := range t.list {
		if subtle.ConstantTimeCompare(h, []byte(x.Hash)) == 1 {
			found, ok = x, true
		}
	}
	return found, ok
}

// Allow counts one analyze call against the token's hourly limit.
func (t *Tokens) Allow(name string, perHour int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cut := time.Now().Add(-time.Hour)
	h := t.hits[name][:0]
	for _, at := range t.hits[name] {
		if at.After(cut) {
			h = append(h, at)
		}
	}
	if len(h) >= perHour {
		t.hits[name] = h
		return false
	}
	t.hits[name] = append(h, time.Now())
	return true
}

// bearer pulls the secret from "Authorization: Bearer <secret>". Query-string tokens are
// refused on purpose: they end up in logs and browser history.
func bearer(r *http.Request) string {
	a := r.Header.Get("Authorization")
	if len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return ""
}
