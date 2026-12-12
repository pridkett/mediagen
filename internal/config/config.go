// Package config reads mediagen's settings from the environment.
//
// Every setting is an environment variable, read as a plain value. There is
// no secret-manager integration and no default proxy URL.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Defaults for the providers' public API base URLs. The proxy has no default:
// MEDIAGEN_PROXY_URL must be set to use proxy mode.
const (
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
	{Name: "MEDIAGEN_MODE", Description: "proxy (through simple-llm-proxy) or direct (bills your own OpenAI/ElevenLabs accounts; only used when asked for explicitly)", Default: "proxy"},
	{Name: "MEDIAGEN_PROXY_URL", Description: "Base URL of your simple-llm-proxy, e.g. https://proxy.example.com (required in proxy mode; no default)"},
	{Name: "MEDIAGEN_PROXY_KEY", Description: "Proxy app key, sent as a Bearer token (proxy mode)", Secret: true},
	{Name: "MEDIAGEN_OPENAI_API_KEY", Description: "OpenAI API key (direct mode). Falls back to OPENAI_API_KEY", Secret: true},
	{Name: "MEDIAGEN_OPENAI_BASE_URL", Description: "OpenAI API base URL (direct mode)", Default: DefaultOpenAIURL},
	{Name: "MEDIAGEN_ELEVENLABS_API_KEY", Description: "ElevenLabs API key, sent as xi-api-key (direct mode). Falls back to ELEVENLABS_API_KEY", Secret: true},
	{Name: "MEDIAGEN_ELEVENLABS_BASE_URL", Description: "ElevenLabs API base URL (direct mode)", Default: DefaultElevenLabsURL},
	{Name: "MEDIAGEN_OUTPUT_DIR", Description: "Where generated files are written", Default: "~/mediagen"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Description: "Default model for image tools (proxy alias, or OpenAI model id in direct mode)"},
	{Name: "MEDIAGEN_MUSIC_MODEL", Description: "Default model for music_compose (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_SFX_MODEL", Description: "Default model for sound_effect (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_SPEECH_MODEL", Description: "Default model for speech (proxy alias, or ElevenLabs model_id)"},
	{Name: "MEDIAGEN_TIMEOUT", Description: "Per-request timeout (Go duration)", Default: "10m"},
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

// Config is the resolved configuration.
type Config struct {
	Mode          Mode
	ModeReason    string
	ProxyURL      string
	OpenAIURL     string
	ElevenLabsURL string
	OutputDir     string
	Timeout       time.Duration
}

// Load reads the environment.
func Load() (*Config, error) {
	c := &Config{}
	for _, u := range []struct {
		dst  *string
		name string
		def  string
	}{
		{&c.ProxyURL, "MEDIAGEN_PROXY_URL", ""},
		{&c.OpenAIURL, "MEDIAGEN_OPENAI_BASE_URL", DefaultOpenAIURL},
		{&c.ElevenLabsURL, "MEDIAGEN_ELEVENLABS_BASE_URL", DefaultElevenLabsURL},
	} {
		v, err := Value(u.name)
		if err != nil {
			return nil, err
		}
		if v == "" {
			v = u.def
		}
		if v == "" {
			continue // the proxy URL: checked when proxy mode is used
		}
		v = strings.TrimRight(v, "/")
		// accept a base that already ends in /v1
		v = strings.TrimSuffix(v, "/v1")
		if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			return nil, errs.New(errs.Config, "%s is not an http(s) URL", u.name).
				With("value", v).
				Hint("set %s to a base URL such as https://host.example.com (no path; /v1 is added by mediagen)", u.name)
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

// SetMode applies "proxy", "direct" or "" (proxy). Direct mode is never
// picked automatically, because its calls bill the provider accounts directly.
func (c *Config) SetMode(m string) error {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "", "proxy":
		c.Mode, c.ModeReason = ModeProxy, "the default"
		if m != "" {
			c.ModeReason = "MEDIAGEN_MODE=proxy"
		}
	case "direct":
		c.Mode, c.ModeReason = ModeDirect, "MEDIAGEN_MODE=direct"
	default:
		return errs.New(errs.Config, "unknown mode %q", m).
			Hint("use --mode proxy or --mode direct, or set MEDIAGEN_MODE to one of those").
			Hint("proxy is the default; direct calls OpenAI/ElevenLabs with your own keys and bills those accounts")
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

// Value returns a variable's value. It never fails today; the error return
// keeps call sites ready for validation.
func Value(name string) (string, error) {
	return Raw(name), nil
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
