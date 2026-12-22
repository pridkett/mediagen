// Package config reads mediagen's settings from the environment and from
// an optional TOML file (~/.config/mediagen/config.toml).
//
// Precedence, highest first: command-line flags, environment variables, the
// config file, built-in defaults. Values are plain strings: there is no
// secret-manager integration and no default proxy URL. Direct mode (calling
// OpenAI, Google and ElevenLabs with your own keys) is the default; proxy mode is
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
	DefaultGoogleURL     = "https://generativelanguage.googleapis.com"
)

// Mode says where requests go.
type Mode string

const (
	// ModeDirect calls OpenAI, Google and ElevenLabs directly with their own keys (the default).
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
	{Name: "MEDIAGEN_MODE", Key: "mode", Description: "direct (call OpenAI/Google/ElevenLabs with your own keys) or proxy (everything through a simple-llm-proxy with one app key)", Default: "direct"},
	{Name: "MEDIAGEN_OPENAI_API_KEY", Key: "openai.api_key", Description: "OpenAI API key (direct mode, image tools). Falls back to OPENAI_API_KEY", Secret: true},
	{Name: "MEDIAGEN_OPENAI_API_KEY_FILE", Key: "openai.api_key_file", Description: "File holding the OpenAI API key, used when api_key is not set (keeps the key out of the config file)"},
	{Name: "MEDIAGEN_OPENAI_BASE_URL", Key: "openai.base_url", Description: "OpenAI API base URL (direct mode)", Default: DefaultOpenAIURL},
	{Name: "MEDIAGEN_GOOGLE_API_KEY", Key: "google.api_key", Description: "Google Gemini API key, sent as x-goog-api-key (direct mode, google_image tools). Falls back to GEMINI_API_KEY, then GOOGLE_API_KEY", Secret: true},
	{Name: "MEDIAGEN_GOOGLE_API_KEY_FILE", Key: "google.api_key_file", Description: "File holding the Google Gemini API key, used when api_key is not set"},
	{Name: "MEDIAGEN_GOOGLE_BASE_URL", Key: "google.base_url", Description: "Google Gemini API base URL (direct mode)", Default: DefaultGoogleURL},
	{Name: "MEDIAGEN_ELEVENLABS_API_KEY", Key: "elevenlabs.api_key", Description: "ElevenLabs API key, sent as xi-api-key (direct mode, audio tools). Falls back to ELEVENLABS_API_KEY", Secret: true},
	{Name: "MEDIAGEN_ELEVENLABS_API_KEY_FILE", Key: "elevenlabs.api_key_file", Description: "File holding the ElevenLabs API key, used when api_key is not set"},
	{Name: "MEDIAGEN_ELEVENLABS_BASE_URL", Key: "elevenlabs.base_url", Description: "ElevenLabs API base URL (direct mode)", Default: DefaultElevenLabsURL},
	{Name: "MEDIAGEN_PROXY_URL", Key: "proxy.url", Description: "Base URL of your simple-llm-proxy, e.g. https://proxy.example.com (proxy mode; required there, no default)"},
	{Name: "MEDIAGEN_PROXY_KEY", Key: "proxy.key", Description: "Proxy app key, sent as a Bearer token (proxy mode)", Secret: true},
	{Name: "MEDIAGEN_PROXY_KEY_FILE", Key: "proxy.key_file", Description: "File holding the proxy app key, used when key is not set"},
	{Name: "MEDIAGEN_OUTPUT_DIR", Key: "output_dir", Description: "Where generated files are written", Default: "~/mediagen"},
	{Name: "MEDIAGEN_LIBRARY_ROOT", Key: "library.root", Description: "The media library folder that `mediagen lib` and the library_* tools search (default: the output directory, so everything generated is in it)"},
	{Name: "MEDIAGEN_PLANS", Key: "library.plans", Description: "Plan files (the media a game needs, see `mediagen help plans`): a TOML list, or comma-separated paths"},
	{Name: "MEDIAGEN_FFMPEG", Key: "library.export.ffmpeg", Description: "ffmpeg binary used by `mediagen lib export` to encode Opus and WebP", Default: "ffmpeg"},
	{Name: "MEDIAGEN_OPUS_BITRATE", Key: "library.export.opus_bitrate", Description: "Opus bitrate for exported audio (ffmpeg -b:a)", Default: "48k"},
	{Name: "MEDIAGEN_WEBP_QUALITY", Key: "library.export.webp_quality", Description: "WebP quality 0-100 for exported images", Default: "90"},
	{Name: "MEDIAGEN_RELEASE_REPO", Key: "library.release.repo", Description: "GitHub repo (OWNER/NAME) whose Releases hold raw-take zips; recorded in manifests by `mediagen lib pack`"},
	{Name: "MEDIAGEN_WEB_LISTEN", Key: "web.listen", Description: "Address `mediagen serve` listens on", Default: "127.0.0.1:8370"},
	{Name: "MEDIAGEN_WEB_AUTH", Key: "web.auth", Description: "Web login: none, header (trust a login proxy's user header) or oidc", Default: "none"},
	{Name: "MEDIAGEN_WEB_USER_HEADER", Key: "web.user_header", Description: "auth = header: the request header holding the signed-in user", Default: "X-Forwarded-Email"},
	{Name: "MEDIAGEN_WEB_ALLOWED_USERS", Key: "web.allowed_users", Description: "auth = header or oidc: users (emails or subjects) allowed in, comma-separated or a TOML list; empty allows anyone who signed in"},
	{Name: "MEDIAGEN_WEB_MCP_TOKEN", Key: "web.mcp_token", Description: "Bearer token that also admits requests to /mcp and /api (for agents that can't log in)", Secret: true},
	{Name: "MEDIAGEN_WEB_SESSION_SECRET", Key: "web.session_secret", Description: "auth = oidc: key that signs the login cookie (random at each start if unset, which logs everyone out on restart)", Secret: true},
	{Name: "MEDIAGEN_OIDC_ISSUER", Key: "web.oidc.issuer", Description: "auth = oidc: the provider's issuer URL (its /.well-known/openid-configuration is read)"},
	{Name: "MEDIAGEN_OIDC_CLIENT_ID", Key: "web.oidc.client_id", Description: "auth = oidc: client id"},
	{Name: "MEDIAGEN_OIDC_CLIENT_SECRET", Key: "web.oidc.client_secret", Description: "auth = oidc: client secret", Secret: true},
	{Name: "MEDIAGEN_OIDC_REDIRECT_URL", Key: "web.oidc.redirect_url", Description: "auth = oidc: this server's callback URL, ending in /auth/callback"},
	{Name: "MEDIAGEN_COMFYUI_URL", Key: "comfyui.url", Description: "Your ComfyUI server, for comfyui_run and comfyui_workflows", Default: "http://127.0.0.1:8188"},
	{Name: "MEDIAGEN_COMFYUI_WORKFLOWS", Key: "comfyui.workflows", Description: "Folder of ComfyUI workflows (API-format NAME.json, optional NAME.meta.json) that comfyui_run can run by name", Default: "comfyui-workflows next to the config file"},
	{Name: "MEDIAGEN_COMFYUI_TOKEN", Key: "comfyui.token", Description: "Bearer token sent to ComfyUI, only if a login proxy sits in front of it", Secret: true},
	{Name: "MEDIAGEN_COMFYUI_TOKEN_FILE", Key: "comfyui.token_file", Description: "File holding the ComfyUI bearer token, used when token is not set"},
	{Name: "MEDIAGEN_TIMEOUT", Key: "timeout", Description: "Per-request timeout (Go duration)", Default: "10m"},
	{Name: "MEDIAGEN_IMAGE_MODEL", Key: "models.image", Description: "Default model for image_generate and image_edit (OpenAI model id, or proxy alias in proxy mode)"},
	{Name: "MEDIAGEN_GOOGLE_IMAGE_MODEL", Key: "models.google_image", Description: "Default model for google_image_generate and google_image_edit (Gemini model id, or proxy alias)"},
	{Name: "MEDIAGEN_GOOGLE_UPSCALE_MODEL", Key: "models.google_upscale", Description: "Default model for google_image_upscale (Gemini model id, or proxy alias)"},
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
	"MEDIAGEN_GOOGLE_API_KEY":     {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
	"MEDIAGEN_ELEVENLABS_API_KEY": {"ELEVENLABS_API_KEY"},
	"MEDIAGEN_OPENAI_BASE_URL":    {"OPENAI_BASE_URL"},
}

// PlainName is the provider's own variable name for a setting
// (MEDIAGEN_OPENAI_API_KEY -> OPENAI_API_KEY), for hints.
func PlainName(name string) string {
	if alt := fallbacks[name]; len(alt) > 0 {
		return alt[0]
	}
	return strings.TrimPrefix(name, "MEDIAGEN_")
}

// Config is the resolved configuration.
type Config struct {
	Mode          Mode
	ModeReason    string
	ProxyURL      string
	OpenAIURL     string
	ElevenLabsURL string
	GoogleURL     string
	OutputDir     string
	LibraryRoot   string
	Plans         []string // plan files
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
		{&c.GoogleURL, "MEDIAGEN_GOOGLE_BASE_URL", DefaultGoogleURL},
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
		// accept a base that already ends in /v1 (or Google's /v1beta)
		v = strings.TrimSuffix(strings.TrimSuffix(v, "/v1"), "/v1beta")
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
	c.LibraryRoot = c.OutputDir
	if r := Raw("MEDIAGEN_LIBRARY_ROOT"); r != "" {
		c.LibraryRoot = ExpandHome(r)
	}
	for _, p := range strings.Split(Raw("MEDIAGEN_PLANS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			c.Plans = append(c.Plans, ExpandHome(p))
		}
	}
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
			Hint("direct (the default) calls OpenAI/Google/ElevenLabs with your own keys; proxy sends everything through a simple-llm-proxy")
	}
	return nil
}

// Raw returns a setting's value: the environment variable, then its
// fallback names, then the config file. For a key, a key file named by
// NAME_FILE (or key_file in the config file) is read when the key itself is
// not set at that level; a key file that can't be read counts as unset here
// (Value reports the error).
func Raw(name string) string {
	v, _, _ := resolve(name)
	return v
}

// Source says where a value came from: the variable name, a fallback name,
// "config file (key)", a key file, or "" if unset.
func Source(name string) string {
	_, src, _ := resolve(name)
	return src
}

// Value is Raw, but reports a key file that can't be read.
func Value(name string) (string, error) {
	v, _, err := resolve(name)
	return v, err
}

func resolve(name string) (string, string, error) {
	v := lookupVar(name)
	fileVar := (*Var)(nil)
	if v != nil && v.Secret {
		fileVar = lookupVar(name + "_FILE")
	}
	// 1. environment: the key, its fallbacks, then NAME_FILE
	if val := strings.TrimSpace(os.Getenv(name)); val != "" {
		return val, name, nil
	}
	for _, alt := range fallbacks[name] {
		if val := strings.TrimSpace(os.Getenv(alt)); val != "" {
			return val, alt, nil
		}
	}
	if fileVar != nil {
		if path := strings.TrimSpace(os.Getenv(fileVar.Name)); path != "" {
			return readKeyFile(path, fileVar.Name)
		}
	}
	// 2. config file: the key, then key_file
	if v == nil {
		return "", "", nil
	}
	f, _ := loadFile()
	if val := f.Values[v.Key]; val != "" {
		return val, "config file (" + v.Key + ")", nil
	}
	if fileVar != nil {
		if path := f.Values[fileVar.Key]; path != "" {
			return readKeyFile(path, "config file ("+fileVar.Key+")")
		}
	}
	return "", "", nil
}

func readKeyFile(path, from string) (string, string, error) {
	path = ExpandHome(path)
	src := "key file " + path + " (from " + from + ")"
	b, err := os.ReadFile(path)
	if err != nil {
		return "", src, errs.Wrap(errs.Config, err, "could not read the key file %s", path).
			With("set by", from).
			Hint("create it containing just the key, e.g. printf '%%s' 'KEY' > %s && chmod 600 %s", path, path).
			Hint("or fix the path in %s", from)
	}
	k := strings.TrimSpace(string(b))
	if k == "" {
		return "", src, errs.New(errs.Config, "the key file %s is empty", path).With("set by", from).
			Hint("put the key in it, on one line")
	}
	return k, src, nil
}

func lookupVar(name string) *Var {
	for i := range Vars {
		if Vars[i].Name == name {
			return &Vars[i]
		}
	}
	return nil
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
