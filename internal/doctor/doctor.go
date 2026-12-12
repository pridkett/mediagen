// Package doctor tests a mediagen setup step by step without generating
// anything, so it costs nothing to run.
package doctor

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pridkett/mediagen/internal/api"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

// Statuses.
const (
	OK   = "ok"
	Warn = "warn" // works, with something missing
	Fail = "fail"
	Skip = "skip" // not tried because an earlier step failed
)

// Check is one step.
type Check struct {
	Name   string      `json:"name"`
	Status string      `json:"status"`
	Detail string      `json:"detail"`
	Error  *diag.Error `json:"error,omitempty"`
}

// Report is the outcome.
type Report struct {
	OK     bool     `json:"ok"`
	Mode   string   `json:"mode"`
	Checks []Check  `json:"checks"`
	Next   []string `json:"next_steps"`
}

// ExitCode is 0, or the first failure's exit code.
func (r *Report) ExitCode() int {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return c.Error.Exit
		}
	}
	return 0
}

func (r *Report) add(name, status, detail string) {
	r.Checks = append(r.Checks, Check{Name: name, Status: status, Detail: detail})
}

func (r *Report) fail(name string, err error) {
	d := diag.From(err)
	r.OK = false
	r.Checks = append(r.Checks, Check{Name: name, Status: Fail, Detail: d.Message, Error: d})
}

// Run performs the checks for env's mode.
func Run(ctx context.Context, env *tool.Env) *Report {
	r := &Report{OK: true, Mode: env.Config.Mode}
	if r.Mode == config.ModeDirect {
		r.add("mode", OK, "direct: requests go to OpenAI and ElevenLabs with your own keys")
	} else {
		r.add("mode", OK, "proxy: every request goes to simple-llm-proxy at "+env.Config.ProxyURL)
	}
	usable := 0
	for _, c := range env.Clients() {
		if r.endpoint(ctx, env, c) {
			usable++
		}
	}
	if usable == 0 && r.OK { // direct mode with no keys at all
		r.fail("keys", &diag.Error{Code: "missing_key", Message: "direct mode is on but neither provider has a key",
			Fixes: []string{"export MEDIAGEN_OPENAI_KEY=... for images", "export MEDIAGEN_ELEVENLABS_KEY=... for music, sound and speech",
				"Or go back to the proxy: unset MEDIAGEN_MODE and drop --mode direct."},
			Help: "mediagen help connections", Exit: diag.ExitConfig})
	}
	r.output(env.Config.OutputDir)
	r.next(env)
	return r
}

// endpoint tests one server: reachable, key accepted, a model for each tool.
// It reports whether the server can be used.
func (r *Report) endpoint(ctx context.Context, env *tool.Env, c *api.Client) bool {
	ep := c.Endpoint()
	prefix := ep.Name + ": "
	if ep.Direct() && config.Raw(ep.KeyVar) == "" {
		r.add(prefix+"key", Warn, fmt.Sprintf("%s is not set, so these tools are unavailable: %s", ep.KeyVar, strings.Join(toolNames(env, c), ", ")))
		return false
	}
	u, status, err := c.Ping(ctx)
	if err != nil {
		r.fail(prefix+"reachable", err)
		r.add(prefix+"key", Skip, "not tried: the server can't be reached")
		return false
	}
	if !ep.Direct() && status != 200 {
		r.add(prefix+"reachable", Warn, fmt.Sprintf("GET %s answered HTTP %d, not 200; this may not be simple-llm-proxy", u, status))
	} else {
		r.add(prefix+"reachable", OK, fmt.Sprintf("GET %s answered HTTP %d (sent without a key)", u, status))
	}
	if _, err := c.Key(); err != nil {
		r.fail(prefix+"key", err)
		return false
	}
	models, err := c.Models(ctx)
	if err != nil && diag.From(err).Code == "missing_permissions" {
		r.add(prefix+"key", Warn, "accepted, but it has no permission to list models (models_read); generation may still work")
	} else if err != nil {
		r.fail(prefix+"key", err)
		return false
	} else {
		r.add(prefix+"key", OK, fmt.Sprintf("%s accepted; it can see %d models", config.Source(ep.KeyVar), len(models)))
	}
	for _, t := range tool.All() {
		if t.Model == nil || env.API(t.Model.Provider) != c {
			continue
		}
		name := "model for " + t.Name
		m, err := t.ResolveModel(ctx, env, "")
		switch {
		case err != nil:
			r.add(name, Warn, diag.From(err).Message+". Set "+t.Model.Env+" or pass \"model\"")
		case models != nil && ep.Provider != config.ElevenLabs && !slices.Contains(models, m):
			r.add(name, Warn, fmt.Sprintf("%s, but it is not in the list of models this key may use", m))
		default:
			r.add(name, OK, m)
		}
	}
	return true
}

func toolNames(env *tool.Env, c *api.Client) []string {
	var out []string
	for _, t := range tool.All() {
		if t.Model != nil && env.API(t.Model.Provider) == c {
			out = append(out, t.Name)
		}
	}
	return out
}

// output proves the output directory is writable by writing to it.
func (r *Report) output(dir string) {
	const name = "output directory"
	bad := func(err error) {
		r.fail(name, &diag.Error{Code: "cannot_write_output", Message: fmt.Sprintf("cannot write to %s: %v", dir, err),
			Fixes: []string{"Choose another directory: export MEDIAGEN_OUTPUT_DIR=DIR, or --out DIR"},
			Help:  "mediagen help output", Exit: diag.ExitConfig, Err: err})
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		bad(err)
		return
	}
	f, err := os.CreateTemp(dir, ".mediagen-doctor-*")
	if err != nil {
		bad(err)
		return
	}
	f.Close()
	os.Remove(f.Name())
	r.add(name, OK, dir+" is writable")
}

func (r *Report) next(env *tool.Env) {
	if !r.OK {
		r.Next = []string{"Fix the first failed check, then run `mediagen doctor` again.", "Read `mediagen help connections`."}
		return
	}
	mode := ""
	if env.Config.Mode == config.ModeDirect && config.Raw("MEDIAGEN_MODE") != config.ModeDirect {
		mode = " --mode direct"
	}
	r.Next = []string{"Nothing was generated. To test a real generation (it costs a little):"}
	ready := map[string]bool{}
	for _, c := range r.Checks {
		ready[c.Name] = c.Status == OK
	}
	if ready["model for sound_effect"] {
		r.Next = append(r.Next, `mediagen sfx '{"text":"coin pickup","duration_seconds":0.5}'`+mode)
	}
	if ready["model for image_generate"] {
		r.Next = append(r.Next, `mediagen image "a red pixel-art heart" --set size=1024x1024 --set quality=low`+mode)
	}
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "check_connection",
		Title: "Test the setup (free)",
		Description: "Test mediagen's setup step by step: the server is reachable, the key is accepted, each tool has a " +
			"model, and the output directory is writable. Generates nothing and costs nothing. Run it first, or after " +
			"any connection or credential error; each failed check says what causes it and what to try.",
		Aliases:  []string{"doctor", "check", "test"},
		Schema:   []byte(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Run: func(ctx context.Context, env *tool.Env, _ tool.Args) (*tool.Result, error) {
			return &tool.Result{Data: Run(ctx, env)}, nil
		},
	})
}
