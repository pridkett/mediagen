// Package diag checks that mediagen can reach its upstream: settings, keys
// (including 1Password lookups), server health, auth, the model each tool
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

// Run checks everything. live names the tiny generations to make (sfx,
// image, music, speech); outDir is where they go ("" = a temp dir). emit, if
// set, is called as each step finishes.
func Run(ctx context.Context, env *tool.Env, live map[string]bool, outDir string, emit func(Check)) Report {
	d := &doctor{emit: emit}
	cfg := env.Config
	d.add(Check{Step: "settings", Status: "ok", Message: fmt.Sprintf("mode %s (%s)", cfg.Mode, cfg.ModeReason),
		Details: map[string]any{"output_dir": cfg.OutputDir, "timeout": cfg.Timeout.String()}})

	providers := []upstream.Provider{upstream.OpenAI, upstream.ElevenLabs}
	if !env.Upstream.Direct() {
		providers = []upstream.Provider{upstream.OpenAI} // one endpoint serves both
	}
	reachable := map[upstream.Provider]bool{}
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
				d.add(Check{Step: "key", Status: "warn", Message: fmt.Sprintf("%s: %s is not set, so %s tools are unavailable in direct mode", label, ep.KeyVar, p),
					Hints: []string{fmt.Sprintf("export %s (or %s), or an op:// reference, to use %s directly", ep.KeyVar, strings.TrimPrefix(ep.KeyVar, "MEDIAGEN_"), p)}})
				continue
			}
			d.fromErr("key", err)
			continue
		}
		src := config.Source(ep.KeyVar)
		how := "set"
		if strings.HasPrefix(config.Raw(ep.KeyVar), "op://") {
			how = "resolved from 1Password"
		}
		d.add(Check{Step: "key", Status: "ok", Message: fmt.Sprintf("%s: %s %s", label, src, how)})

		// 3. server reachable
		if !env.Upstream.Direct() {
			if c := health(ctx, ep.BaseURL+"/health", cfg.Timeout); c.Status != "ok" {
				d.add(c)
				continue
			} else {
				d.add(c)
			}
		}
		// 4. auth: GET /v1/models
		start := time.Now()
		resp, err := env.Upstream.Get(ctx, p, "doctor: list models", "/v1/models")
		if err != nil {
			d.fromErr("auth", err)
			continue
		}
		ids, _ := upstream.ParseModelList(resp.Body)
		reachable[p] = true
		d.add(Check{Step: "auth", Status: "ok", Message: fmt.Sprintf("%s accepted the key (GET %s/v1/models: %d models, %s)", label, ep.BaseURL, len(ids), time.Since(start).Round(time.Millisecond))})
	}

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
		for _, name := range []string{"sfx", "image", "music", "speech"} {
			if !live[name] {
				continue
			}
			payload, t := livePayload(name)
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
			start := time.Now()
			res, err := t.Call(ctx, env, payload)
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

func livePayload(name string) (json.RawMessage, *tool.Tool) {
	var tn, p string
	switch name {
	case "sfx":
		tn, p = "sound_effect", `{"text":"short retro 8-bit coin pickup","duration_seconds":0.5,"output_name":"doctor-sfx"}`
	case "image":
		tn, p = "image_generate", `{"prompt":"a small green pixel-art floppy disk icon on black","quality":"low","size":"1024x1024","output_name":"doctor-image"}`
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
