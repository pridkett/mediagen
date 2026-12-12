// Package config reads mediagen's settings from the environment.
//
// Every setting is an environment variable. Any value may be a 1Password
// secret reference (op://vault/item/field); it is resolved once, on first
// use, by running `op read`.
package config

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Defaults for the base URLs.
const (
	DefaultProxyURL      = "https://simple-llm-proxy.wagstrom.net"
	DefaultOpenAIURL     = "https://api.openai.com"
	DefaultElevenLabsURL = "https://api.elevenlabs.io"
)

// Mode says where requests go.
type Mode string

const (
	// ModeProxy sends everything through simple-llm-proxy with one app key.
	ModeProxy Mode = "proxy"
	// ModeDirect calls OpenAI and ElevenLabs directly with their own keys.
	ModeDirect Mode = "direct"
)

// Var describes one environment variable, for `mediagen config` and the docs.
type Var struct {
	Name        string
	Description string
	Default     string
	Secret      bool
}

// Vars lists every variable mediagen reads.
var Vars = []Var{
	{Name: "MEDIAGEN_MODE", Description: "proxy, direct, or auto (proxy when a proxy key is set, else direct when a provider key is set)", Default: "auto"},
	{Name: "MEDIAGEN_PROXY_URL", Description: "Base URL of simple-llm-proxy (proxy mode)", Default: DefaultProxyURL},
	{Name: "MEDIAGEN_PROXY_KEY", Description: "Proxy app key, sent as a Bearer token (proxy mode). May be an op:// reference", Secret: true},
	{Name: "MEDIAGEN_OPENAI_API_KEY", Description: "OpenAI API key (direct mode). Falls back to OPENAI_API_KEY. May be op://", Secret: true},
	{Name: "MEDIAGEN_OPENAI_BASE_URL", Description: "OpenAI API base URL (direct mode)", Default: DefaultOpenAIURL},
	{Name: "MEDIAGEN_ELEVENLABS_API_KEY", Description: "ElevenLabs API key, sent as xi-api-key (direct mode). Falls back to ELEVENLABS_API_KEY. May be op://", Secret: true},
	{Name: "MEDIAGEN_ELEVENLABS_BASE_URL", Description: "ElevenLabs API base URL (direct mode)", Default: DefaultElevenLabsURL},
	{Name: "MEDIAGEN_OUTPUT_DIR", Description: "Where generated files are written", Default: "~/mediagen"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Description: "Default model for image tools (proxy alias, or OpenAI model id in direct mode)"},
	{Name: "MEDIAGEN_MUSIC_MODEL", Description: "Default model for music_compose (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_SFX_MODEL", Description: "Default model for sound_effect (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_SPEECH_MODEL", Description: "Default model for speech (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_TIMEOUT", Description: "Per-request timeout (Go duration)", Default: "10m"},
	{Name: "MEDIAGEN_OP_ACCOUNT", Description: "1Password account passed to `op read --account`"},
}

// fallbacks lets existing setups (the Realms elevenlabs.py script) work unchanged.
var fallbacks = map[string][]string{
	"MEDIAGEN_PROXY_URL":          {"SIMPLE_LLM_PROXY_URL", "ELEVENLABS_PROXY_URL"},
	"MEDIAGEN_PROXY_KEY":          {"SIMPLE_LLM_PROXY_KEY", "ELEVENLABS_PROXY_KEY"},
	"MEDIAGEN_MUSIC_MODEL":        {"ELEVENLABS_MUSIC_MODEL"},
	"MEDIAGEN_SFX_MODEL":          {"ELEVENLABS_SFX_MODEL"},
	"MEDIAGEN_SPEECH_MODEL":       {"ELEVENLABS_SPEECH_MODEL"},
	"MEDIAGEN_OPENAI_API_KEY":     {"OPENAI_API_KEY"},
	"MEDIAGEN_ELEVENLABS_API_KEY": {"ELEVENLABS_API_KEY"},
	"MEDIAGEN_OPENAI_BASE_URL":    {"OPENAI_BASE_URL"},
}

// Config is the resolved configuration. Get secrets through Secret, which
// resolves op:// references lazily so commands that never call the proxy
// (schema, tools) never prompt 1Password.
type Config struct {
	Mode          Mode
	ModeReason    string
	ProxyURL      string
	OpenAIURL     string
	ElevenLabsURL string
	OutputDir     string
	Timeout       time.Duration

	mu       sync.Mutex
	resolved map[string]string
}

// Load reads the environment.
func Load() (*Config, error) {
	c := &Config{resolved: map[string]string{}}
	for _, u := range []struct {
		dst  *string
		name string
		def  string
	}{
		{&c.ProxyURL, "MEDIAGEN_PROXY_URL", DefaultProxyURL},
		{&c.OpenAIURL, "MEDIAGEN_OPENAI_BASE_URL", DefaultOpenAIURL},
		{&c.ElevenLabsURL, "MEDIAGEN_ELEVENLABS_BASE_URL", DefaultElevenLabsURL},
	} {
		v, err := c.Secret(u.name)
		if err != nil {
			return nil, err
		}
		if v == "" {
			v = u.def
		}
		v = strings.TrimRight(v, "/")
		// accept a base that already ends in /v1
		v = strings.TrimSuffix(v, "/v1")
		if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			return nil, errs.New(errs.Config, "%s is not an http(s) URL", u.name).
				With("value", v).
				Hint("set %s to a base URL such as %s (no path; /v1 is added by mediagen)", u.name, u.def)
		}
		*u.dst = v
	}
	if err := c.SetMode(Raw("MEDIAGEN_MODE")); err != nil {
		return nil, err
	}
	out := Raw("MEDIAGEN_OUTPUT_DIR")
	if out == "" {
		out = "~/mediagen"
	}
	c.OutputDir = ExpandHome(out)
	c.Timeout = 10 * time.Minute
	if t := Raw("MEDIAGEN_TIMEOUT"); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil {
			return nil, errs.Wrap(errs.Config, err, "MEDIAGEN_TIMEOUT is not a duration").
				With("value", t).
				Hint("use Go duration syntax: 90s, 10m, 1h")
		}
		c.Timeout = d
	}
	return c, nil
}

// SetMode applies "proxy", "direct", "auto" or "" (auto).
func (c *Config) SetMode(m string) error {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "proxy":
		c.Mode, c.ModeReason = ModeProxy, "MEDIAGEN_MODE or --mode is proxy"
	case "direct":
		c.Mode, c.ModeReason = ModeDirect, "MEDIAGEN_MODE or --mode is direct"
	case "", "auto":
		switch {
		case Raw("MEDIAGEN_PROXY_KEY") != "":
			c.Mode, c.ModeReason = ModeProxy, "auto: a proxy key is set ("+Source("MEDIAGEN_PROXY_KEY")+")"
		case Raw("MEDIAGEN_OPENAI_API_KEY") != "" || Raw("MEDIAGEN_ELEVENLABS_API_KEY") != "":
			c.Mode, c.ModeReason = ModeDirect, "auto: no proxy key, but a provider key is set"
		default:
			c.Mode, c.ModeReason = ModeProxy, "auto: no keys set at all, so the normal case (proxy) is assumed"
		}
	default:
		return errs.New(errs.Config, "unknown mode %q", m).
			Hint("use --mode proxy|direct|auto, or set MEDIAGEN_MODE to one of those")
	}
	return nil
}

// Raw returns a variable's unresolved value, honouring fallback names.
func Raw(name string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	for _, alt := range fallbacks[name] {
		if v := strings.TrimSpace(os.Getenv(alt)); v != "" {
			return v
		}
	}
	return ""
}

// Source names the variable a value came from, or "" if unset.
func Source(name string) string {
	if strings.TrimSpace(os.Getenv(name)) != "" {
		return name
	}
	for _, alt := range fallbacks[name] {
		if strings.TrimSpace(os.Getenv(alt)) != "" {
			return alt
		}
	}
	return ""
}

// Secret returns a variable's value, resolving an op:// reference.
func (c *Config) Secret(name string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.resolved[name]; ok {
		return v, nil
	}
	v := Raw(name)
	if strings.HasPrefix(v, "op://") {
		r, err := opRead(v)
		if err != nil {
			e := errs.Wrap(errs.Config, err, "could not read %s from 1Password", name).
				With("variable", Source(name)).
				With("reference", v).
				Hint("unlock the 1Password app; if a Touch ID / approval prompt appears, approve it").
				Hint("check 1Password > Settings > Developer > \"Integrate with 1Password CLI\" is on, or run `op signin` in this shell").
				Hint("test the reference on its own: op read %q", v).
				Hint("or skip 1Password: export %s with the literal value", name)
			if errors.Is(err, exec.ErrNotFound) {
				e.Hints = append([]string{"install the 1Password CLI (`brew install 1password-cli`)"}, e.Hints...)
			}
			return "", e
		}
		v = r
	}
	c.resolved[name] = v
	return v, nil
}

func opRead(ref string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	args := []string{"read", "--no-newline"}
	if acct := Raw("MEDIAGEN_OP_ACCOUNT"); acct != "" {
		args = append(args, "--account", acct)
	}
	args = append(args, ref)
	cmd := exec.CommandContext(ctx, "op", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", err
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if ctx.Err() != nil {
			msg = "timed out after 2m waiting for 1Password: " + msg
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ExpandHome turns a leading ~ into the user's home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
