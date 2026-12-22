package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/pridkett/mediagen/internal/errs"
)

// File is the parsed config file.
type File struct {
	Path   string            `json:"path"`
	Exists bool              `json:"exists"`
	Values map[string]string `json:"-"` // dotted key -> value
	// Perm is the file's permission bits, for the "keys readable by others" check.
	Perm fs.FileMode `json:"-"`
}

var (
	fileMu    sync.Mutex
	fileCache *File
	fileErr   error
)

// Path is the config file mediagen reads: $MEDIAGEN_CONFIG, else
// $XDG_CONFIG_HOME/mediagen/config.toml, else ~/.config/mediagen/config.toml
// (on every OS, macOS included).
func Path() string {
	if p := strings.TrimSpace(os.Getenv("MEDIAGEN_CONFIG")); p != "" {
		return ExpandHome(p)
	}
	if x := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); x != "" {
		return filepath.Join(x, "mediagen", "config.toml")
	}
	return ExpandHome("~/.config/mediagen/config.toml")
}

// LoadFile reads the config file. A missing file is not an error.
func LoadFile() (*File, error) { return loadFile() }

func loadFile() (*File, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	path := Path()
	if fileCache != nil && fileCache.Path == path {
		return fileCache, fileErr
	}
	fileCache, fileErr = readFile(path)
	return fileCache, fileErr
}

func readFile(path string) (*File, error) {
	f := &File{Path: path, Values: map[string]string{}}
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, errs.Wrap(errs.Config, err, "could not read the config file").With("path", path).
			Hint("fix its permissions, or point MEDIAGEN_CONFIG at another file")
	}
	f.Exists, f.Perm = true, st.Mode().Perm()
	var raw map[string]any
	md, err := toml.DecodeFile(path, &raw)
	if err != nil {
		e := errs.Wrap(errs.Config, err, "the config file is not valid TOML").With("path", path)
		var pe toml.ParseError
		if errors.As(err, &pe) {
			e.With("line", fmt.Sprint(pe.Position.Line))
		}
		return f, e.Hint("`mediagen config init --force` writes a fresh commented template (it overwrites the file)").
			Hint("`mediagen help config` shows the file's format")
	}
	known := map[string]bool{}
	for _, v := range Vars {
		known[v.Key] = true
	}
	var unknown []string
	for _, k := range md.Keys() {
		key := k.String()
		val, ok := lookupPath(raw, k)
		if !ok {
			continue
		}
		if _, isTable := val.(map[string]any); isTable {
			continue
		}
		if !known[key] {
			unknown = append(unknown, key)
			continue
		}
		if list, ok := val.([]any); ok { // lists (allowed_users) become comma-separated
			parts := make([]string, 0, len(list))
			for _, x := range list {
				parts = append(parts, strings.TrimSpace(fmt.Sprint(x)))
			}
			f.Values[key] = strings.Join(parts, ",")
			continue
		}
		f.Values[key] = strings.TrimSpace(fmt.Sprint(val))
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		e := errs.New(errs.Config, "unknown setting(s) in the config file: %s", strings.Join(unknown, ", ")).With("path", path)
		for _, u := range unknown {
			if s := closestKey(u); s != "" {
				e.Hint("%s: did you mean %s?", u, s)
			}
		}
		return f, e.Hint("valid keys: %s", strings.Join(Keys(), ", ")).
			Hint("`mediagen help config` explains each one")
	}
	return f, nil
}

func lookupPath(m map[string]any, k toml.Key) (any, bool) {
	var cur any = m
	for _, part := range k {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// Keys lists every config-file key.
func Keys() []string {
	out := make([]string, 0, len(Vars))
	for _, v := range Vars {
		out = append(out, v.Key)
	}
	return out
}

func closestKey(k string) string {
	last := k[strings.LastIndex(k, ".")+1:]
	for _, v := range Vars {
		if strings.HasSuffix(v.Key, "."+last) || v.Key == last {
			return v.Key
		}
	}
	return ""
}

// HasSecrets reports whether the file holds any key.
func (f *File) HasSecrets() bool {
	for _, v := range Vars {
		if v.Secret && f.Values[v.Key] != "" {
			return true
		}
	}
	return false
}

// Template is what `mediagen config init` writes.
func Template(mode Mode) string {
	if mode == "" {
		mode = ModeDirect
	}
	return fmt.Sprintf(`# mediagen settings. Environment variables override anything here, and
# command-line flags override both. `+"`mediagen config`"+` shows what's in effect and
# where each value came from; `+"`mediagen help config`"+` explains every key.
#
# This file can hold API keys: keep it private (mediagen creates it as 0600).

# direct: call OpenAI, Google and ElevenLabs with your own keys (the default).
# proxy:  send everything through a simple-llm-proxy with one app key.
mode = %q

# output_dir = "~/mediagen"
# timeout = "10m"

[openai]          # direct mode, image_generate and image_edit
# api_key = "sk-..."
# api_key_file = "~/.config/mediagen/openai.key"   # or keep the key in its own file
# base_url = "https://api.openai.com"

[google]          # direct mode, google_image tools (a Gemini API key)
# api_key = "..."
# api_key_file = "~/.config/mediagen/google.key"
# base_url = "https://generativelanguage.googleapis.com"

[elevenlabs]      # direct mode, audio tools
# api_key = "..."
# api_key_file = "~/.config/mediagen/elevenlabs.key"
# base_url = "https://api.elevenlabs.io"

[proxy]           # proxy mode
# url = "https://proxy.example.com"
# key = "..."
# key_file = "~/.config/mediagen/proxy.key"

[library]         # the media library ("mediagen lib" and the library_* tools)
# root = "~/mediagen"   # default: output_dir, so everything generated is in it
# plans = ["~/src/mygame/assets/audio/plan.json"]   # media each game needs ("mediagen help plans")

[library.export]  # "mediagen lib export": encoding for files shipped in a game
# ffmpeg = "ffmpeg"
# opus_bitrate = "48k"
# webp_quality = 90

[library.release] # "mediagen lib pack": where raw-take zips are published
# repo = "OWNER/NAME"

[comfyui]         # your own ComfyUI server (comfyui_run, comfyui_workflows; "mediagen help comfyui")
# url = "http://127.0.0.1:8188"
# workflows = "~/.config/mediagen/comfyui-workflows"   # API-format NAME.json + optional NAME.meta.json
# token = "..."                 # only if a login proxy sits in front of ComfyUI

[web]             # "mediagen serve": the library's web page, /api and /mcp over HTTP
# listen = "127.0.0.1:8370"
# auth = "none"                 # none | header (a login proxy in front) | oidc
# user_header = "X-Forwarded-Email"
# allowed_users = ["you@example.com"]
# mcp_token = "..."             # bearer token for /mcp and /api (agents without a browser)
# session_secret = "..."        # oidc: signs the login cookie; random per start if unset

[web.oidc]
# issuer = "https://id.example.com"
# client_id = "mediagen"
# client_secret = "..."
# redirect_url = "https://media.example.com/auth/callback"

[models]          # default model per tool; provider ids in direct mode, aliases in proxy mode
# image = "gpt-image-2.6-sunburst"
# google_image = "gemini-nano-banana-3"
# music = "music_v2"
# sfx = "eleven_text_to_sound_v3"
# speech = "eleven_multilingual_v2"
`, string(mode))
}

// ResetFile forgets the cached file, so the next read sees changes
// (after `config init`, and in tests).
func ResetFile() {
	fileMu.Lock()
	fileCache, fileErr = nil, nil
	fileMu.Unlock()
}
