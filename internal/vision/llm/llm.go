// Package llm sends one camera frame plus a prompt to a vision model and returns its text.
//
// Kinds:
//
//	claude-cli  the local `claude` CLI (Claude Code), uses its own login, no API key
//	agy-cli     the local `agy` CLI (Antigravity), uses its own login, no API key
//	anthropic   Anthropic Messages API (key)
//	gemini      Google Gemini generateContent API (key)
//	openai      any OpenAI-compatible chat endpoint with image input: Ollama, llama.cpp,
//	            LM Studio, vLLM. This is the slot for locally running vision models.
//
// Keys never come from the config file itself: key_env names an environment variable,
// key_cmd is a command whose stdout is the key (a vault or gcloud call), key_file is a
// file readable only by the owner.
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Config is one provider entry in k2eye's config.
type Config struct {
	Kind    string `json:"kind"`
	Model   string `json:"model,omitempty"`
	BaseURL string `json:"base_url,omitempty"` // anthropic/gemini override, openai endpoint root (…/v1)
	KeyEnv  string `json:"key_env,omitempty"`
	KeyCmd  string `json:"key_cmd,omitempty"`
	KeyFile string `json:"key_file,omitempty"`
	Bin     string `json:"bin,omitempty"`       // CLI path for claude-cli / agy-cli
	Timeout int    `json:"timeout_s,omitempty"` // per request, default 120 (CLIs 240)
}

// Request is one question about one frame.
type Request struct {
	System string
	Prompt string
	JPEG   []byte
}

// Provider answers a Request with the model's text.
type Provider interface {
	Ask(ctx context.Context, r Request) (string, error)
}

// New builds a provider from its config.
func New(c Config) (Provider, error) {
	switch c.Kind {
	case "claude-cli":
		return &claudeCLI{c}, nil
	case "agy-cli":
		return &agyCLI{c}, nil
	case "anthropic":
		return &anthropic{c}, nil
	case "gemini":
		return &gemini{c}, nil
	case "openai":
		if c.BaseURL == "" {
			c.BaseURL = "http://127.0.0.1:11434/v1" // Ollama
		}
		return &openAI{c}, nil
	}
	return nil, fmt.Errorf("unknown provider kind %q", c.Kind)
}

func (c Config) timeout(def int) time.Duration {
	if c.Timeout > 0 {
		return time.Duration(c.Timeout) * time.Second
	}
	return time.Duration(def) * time.Second
}

// key resolves the API key without ever storing it in the config.
func (c Config) key(ctx context.Context) (string, error) {
	switch {
	case c.KeyEnv != "":
		if v := strings.TrimSpace(os.Getenv(c.KeyEnv)); v != "" {
			return v, nil
		}
		return "", fmt.Errorf("%s is not set", c.KeyEnv)
	case c.KeyCmd != "":
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cctx, "/bin/sh", "-c", c.KeyCmd).Output()
		if err != nil {
			return "", fmt.Errorf("key_cmd: %w", err)
		}
		if v := strings.TrimSpace(string(out)); v != "" {
			return v, nil
		}
		return "", errors.New("key_cmd printed nothing")
	case c.KeyFile != "":
		p := expand(c.KeyFile)
		st, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if st.Mode().Perm()&0o077 != 0 {
			return "", fmt.Errorf("%s must not be readable by group/others (chmod 600)", p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return "", errors.New("no key_env, key_cmd or key_file configured")
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func postJSON(ctx context.Context, url string, hdr map[string]string, body any, out any, timeout time.Duration) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, clip(string(b), 300))
	}
	return json.Unmarshal(b, out)
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// ---- Anthropic Messages API

type anthropic struct{ c Config }

func (p *anthropic) Ask(ctx context.Context, r Request) (string, error) {
	key, err := p.c.key(ctx)
	if err != nil {
		return "", err
	}
	model := p.c.Model
	if model == "" {
		model = "claude-haiku-5-5"
	}
	base := p.c.BaseURL
	if base == "" {
		base = "https://api.anthropic.com"
	}
	body := map[string]any{
		"model": model, "max_tokens": 1024, "system": r.System,
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(r.JPEG)}},
			map[string]any{"type": "text", "text": r.Prompt},
		}}},
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	hdr := map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}
	if err := postJSON(ctx, base+"/v1/messages", hdr, body, &out, p.c.timeout(120)); err != nil {
		return "", fmt.Errorf("anthropic: %w", err)
	}
	var sb strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return sb.String(), nil
}

// ---- Gemini generateContent API

type gemini struct{ c Config }

func (p *gemini) Ask(ctx context.Context, r Request) (string, error) {
	key, err := p.c.key(ctx)
	if err != nil {
		return "", err
	}
	model := p.c.Model
	if model == "" {
		model = "gemini-flash-latest"
	}
	base := p.c.BaseURL
	if base == "" {
		base = "https://generativelanguage.googleapis.com/v1beta"
	}
	body := map[string]any{
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": r.System}}},
		"contents": []any{map[string]any{"role": "user", "parts": []any{
			map[string]any{"inline_data": map[string]any{"mime_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(r.JPEG)}},
			map[string]any{"text": r.Prompt},
		}}},
		"generationConfig": map[string]any{"responseMimeType": "application/json", "temperature": 0.2},
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	hdr := map[string]string{"x-goog-api-key": key}
	if err := postJSON(ctx, base+"/models/"+model+":generateContent", hdr, body, &out, p.c.timeout(120)); err != nil {
		return "", fmt.Errorf("gemini: %w", err)
	}
	if len(out.Candidates) == 0 {
		return "", errors.New("gemini: no candidates")
	}
	var sb strings.Builder
	for _, part := range out.Candidates[0].Content.Parts {
		sb.WriteString(part.Text)
	}
	return sb.String(), nil
}

// ---- OpenAI-compatible chat completions (local models)

type openAI struct{ c Config }

func (p *openAI) Ask(ctx context.Context, r Request) (string, error) {
	hdr := map[string]string{}
	if p.c.KeyEnv != "" || p.c.KeyCmd != "" || p.c.KeyFile != "" {
		key, err := p.c.key(ctx)
		if err != nil {
			return "", err
		}
		hdr["Authorization"] = "Bearer " + key
	}
	model := p.c.Model
	if model == "" {
		model = "qwen2.5vl:7b"
	}
	body := map[string]any{
		"model": model, "temperature": 0.2,
		"messages": []any{
			map[string]any{"role": "system", "content": r.System},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(r.JPEG)}},
				map[string]any{"type": "text", "text": r.Prompt},
			}},
		},
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := postJSON(ctx, strings.TrimRight(p.c.BaseURL, "/")+"/chat/completions", hdr, body, &out, p.c.timeout(180)); err != nil {
		return "", fmt.Errorf("openai-compatible: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("openai-compatible: no choices")
	}
	return out.Choices[0].Message.Content, nil
}

// ---- CLIs. Both get the frame as a file in a private temp dir and are told to read it.

// withFrame writes the JPEG to a 0700 temp dir and returns the dir, the file, and cleanup.
func withFrame(jpeg []byte) (string, string, func(), error) {
	dir, err := os.MkdirTemp("", "k2eye-frame-")
	if err != nil {
		return "", "", nil, err
	}
	f := filepath.Join(dir, "frame.jpg")
	if err := os.WriteFile(f, jpeg, 0o600); err != nil {
		os.RemoveAll(dir)
		return "", "", nil, err
	}
	return dir, f, func() { os.RemoveAll(dir) }, nil
}

func cliPrompt(r Request, file string) string {
	return r.System + "\n\nThe camera frame is the image file " + file +
		". Open it with your file/image reading tool. Do not run commands, edit files or use the network.\n\n" + r.Prompt
}

func runCLI(ctx context.Context, timeout time.Duration, dir, bin string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = nil
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %v: %s", filepath.Base(bin), err, clip(strings.TrimSpace(stderr.String()), 300))
	}
	return out, nil
}

type claudeCLI struct{ c Config }

func (p *claudeCLI) Ask(ctx context.Context, r Request) (string, error) {
	dir, file, done, err := withFrame(r.JPEG)
	if err != nil {
		return "", err
	}
	defer done()
	bin := p.c.Bin
	if bin == "" {
		bin = "claude"
	}
	model := p.c.Model
	if model == "" {
		model = "haiku"
	}
	// Read is the only tool it may use, and only inside the frame's temp dir.
	out, err := runCLI(ctx, p.c.timeout(240), dir, bin, "-p", cliPrompt(r, file),
		"--model", model, "--output-format", "json", "--allowedTools", "Read",
		"--disallowedTools", "Bash,Edit,Write,WebFetch,WebSearch", "--add-dir", dir)
	if err != nil {
		return "", err
	}
	var res struct {
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return "", fmt.Errorf("claude-cli: unexpected output: %s", clip(string(out), 200))
	}
	if res.IsError {
		return "", fmt.Errorf("claude-cli: %s", clip(res.Result, 300))
	}
	return res.Result, nil
}

type agyCLI struct{ c Config }

func (p *agyCLI) Ask(ctx context.Context, r Request) (string, error) {
	dir, file, done, err := withFrame(r.JPEG)
	if err != nil {
		return "", err
	}
	defer done()
	bin := p.c.Bin
	if bin == "" {
		bin = "agy"
	}
	model := p.c.Model
	if model == "" {
		model = "gemini-3.8-flash-low"
	}
	// agy's -p swallows the next flag as its prompt, so the prompt rides on --print last.
	out, err := runCLI(ctx, p.c.timeout(300), dir, bin, "--model", model, "--add-dir", dir,
		"--mode", "plan", "--output-format", "json", "--print", cliPrompt(r, file))
	if err != nil {
		return "", err
	}
	var res struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return "", fmt.Errorf("agy-cli: unexpected output: %s", clip(string(out), 200))
	}
	if res.Status != "" && res.Status != "SUCCESS" {
		return "", fmt.Errorf("agy-cli: status %s: %s", res.Status, clip(res.Response, 300))
	}
	return res.Response, nil
}
