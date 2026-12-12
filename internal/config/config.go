// Package config reads mediagen's settings from the environment and from
// an optional TOML file (~/.config/mediagen/config.toml).
//
// Precedence, highest first: command-line flags, environment variables, the
// config file, built-in defaults. Values are plain strings: there is no
// secret-manager integration and no default proxy URL. Direct mode (calling
// OpenAI and ElevenLabs with your own keys) is the default; proxy mode is
// opt-in.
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
	// ModeDirect calls OpenAI and ElevenLabs directly with their own keys (the default).
	ModeDirect Mode = "direct"
	// ModeProxy sends everything through simple-llm-proxy with one app key.
	ModeProxy Mode = "proxy"
)

// Var describes one setting, for `mediagen config` and the docs. Name is
// its environment variable; Key is its dotted key in the config file.
type Var struct {
	Name        string
	Key         string
	Description string
	Default     string
	Secret      bool
}

// Vars lists every setting mediagen reads.
var Vars = []Var{
	{Name: "MEDIAGEN_MODE", Key: "mode", Description: "direct (call OpenAI/ElevenLabs with your own keys) or proxy (everything through a simple-llm-proxy with one app key)", Default: "direct"},
	{Name: "MEDIAGEN_OPENAI_API_KEY", Key: "openai.api_key", Description: "OpenAI API key (direct mode, image tools). Falls back to OPENAI_API_KEY", Secret: true},
	{Name: "MEDIAGEN_OPENAI_BASE_URL", Key: "openai.base_url", Description: "OpenAI API base URL (direct mode)", Default: DefaultOpenAIURL},
	{Name: "MEDIAGEN_ELEVENLABS_API_KEY", Key: "elevenlabs.api_key", Description: "ElevenLabs API key, sent as xi-api-key (direct mode, audio tools). Falls back to ELEVENLABS_API_KEY", Secret: true},
	{Name: "MEDIAGEN_ELEVENLABS_BASE_URL", Key: "elevenlabs.base_url", Description: "ElevenLabs API base URL (direct mode)", Default: DefaultElevenLabsURL},
	{Name: "MEDIAGEN_PROXY_URL", Key: "proxy.url", Description: "Base URL of your simple-llm-proxy, e.g. https://proxy.example.com (proxy mode; required there, no default)"},
	{Name: "MEDIAGEN_PROXY_KEY", Key: "proxy.key", Description: "Proxy app key, sent as a Bearer token (proxy mode)", Secret: true},
	{Name: "MEDIAGEN_OUTPUT_DIR", Key: "output_dir", Description: "Where generated files are written", Default: "~/mediagen"},
	{Name: "MEDIAGEN_TIMEOUT", Key: "timeout", Description: "Per-request timeout (Go duration)", Default: "10m"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Key: "models.image", Description: "Default model for image tools (OpenAI model id, or proxy alias in proxy mode)"},
	{Name: "MEDIAGEN_MUSIC_MODEL", Key: "models.music", Description: "Default model for music_compose (ElevenLabs model_id, or proxy alias)"},
	{Name: "MEDIAGEN_SFX_MODEL", Key: "models.sfx", Description: "Default model for sound_effect (ElevenLabs model_id, or proxy alias)"},
	{Name: "MEDIAGEN_SPEECH_MODEL", Key: "models.speech", Description: "Default model for speech (ElevenLabs model_id, or proxy alias)"},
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

// Load reads the config file (if any) and the environment.
func Load() (*Config, error) {
	if _, err := loadFile(); err != nil {
		return nil, err
	}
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
	if src := Source("MEDIAGEN_MODE"); src != "" {
		c.ModeReason = src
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

// SetMode applies "direct", "proxy" or "" (direct, the default).
func (c *Config) SetMode(m string) error {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "", "direct":
		c.Mode, c.ModeReason = ModeDirect, "the default"
	case "proxy":
		c.Mode, c.ModeReason = ModeProxy, "set"
	default:
		return errs.New(errs.Config, "unknown mode %q", m).
			With("config file", Path()).
			Hint("use --mode direct or --mode proxy, set MEDIAGEN_MODE, or put mode = \"direct\" / \"proxy\" in the config file").
			Hint("direct (the default) calls OpenAI/ElevenLabs with your own keys; proxy sends everything through a simple-llm-proxy")
	}
	return nil
}

// Raw returns a setting's value: the environment variable, then its
// fallback names, then the config file.
func Raw(name string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	for _, alt := range fallbacks[name] {
		if v := strings.TrimSpace(os.Getenv(alt)); v != "" {
			return v
		}
	}
	if v := lookupVar(name); v != nil {
		f, _ := loadFile()
		return f.Values[v.Key]
	}
	return ""
}

// Source says where a value came from: the variable name, a fallback name,
// "config file (key)", or "" if unset.
func Source(name string) string {
	if strings.TrimSpace(os.Getenv(name)) != "" {
		return name
	}
	for _, alt := range fallbacks[name] {
		if strings.TrimSpace(os.Getenv(alt)) != "" {
			return alt
		}
	}
	if v := lookupVar(name); v != nil {
		if f, _ := loadFile(); f.Values[v.Key] != "" {
			return "config file (" + v.Key + ")"
		}
	}
	return ""
}

func lookupVar(name string) *Var {
	for i := range Vars {
		if Vars[i].Name == name {
			return &Vars[i]
		}
	}
	return nil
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
