// Package diag checks that mediagen can reach its upstream: settings, keys
// server health, auth, the model each tool
// would use, and optionally tiny live generations. The CLI's ` + "`doctor`" + ` and
// the MCP tool check_connection both use it.
package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/library"
	"github.com/pridkett/mediagen/internal/providers/comfyui"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

// Check is one step's outcome.
type Check struct {
	Step    string         `json:"step"`
	Status  string         `json:"status"` // ok, fail, warn, skip
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	Hints   []string       `json:"hints,omitempty"`
}

// Report is the whole run.
type Report struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
	// FirstKind is the error kind of the first failure (for the exit code).
	FirstKind errs.Kind `json:"-"`
}

type doctor struct {
	checks    []Check
	failed    bool
	firstKind errs.Kind
	emit      func(Check)
}

func (d *doctor) add(c Check) {
	if c.Status == "fail" {
		d.failed = true
		if d.firstKind == "" {
			d.firstKind = errs.Config
			if k, ok := c.Details["kind"].(errs.Kind); ok {
				d.firstKind = k
			}
		}
	}
	d.checks = append(d.checks, c)
	if d.emit != nil {
		d.emit(c)
	}
}

// Fail records a failed step from an error.
func (d *doctor) fromErr(step string, err error) {
	e := errs.As(err)
	det := map[string]any{"kind": e.Kind}
	if e.Cause != nil {
		det["cause"] = e.Cause.Error()
	}
	for _, f := range e.Fields {
		det[f.Name] = f.Value
	}
	d.add(Check{Step: step, Status: "fail", Message: e.Message, Details: det, Hints: e.Hints})
}

func (d *doctor) report() Report {
	return Report{OK: !d.failed, Checks: d.checks, FirstKind: d.firstKind}
}

// FailedSettings is the report when the configuration couldn't even load.
func FailedSettings(err error, emit func(Check)) Report {
	d := &doctor{emit: emit}
	d.fromErr("settings", err)
	return d.report()
}

// LiveNames are the tiny generations doctor can make.
var LiveNames = []string{"sfx", "image", "image_edit", "google_image", "google_image_edit", "music", "speech"}

// Run checks everything. live names the tiny generations to make (see
// LiveNames); outDir is where they go ("" = a temp dir). emit, if
// set, is called as each step finishes.
func Run(ctx context.Context, env *tool.Env, live map[string]bool, outDir string, emit func(Check)) Report {
	d := &doctor{emit: emit}
	cfg := env.Config
	d.add(Check{Step: "settings", Status: "ok", Message: fmt.Sprintf("mode %s (%s)", cfg.Mode, cfg.ModeReason),
		Details: map[string]any{"output_dir": cfg.OutputDir, "timeout": cfg.Timeout.String()}})
	if f, err := config.LoadFile(); err == nil {
		switch {
		case !f.Exists:
			d.add(Check{Step: "config file", Status: "ok", Message: f.Path + " not present; using environment variables and defaults",
				Hints: []string{"`mediagen config init` writes a commented template there"}})
		case f.HasSecrets() && f.Perm&0o077 != 0:
			d.add(Check{Step: "config file", Status: "warn", Message: fmt.Sprintf("%s holds API keys but is readable by others (mode %04o)", f.Path, f.Perm),
				Hints: []string{fmt.Sprintf("chmod 600 %s", f.Path)}})
		default:
			d.add(Check{Step: "config file", Status: "ok", Message: f.Path + " loaded"})
		}
	}

	// The media library and the encoder it exports with. Neither is needed to generate.
	libDetails := map[string]any{"root": cfg.LibraryRoot}
	enc := library.EncoderFromConfig()
	if p, err := enc.FindFFmpeg(); err == nil {
		libDetails["ffmpeg"] = p
		d.add(Check{Step: "library", Status: "ok", Message: "library at " + cfg.LibraryRoot + "; ffmpeg found for exports", Details: libDetails})
	} else {
		d.add(Check{Step: "library", Status: "warn", Message: "library at " + cfg.LibraryRoot + "; ffmpeg not found, so `mediagen lib export` can only copy files (format keep)",
			Details: libDetails, Hints: errs.As(err).Hints})
	}

	providers := upstream.DirectProviders
	if !env.Upstream.Direct() {
		providers = []upstream.Provider{upstream.OpenAI} // one endpoint serves all
	}
	reachable := map[upstream.Provider]bool{}
	missing := 0
	for _, p := range providers {
		ep := env.Upstream.Endpoint(p)
		label := string(p)
		if !env.Upstream.Direct() {
			label = "proxy"
		}
		// 2. key
		if _, err := env.Upstream.Key(p); err != nil {
			e := errs.As(err)
			if env.Upstream.Direct() && e.Kind == errs.Config && config.Raw(ep.KeyVar) == "" {
				missing++
				d.add(Check{Step: "key", Status: "warn", Message: fmt.Sprintf("%s: %s is not set, so %s tools are unavailable in direct mode", label, ep.KeyVar, p),
					Hints: []string{fmt.Sprintf("put api_key under [%s] in %s, or export %s (or %s)", p, config.Path(), ep.KeyVar, config.PlainName(ep.KeyVar))}})
				if missing == len(providers) {
					d.add(Check{Step: "key", Status: "fail", Message: "no provider key is set, so no tool can run",
						Details: map[string]any{"kind": errs.Config},
						Hints: []string{"`mediagen config init` writes a config file; add an OpenAI, Google and/or ElevenLabs api_key there",
							"or use a simple-llm-proxy: mode = \"proxy\" with [proxy] url and key (`mediagen help modes`)"}})
				}
				continue
			}
			d.fromErr("key", err)
			continue
		}
		src := config.Source(ep.KeyVar)
		d.add(Check{Step: "key", Status: "ok", Message: fmt.Sprintf("%s: %s set", label, src)})

		// 3. server reachable
		if !env.Upstream.Direct() {
			if c := health(ctx, ep.BaseURL+"/health", cfg.Timeout); c.Status != "ok" {
				d.add(c)
				continue
			} else {
				d.add(c)
			}
		}
		// 4. auth: list the models
		start := time.Now()
		resp, err := env.Upstream.Get(ctx, p, "doctor: list models", env.Upstream.ModelsPath(p))
		if err != nil {
			d.fromErr("auth", err)
			continue
		}
		ids, _ := upstream.ParseModelList(resp.Body)
		reachable[p] = true
		d.add(Check{Step: "auth", Status: "ok", Message: fmt.Sprintf("%s accepted the key (GET %s%s: %d models, %s)", label, ep.BaseURL, env.Upstream.ModelsPath(p), len(ids), time.Since(start).Round(time.Millisecond))})
	}

	// ComfyUI is optional: a skip or a warning, never a failure.
	ch := comfyui.Doctor(ctx, cfg.Timeout)
	d.add(Check{Step: "comfyui", Status: ch.Status, Message: ch.Message, Details: ch.Details, Hints: ch.Hints})

	// 5. models per tool
	for _, t := range tool.All() {
		if t.Model == nil {
			continue
		}
		if env.Upstream.Direct() && !reachable[t.Provider] {
			d.add(Check{Step: "model", Status: "skip", Message: fmt.Sprintf("%s: skipped, %s is not usable (see above)", t.Name, t.Provider)})
			continue
		}
		if !env.Upstream.Direct() && !reachable[upstream.OpenAI] {
			d.add(Check{Step: "model", Status: "skip", Message: t.Name + ": skipped, the proxy checks above failed"})
			continue
		}
		m, why, err := t.ResolveModel(ctx, env, "")
		if err != nil {
			e := errs.As(err)
			d.add(Check{Step: "model", Status: "warn", Message: t.Name + ": " + e.Message, Hints: e.Hints})
			continue
		}
		d.add(Check{Step: "model", Status: "ok", Message: fmt.Sprintf("%s → %s (%s)", t.Name, m, why)})
	}

	// 6. live
	if len(live) > 0 {
		dir := outDir
		if dir == "" {
			tmp, err := os.MkdirTemp("", "mediagen-doctor-")
			if err != nil {
				d.fromErr("live", errs.Wrap(errs.IO, err, "could not create a temp directory"))
				return d.report()
			}
			dir = tmp
		}
		env.Config.OutputDir = dir
		for _, name := range LiveNames {
			if !live[name] {
				continue
			}
			base, isEdit := strings.CutSuffix(name, "_edit")
			payload, t := livePayload(base)
			if t == nil {
				continue
			}
			if name == "speech" && os.Getenv("MEDIAGEN_DOCTOR_VOICE_ID") == "" {
				d.add(Check{Step: "live", Status: "skip", Message: "speech: needs a voice id", Hints: []string{"export MEDIAGEN_DOCTOR_VOICE_ID=<ElevenLabs voice id> to include speech"}})
				continue
			}
			if env.Upstream.Direct() && !reachable[t.Provider] || !env.Upstream.Direct() && !reachable[upstream.OpenAI] {
				d.add(Check{Step: "live", Status: "skip", Message: name + ": its endpoint failed the checks above"})
				continue
			}
			if base == "google_image" { // optional, so a proxy without it is not a failure
				if _, _, err := t.ResolveModel(ctx, env, ""); err != nil {
					d.add(Check{Step: "live", Status: "skip", Message: name + ": " + errs.As(err).Message})
					continue
				}
			}
			start := time.Now()
			res, err := t.Call(ctx, env, payload)
			if err == nil && isEdit { // edit the image just made, as an agent would
				res, err = editLive(ctx, env, base, res.Files[0].Path)
			}
			if err != nil {
				d.fromErr("live", err)
				continue
			}
			det := map[string]any{}
			for _, f := range res.Files {
				det["file"] = fmt.Sprintf("%s (%s, %s)", f.Path, f.MIMEType, humanBytes(f.Bytes))
			}
			if m, ok := res.Meta["model"]; ok {
				det["model"] = m
			}
			d.add(Check{Step: "live", Status: "ok", Message: fmt.Sprintf("%s generated in %s", name, time.Since(start).Round(time.Millisecond)), Details: det})
		}
	}
	return d.report()
}

func health(ctx context.Context, u string, timeout time.Duration) Check {
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 20*time.Second))
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Check{Step: "server", Status: "fail", Message: "could not reach " + u, Details: map[string]any{"cause": err.Error()},
			Hints: []string{"check MEDIAGEN_PROXY_URL, your network/VPN, and that the proxy is running", "try: curl -sS " + u}}
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return Check{Step: "server", Status: "warn", Message: fmt.Sprintf("%s answered HTTP %d", u, resp.StatusCode),
			Hints: []string{"the server is up but /health is not healthy; the proxy's admin status page has details"}}
	}
	return Check{Step: "server", Status: "ok", Message: fmt.Sprintf("%s is up (%s)", u, time.Since(start).Round(time.Millisecond))}
}

// editLive changes a generated image with the same provider's edit tool.
func editLive(ctx context.Context, env *tool.Env, generator, path string) (*tool.Result, error) {
	args := map[string]any{"prompt": "Make the floppy disk red. Change nothing else.", "images": []string{path}, "output_name": "doctor-" + generator + "-edited"}
	if generator == "image" {
		args["quality"], args["size"] = "low", "1024x1024"
	}
	t, _ := tool.Get(generator + "_edit")
	b, _ := json.Marshal(args)
	return t.Call(ctx, env, b)
}

func livePayload(name string) (json.RawMessage, *tool.Tool) {
	var tn, p string
	switch name {
	case "sfx":
		tn, p = "sound_effect", `{"text":"short retro 8-bit coin pickup","duration_seconds":0.5,"output_name":"doctor-sfx"}`
	case "image":
		tn, p = "image_generate", `{"prompt":"a small green pixel-art floppy disk icon on black","quality":"low","size":"1024x1024","output_name":"doctor-image"}`
	case "google_image":
		tn, p = "google_image_generate", `{"prompt":"A small green pixel-art floppy disk icon on black","aspect_ratio":"1:1","output_name":"doctor-google-image"}`
	case "music":
		tn, p = "music_compose", `{"prompt":"three-second cheerful chiptune jingle","music_length_ms":3000,"force_instrumental":true,"output_name":"doctor-music"}`
	case "speech":
		b, _ := json.Marshal(map[string]string{"text": "mediagen speech test.", "voice_id": os.Getenv("MEDIAGEN_DOCTOR_VOICE_ID"), "output_name": "doctor-speech"})
		tn, p = "speech", string(b)
	}
	t, _ := tool.Get(tn)
	return json.RawMessage(p), t
}

func humanBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
