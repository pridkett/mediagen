// Package config reads mediagen's settings from the environment.
//
// Every setting is an environment variable. Keys and the proxy URL may be
// 1Password secret references (op://vault/item/field); one is resolved once,
// on first use, by running `op read`.
package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/diag"
)

// Modes: where requests go.
const (
	ModeProxy  = "proxy"  // simple-llm-proxy, which holds the upstream keys
	ModeDirect = "direct" // OpenAI and ElevenLabs themselves, with your own keys
)

// Providers, for Endpoint.
const (
	OpenAI     = "openai"
	ElevenLabs = "elevenlabs"
)

// Default addresses.
const (
	DefaultProxyURL      = "https://proxy.example.com"
	DefaultOpenAIURL     = "https://api.openai.com"
	DefaultElevenLabsURL = "https://api.elevenlabs.io"
)

// Var describes one environment variable, for `mediagen config` and the help.
type Var struct {
	Name        string
	Description string
	Default     string
	Secret      bool
	// Mode is the only mode that reads this variable, or "" for both.
	Mode string
}

// Vars lists every variable mediagen reads.
var Vars = []Var{
	{Name: "MEDIAGEN_MODE", Description: `Where requests go: "proxy" (simple-llm-proxy, the normal case) or "direct" (OpenAI and ElevenLabs with your own keys). --mode overrides it`, Default: ModeProxy},
	{Name: "MEDIAGEN_PROXY_URL", Description: "Base URL of simple-llm-proxy, without /v1", Default: DefaultProxyURL, Mode: ModeProxy},
	{Name: "MEDIAGEN_PROXY_KEY", Description: "Proxy app key, sent as a Bearer token. May be an op:// reference", Secret: true, Mode: ModeProxy},
	{Name: "MEDIAGEN_OPENAI_KEY", Description: "OpenAI API key for the image tools. May be an op:// reference", Secret: true, Mode: ModeDirect},
	{Name: "MEDIAGEN_ELEVENLABS_KEY", Description: "ElevenLabs API key for music, sound and speech. May be an op:// reference", Secret: true, Mode: ModeDirect},
	{Name: "MEDIAGEN_OPENAI_URL", Description: "OpenAI base URL, without /v1", Default: DefaultOpenAIURL, Mode: ModeDirect},
	{Name: "MEDIAGEN_ELEVENLABS_URL", Description: "ElevenLabs base URL, without /v1", Default: DefaultElevenLabsURL, Mode: ModeDirect},
	{Name: "MEDIAGEN_OUTPUT_DIR", Description: "Where generated files are written. --out overrides it", Default: "~/mediagen"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Description: "Default model for image_generate and image_edit"},
	{Name: "MEDIAGEN_MUSIC_MODEL", Description: "Default model for music_compose"},
	{Name: "MEDIAGEN_SFX_MODEL", Description: "Default model for sound_effect"},
	{Name: "MEDIAGEN_SPEECH_MODEL", Description: "Default model for speech"},
	{Name: "MEDIAGEN_TIMEOUT", Description: "Per-request timeout as a Go duration, e.g. 90s or 15m", Default: "10m"},
	{Name: "MEDIAGEN_OP_ACCOUNT", Description: "1Password account passed to `op read --account`"},
}

// fallbacks lets existing setups (the Realms elevenlabs.py script, the usual
// provider variables) work unchanged.
var fallbacks = map[string][]string{
	"MEDIAGEN_PROXY_URL":      {"SIMPLE_LLM_PROXY_URL", "ELEVENLABS_PROXY_URL"},
	"MEDIAGEN_PROXY_KEY":      {"SIMPLE_LLM_PROXY_KEY", "ELEVENLABS_PROXY_KEY"},
	"MEDIAGEN_OPENAI_KEY":     {"OPENAI_API_KEY"},
	"MEDIAGEN_ELEVENLABS_KEY": {"ELEVENLABS_API_KEY"},
	"MEDIAGEN_MUSIC_MODEL":    {"ELEVENLABS_MUSIC_MODEL"},
	"MEDIAGEN_SFX_MODEL":      {"ELEVENLABS_SFX_MODEL"},
	"MEDIAGEN_SPEECH_MODEL":   {"ELEVENLABS_SPEECH_MODEL"},
}

// Fallbacks names the other variables read when name is unset.
func Fallbacks(name string) []string { return fallbacks[name] }

// Config is the resolved configuration. Get secrets through Secret, which
// resolves op:// references lazily so commands that never call a server
// (help, schema, tools) never prompt 1Password.
type Config struct {
	Mode      string
	ProxyURL  string
	OutputDir string
	Timeout   time.Duration

	mu       sync.Mutex
	resolved map[string]string
}

// Endpoint is one server mediagen talks to and how it authenticates.
type Endpoint struct {
	Name       string // for messages: "simple-llm-proxy", "OpenAI", "ElevenLabs"
	Provider   string // OpenAI, ElevenLabs, or "" for the proxy
	BaseURL    string
	URLVar     string
	KeyVar     string
	AuthHeader string
	AuthPrefix string
}

// Direct reports whether this is a provider rather than the proxy.
func (e Endpoint) Direct() bool { return e.Provider != "" }

// Endpoint returns the server a provider's requests go to in this mode.
func (c *Config) Endpoint(provider string) Endpoint {
	if c.Mode != ModeDirect {
		return Endpoint{Name: "simple-llm-proxy", BaseURL: c.ProxyURL, URLVar: "MEDIAGEN_PROXY_URL",
			KeyVar: "MEDIAGEN_PROXY_KEY", AuthHeader: "Authorization", AuthPrefix: "Bearer "}
	}
	if provider == ElevenLabs {
		return Endpoint{Name: "ElevenLabs", Provider: ElevenLabs, BaseURL: baseURL("MEDIAGEN_ELEVENLABS_URL", DefaultElevenLabsURL),
			URLVar: "MEDIAGEN_ELEVENLABS_URL", KeyVar: "MEDIAGEN_ELEVENLABS_KEY", AuthHeader: "xi-api-key"}
	}
	return Endpoint{Name: "OpenAI", Provider: OpenAI, BaseURL: baseURL("MEDIAGEN_OPENAI_URL", DefaultOpenAIURL),
		URLVar: "MEDIAGEN_OPENAI_URL", KeyVar: "MEDIAGEN_OPENAI_KEY", AuthHeader: "Authorization", AuthPrefix: "Bearer "}
}

func baseURL(name, def string) string {
	if v := strings.TrimRight(Raw(name), "/"); v != "" {
		return v
	}
	return def
}

// Load reads the environment. mode overrides $MEDIAGEN_MODE when not empty.
func Load(mode string) (*Config, error) {
	c := &Config{resolved: map[string]string{}, Mode: mode}
	from := "--mode"
	if c.Mode == "" {
		c.Mode, from = strings.ToLower(Raw("MEDIAGEN_MODE")), "MEDIAGEN_MODE"
	}
	if c.Mode == "" {
		c.Mode = ModeProxy
	}
	if c.Mode != ModeProxy && c.Mode != ModeDirect {
		return nil, &diag.Error{Code: "invalid_mode", Message: fmt.Sprintf("%s is %q, which is not a mode", from, c.Mode),
			Fixes: []string{`Use "proxy" (the normal case: requests go through simple-llm-proxy).`,
				`Use "direct" to call OpenAI and ElevenLabs with your own keys.`},
			Help: "mediagen help connections", Exit: diag.ExitConfig}
	}
	c.ProxyURL = baseURL("MEDIAGEN_PROXY_URL", DefaultProxyURL)
	if c.Mode == ModeProxy && isRef(c.ProxyURL) {
		v, err := c.Secret("MEDIAGEN_PROXY_URL")
		if err != nil {
			return nil, err
		}
		c.ProxyURL = strings.TrimRight(v, "/")
	}
	for _, p := range []string{OpenAI, ElevenLabs} {
		if err := checkURL(c.Endpoint(p)); err != nil {
			return nil, err
		}
	}
	out := Raw("MEDIAGEN_OUTPUT_DIR")
	if out == "" {
		out = "~/mediagen"
	}
	c.OutputDir = ExpandHome(out)
	c.Timeout = 10 * time.Minute
	if t := Raw("MEDIAGEN_TIMEOUT"); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil || d <= 0 {
			return nil, &diag.Error{Code: "invalid_timeout", Message: fmt.Sprintf("MEDIAGEN_TIMEOUT is %q, which is not a positive duration", t),
				Causes: []string{"A Go duration needs a unit: 90 is not valid, 90s is."},
				Fixes:  []string{"Set it to something like 90s, 10m or 1h30m, or unset it for the default of 10m."},
				Help:   "mediagen help environment", Exit: diag.ExitConfig, Err: err}
		}
		c.Timeout = d
	}
	return c, nil
}

func checkURL(ep Endpoint) error {
	u, err := url.Parse(ep.BaseURL)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && !strings.HasSuffix(u.Path, "/v1") {
		return nil
	}
	return &diag.Error{Code: "invalid_url", Message: fmt.Sprintf("%s is not a usable base URL", ep.URLVar),
		Details: map[string]any{"variable": Source(ep.URLVar), "value": ep.BaseURL},
		Causes:  []string{"The URL has no http:// or https:// scheme, or no host.", "The URL ends in /v1; mediagen adds that itself."},
		Fixes:   []string{"Set it to a scheme and host only, such as " + DefaultProxyURL + ", or unset it for the default."},
		Help:    "mediagen help environment", Exit: diag.ExitConfig}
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

func isRef(v string) bool { return strings.HasPrefix(v, "op://") }

// Secret returns a variable's value, resolving an op:// reference.
func (c *Config) Secret(name string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.resolved[name]; ok {
		return v, nil
	}
	v := Raw(name)
	if isRef(v) {
		r, err := opRead(name, v)
		if err != nil {
			return "", err
		}
		v = r
	}
	c.resolved[name] = v
	return v, nil
}

func opRead(name, ref string) (string, error) {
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
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", opError(name, ref, msg, err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func opError(name, ref, msg string, err error) *diag.Error {
	e := &diag.Error{Code: "op_read_failed", Message: fmt.Sprintf("could not read %s from 1Password", name),
		Details: map[string]any{"variable": Source(name), "reference": ref, "op_said": msg},
		Help:    "mediagen help connections", Exit: diag.ExitConfig, Err: err}
	low := strings.ToLower(msg)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		e.Code = "op_not_installed"
		e.Causes = []string{"The 1Password CLI (`op`) is not installed, or not on the PATH of the program that started mediagen. MCP clients often start with a short PATH."}
		e.Fixes = []string{"Install it: https://developer.1password.com/docs/cli/get-started/",
			"Or set " + name + " to the key itself instead of an op:// reference."}
	case strings.Contains(low, "authorization timeout"), strings.Contains(low, "not signed in"), strings.Contains(low, "not currently signed in"), strings.Contains(low, "dismissed"):
		e.Code = "op_not_authorized"
		e.Causes = []string{"1Password asked for Touch ID or a password and nobody answered.", "The 1Password app is locked, or its CLI integration is off."}
		e.Fixes = []string{"Unlock the 1Password app and turn on Settings > Developer > Integrate with 1Password CLI.",
			"Run the same command again and approve the prompt.",
			"An agent cannot approve the prompt: ask the person at the computer to do it."}
	default:
		e.Causes = []string{"The vault, item or field in the reference is misspelled.", "The item is in another 1Password account (set MEDIAGEN_OP_ACCOUNT)."}
		e.Fixes = []string{"Find the item with `op item list`, then copy its reference from the 1Password app (Copy Secret Reference)."}
	}
	return e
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
