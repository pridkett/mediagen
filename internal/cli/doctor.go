package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

// check is one doctor step.
type check struct {
	Step    string         `json:"step"`
	Status  string         `json:"status"` // ok, fail, warn, skip
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	Hints   []string       `json:"hints,omitempty"`
}

type doctor struct {
	checks    []check
	failed    bool
	firstKind errs.Kind
}

func (d *doctor) add(c check) {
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
	if !g.json {
		printCheck(c)
	}
}

func (d *doctor) fromErr(step string, err error) {
	e := errs.As(err)
	det := map[string]any{"kind": e.Kind}
	if e.Cause != nil {
		det["cause"] = e.Cause.Error()
	}
	for _, f := range e.Fields {
		det[f.Name] = f.Value
	}
	d.add(check{Step: step, Status: "fail", Message: e.Message, Details: det, Hints: e.Hints})
}

func printCheck(c check) {
	mark := map[string]string{"ok": green("✓"), "fail": red("✗"), "warn": yellow("!"), "skip": dim("–")}[c.Status]
	fmt.Printf("%s %s %s\n", mark, bold(fmt.Sprintf("%-10s", c.Step)), c.Message)
	for _, k := range sortedKeys(c.Details) {
		v := c.Details[k]
		s := fmt.Sprint(v)
		switch reflect.ValueOf(v).Kind() {
		case reflect.Map, reflect.Slice, reflect.Struct:
			b, _ := json.Marshal(v)
			s = string(b)
		}
		fmt.Printf("    %s %s\n", dim(fmt.Sprintf("%-12s", k+":")), s)
	}
	for _, h := range c.Hints {
		fmt.Printf("    %s %s\n", yellow("→"), wrap(h, 70, "      "))
	}
}

func runDoctor(ctx context.Context, args []string) error {
	fs := newFlags("doctor")
	live := fs.String("live", "", "")
	out := fs.String("out", "", "")
	if err := parseFlags(fs, "doctor", args, map[string]bool{"live": true, "out": true}); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr("doctor takes no positional arguments, got %q", fs.Args()).Hint("did you mean --live %s?", strings.Join(fs.Args(), ","))
	}
	liveSet, err := parseLive(*live)
	if err != nil {
		return err
	}
	d := &doctor{}
	if !g.json {
		fmt.Println(bold("mediagen doctor") + dim(" — checking settings, keys, server, auth and models"))
		fmt.Println()
	}

	// 1. settings
	env, err := newEnv(*out)
	if err != nil {
		d.fromErr("settings", err)
		return d.finish()
	}
	cfg := env.Config
	d.add(check{Step: "settings", Status: "ok", Message: fmt.Sprintf("mode %s (%s)", cfg.Mode, cfg.ModeReason),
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
				d.add(check{Step: "key", Status: "warn", Message: fmt.Sprintf("%s: %s is not set, so %s tools are unavailable in direct mode", label, ep.KeyVar, p),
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
		d.add(check{Step: "key", Status: "ok", Message: fmt.Sprintf("%s: %s %s", label, src, how)})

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
		d.add(check{Step: "auth", Status: "ok", Message: fmt.Sprintf("%s accepted the key (GET %s/v1/models: %d models, %s)", label, ep.BaseURL, len(ids), time.Since(start).Round(time.Millisecond))})
	}

	// 5. models per tool
	for _, t := range tool.All() {
		if t.Model == nil {
			continue
		}
		if env.Upstream.Direct() && !reachable[t.Provider] {
			d.add(check{Step: "model", Status: "skip", Message: fmt.Sprintf("%s: skipped, %s is not usable (see above)", t.Name, t.Provider)})
			continue
		}
		if !env.Upstream.Direct() && !reachable[upstream.OpenAI] {
			d.add(check{Step: "model", Status: "skip", Message: t.Name + ": skipped, the proxy checks above failed"})
			continue
		}
		m, why, err := t.ResolveModel(ctx, env, "")
		if err != nil {
			e := errs.As(err)
			d.add(check{Step: "model", Status: "warn", Message: t.Name + ": " + e.Message, Hints: e.Hints})
			continue
		}
		d.add(check{Step: "model", Status: "ok", Message: fmt.Sprintf("%s → %s (%s)", t.Name, m, why)})
	}

	// 6. live
	if len(liveSet) > 0 {
		dir := *out
		if dir == "" {
			tmp, err := os.MkdirTemp("", "mediagen-doctor-")
			if err != nil {
				d.fromErr("live", errs.Wrap(errs.IO, err, "could not create a temp directory"))
				return d.finish()
			}
			dir = tmp
		}
		env.Config.OutputDir = dir
		for _, name := range []string{"sfx", "image", "music", "speech"} {
			if !liveSet[name] {
				continue
			}
			payload, t := livePayload(name)
			if t == nil {
				continue
			}
			if name == "speech" && os.Getenv("MEDIAGEN_DOCTOR_VOICE_ID") == "" {
				d.add(check{Step: "live", Status: "skip", Message: "speech: needs a voice id", Hints: []string{"export MEDIAGEN_DOCTOR_VOICE_ID=<ElevenLabs voice id> to include speech"}})
				continue
			}
			if env.Upstream.Direct() && !reachable[t.Provider] || !env.Upstream.Direct() && !reachable[upstream.OpenAI] {
				d.add(check{Step: "live", Status: "skip", Message: name + ": its endpoint failed the checks above"})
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
			d.add(check{Step: "live", Status: "ok", Message: fmt.Sprintf("%s generated in %s", name, time.Since(start).Round(time.Millisecond)), Details: det})
		}
	} else if !g.json {
		fmt.Println(dim("\n  (no live generation; add --live sfx to make a real 0.5 s sound, or --live all)"))
	}
	return d.finish()
}

func (d *doctor) finish() error {
	if g.json {
		if err := printJSON(map[string]any{"ok": !d.failed, "checks": d.checks}); err != nil {
			return err
		}
	} else {
		fmt.Println()
		if d.failed {
			fmt.Println(red(bold("✗ some checks failed")) + " — the → lines under each one say what to do. `mediagen help testing` has more.")
		} else {
			fmt.Println(green(bold("✓ all checks passed")))
		}
	}
	if d.failed {
		return silentExit(errs.ExitCode(d.firstKind))
	}
	return nil
}

func health(ctx context.Context, u string, timeout time.Duration) check {
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 20*time.Second))
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return check{Step: "server", Status: "fail", Message: "could not reach " + u, Details: map[string]any{"cause": err.Error()},
			Hints: []string{"check MEDIAGEN_PROXY_URL, your network/VPN, and that the proxy is running", "try: curl -sS " + u}}
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return check{Step: "server", Status: "warn", Message: fmt.Sprintf("%s answered HTTP %d", u, resp.StatusCode),
			Hints: []string{"the server is up but /health is not healthy; the proxy's admin status page has details"}}
	}
	return check{Step: "server", Status: "ok", Message: fmt.Sprintf("%s is up (%s)", u, time.Since(start).Round(time.Millisecond))}
}

func parseLive(s string) (map[string]bool, error) {
	out := map[string]bool{}
	if s == "" {
		return out, nil
	}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(strings.ToLower(p))
		switch p {
		case "all":
			for _, k := range []string{"sfx", "image", "music", "speech"} {
				out[k] = true
			}
		case "sfx", "image", "music", "speech":
			out[p] = true
		case "":
		default:
			return nil, usageErr("--live: unknown check %q", p).Hint("use a comma list of sfx, image, music, speech, or all")
		}
	}
	return out, nil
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
