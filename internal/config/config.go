// Package config reads mediagen's settings from the environment.
//
// Every setting is an environment variable. Any value may be a 1Password
// secret reference (op://vault/item/field); it is resolved once, on first
// use, by running `op read`.
package config

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultProxyURL is used when MEDIAGEN_PROXY_URL is unset.
const DefaultProxyURL = "https://simple-llm-proxy.wagstrom.net"

// Var describes one environment variable, for `mediagen config` and the docs.
type Var struct {
	Name        string
	Description string
	Default     string
	Secret      bool
}

// Vars lists every variable mediagen reads.
var Vars = []Var{
	{Name: "MEDIAGEN_PROXY_URL", Description: "Base URL of simple-llm-proxy", Default: DefaultProxyURL},
	{Name: "MEDIAGEN_PROXY_KEY", Description: "Proxy app key (Bearer). May be an op:// reference", Secret: true},
	{Name: "MEDIAGEN_OUTPUT_DIR", Description: "Where generated files are written", Default: "~/mediagen"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Description: "Default proxy alias for image tools"},
	{Name: "MEDIAGEN_MUSIC_MODEL", Description: "Default proxy alias for music_compose"},
	{Name: "MEDIAGEN_SFX_MODEL", Description: "Default proxy alias for sound_effect"},
	{Name: "MEDIAGEN_SPEECH_MODEL", Description: "Default proxy alias for speech"},
	{Name: "MEDIAGEN_TIMEOUT", Description: "Per-request timeout (Go duration)", Default: "10m"},
	{Name: "MEDIAGEN_OP_ACCOUNT", Description: "1Password account passed to `op read --account`"},
}

// fallbacks lets existing setups (the Realms elevenlabs.py script) work unchanged.
var fallbacks = map[string][]string{
	"MEDIAGEN_PROXY_URL":    {"SIMPLE_LLM_PROXY_URL", "ELEVENLABS_PROXY_URL"},
	"MEDIAGEN_PROXY_KEY":    {"SIMPLE_LLM_PROXY_KEY", "ELEVENLABS_PROXY_KEY"},
	"MEDIAGEN_MUSIC_MODEL":  {"ELEVENLABS_MUSIC_MODEL"},
	"MEDIAGEN_SFX_MODEL":    {"ELEVENLABS_SFX_MODEL"},
	"MEDIAGEN_SPEECH_MODEL": {"ELEVENLABS_SPEECH_MODEL"},
}

// Config is the resolved configuration. Get secrets through Secret, which
// resolves op:// references lazily so commands that never call the proxy
// (schema, tools) never prompt 1Password.
type Config struct {
	ProxyURL  string
	OutputDir string
	Timeout   time.Duration

	mu       sync.Mutex
	resolved map[string]string
}

// Load reads the environment.
func Load() (*Config, error) {
	c := &Config{resolved: map[string]string{}}
	c.ProxyURL = strings.TrimRight(Raw("MEDIAGEN_PROXY_URL"), "/")
	if c.ProxyURL == "" {
		c.ProxyURL = DefaultProxyURL
	}
	if strings.HasPrefix(c.ProxyURL, "op://") {
		v, err := c.Secret("MEDIAGEN_PROXY_URL")
		if err != nil {
			return nil, err
		}
		c.ProxyURL = strings.TrimRight(v, "/")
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
			return nil, fmt.Errorf("MEDIAGEN_TIMEOUT: %w", err)
		}
		c.Timeout = d
	}
	return c, nil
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
			return "", fmt.Errorf("%s: %w", name, err)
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
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("op read %s: %s", ref, msg)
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
