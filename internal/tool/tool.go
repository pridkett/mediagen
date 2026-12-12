// Package tool is mediagen's core: a registry of self-describing tools that
// both the MCP server and the CLI call. A provider (OpenAI images, ElevenLabs,
// later ComfyUI workflows) adds tools with Register; nothing else in the
// program knows which providers exist.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/pridkett/mediagen/internal/api"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
)

// Env is what a tool gets to do its work.
type Env struct {
	Config  *config.Config
	clients map[string]*api.Client
}

// NewEnv makes an Env. In proxy mode every provider shares one client.
func NewEnv(cfg *config.Config) *Env {
	env := &Env{Config: cfg, clients: map[string]*api.Client{}}
	if cfg.Mode == config.ModeDirect {
		for _, p := range []string{config.OpenAI, config.ElevenLabs} {
			env.clients[p] = api.New(cfg, cfg.Endpoint(p))
		}
		return env
	}
	c := api.New(cfg, cfg.Endpoint(""))
	env.clients[config.OpenAI], env.clients[config.ElevenLabs] = c, c
	return env
}

// API returns the client for a provider (config.OpenAI, config.ElevenLabs).
func (env *Env) API(provider string) *api.Client { return env.clients[provider] }

// Clients returns each distinct client: one in proxy mode, two in direct mode.
func (env *Env) Clients() []*api.Client {
	if env.Config.Mode == config.ModeDirect {
		return []*api.Client{env.clients[config.OpenAI], env.clients[config.ElevenLabs]}
	}
	return []*api.Client{env.clients[config.OpenAI]}
}

// Example is a documented, working payload.
type Example struct {
	Note    string `json:"note"`
	Payload string `json:"payload"`
}

// Tool is one callable operation.
type Tool struct {
	// Name is the MCP tool name, e.g. "image_generate".
	Name string
	// Title is a short human name.
	Title string
	// Description tells an agent what the tool does and how to use it well.
	Description string
	// Aliases are extra CLI command names ("image", "sfx").
	Aliases []string
	// Schema is the JSON Schema (draft 2020-12) of the arguments. It must be an
	// object schema. Every field should have a description, and enums and
	// defaults wherever the upstream API has them: this is the documentation.
	Schema json.RawMessage
	// Model, when set, adds a "model" argument resolved through the proxy's
	// alias list. Leave nil for tools that take no model.
	Model *ModelSpec
	// WritesFiles adds the output_name / output_subdir arguments.
	WritesFiles bool
	// ReadOnly marks tools that change nothing (MCP readOnlyHint).
	ReadOnly bool
	// Examples are working payloads for the help and the MCP schema.
	Examples []Example
	// Check, when set, tests what a schema can't say (fields that exclude each
	// other, files that must exist). It runs before anything is sent.
	Check func(args Args) error
	// Run does the work. args has been validated against Schema.
	Run func(ctx context.Context, env *Env, args Args) (*Result, error)

	once     sync.Once
	full     map[string]any
	resolved *jsonschema.Resolved
	err      error
}

// ModelSpec says how the "model" argument defaults.
type ModelSpec struct {
	// Provider serves this model in direct mode (config.OpenAI, ...).
	Provider string
	// Direct is the default model in direct mode.
	Direct string
	// Env is the variable that names the default alias.
	Env string
	// Match picks candidate aliases from GET /v1/models, best first.
	Match func(alias string) bool
	// Hint describes what kind of alias to pass, for the schema.
	Hint string
}

// Result is what a tool produced.
type Result struct {
	// Files written to disk.
	Files []File `json:"files,omitempty"`
	// Meta is provider metadata (model, usage, cost hints, ids).
	Meta map[string]any `json:"meta,omitempty"`
	// Data is structured output for tools that don't write files.
	Data any `json:"data,omitempty"`
	// Notes are human-readable remarks ("background was ignored because…").
	Notes []string `json:"notes,omitempty"`
}

// File is one saved output.
type File struct {
	Path     string `json:"path"`
	MIMEType string `json:"mime_type"`
	Bytes    int    `json:"bytes"`
	// Sidecar is the JSON file holding the request and metadata.
	Sidecar string `json:"sidecar,omitempty"`
	// Preview is a small JPEG of an image output, for MCP clients to look at.
	Preview []byte `json:"-"`
}

var (
	mu       sync.RWMutex
	registry = map[string]*Tool{}
)

// Register adds a tool. It panics on a bad schema so mistakes show at startup.
func Register(t *Tool) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[t.Name]; dup {
		panic("tool registered twice: " + t.Name)
	}
	if _, err := t.schema(); err != nil {
		panic(fmt.Sprintf("tool %s: %v", t.Name, err))
	}
	registry[t.Name] = t
}

// All returns every tool, sorted by name.
func All() []*Tool {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]*Tool, 0, len(registry))
	for _, t := range registry {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get finds a tool by name or alias (dashes and underscores are equivalent).
func Get(name string) (*Tool, bool) {
	name = strings.ReplaceAll(name, "-", "_")
	mu.RLock()
	defer mu.RUnlock()
	if t, ok := registry[name]; ok {
		return t, true
	}
	for _, t := range registry {
		for _, a := range t.Aliases {
			if strings.ReplaceAll(a, "-", "_") == name {
				return t, true
			}
		}
	}
	return nil, false
}

// common argument schemas merged into tools.
var (
	modelProp = func(m *ModelSpec) map[string]any {
		return map[string]any{
			"type": "string",
			"description": "Model to use: an alias from simple-llm-proxy, or in direct mode the provider's own model ID. " + m.Hint +
				" If omitted: $" + m.Env + ", else the first matching alias this key may use (direct mode: " + m.Direct + "). " +
				"Call list_models to see every alias.",
		}
	}
	outputProps = map[string]any{
		"output_name": map[string]any{
			"type":        "string",
			"pattern":     `^[A-Za-z0-9._-]{1,80}$`,
			"description": "File name stem for the output (no extension, no slashes). Default: a timestamp plus a slug of the prompt. Existing files are never overwritten; a numeric suffix is added.",
		},
		"output_subdir": map[string]any{
			"type":        "string",
			"pattern":     `^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`,
			"description": "Subdirectory under the output directory ($MEDIAGEN_OUTPUT_DIR) to write into, e.g. \"realms/sfx\". Relative only; \"..\" is rejected.",
		},
	}
)

// schema returns the tool's full schema with the common properties merged in.
func (t *Tool) schema() (map[string]any, error) {
	t.once.Do(func() {
		var s map[string]any
		if err := json.Unmarshal(t.Schema, &s); err != nil {
			t.err = fmt.Errorf("schema is not JSON: %w", err)
			return
		}
		if s["type"] != "object" {
			t.err = fmt.Errorf("schema must be an object schema")
			return
		}
		props, _ := s["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
			s["properties"] = props
		}
		if t.Model != nil {
			if _, ok := props["model"]; !ok {
				props["model"] = modelProp(t.Model)
			}
		}
		if t.WritesFiles {
			for k, v := range outputProps {
				props[k] = v
			}
		}
		if len(t.Examples) > 0 {
			ex := make([]any, len(t.Examples))
			for i, e := range t.Examples {
				if err := json.Unmarshal([]byte(e.Payload), &ex[i]); err != nil {
					t.err = fmt.Errorf("example %d is not JSON: %w", i+1, err)
					return
				}
			}
			s["examples"] = ex
		}
		if _, ok := s["$schema"]; !ok {
			s["$schema"] = "https://json-schema.org/draft/2020-12/schema"
		}
		raw, _ := json.Marshal(s)
		var js jsonschema.Schema
		if err := json.Unmarshal(raw, &js); err != nil {
			t.err = fmt.Errorf("schema: %w", err)
			return
		}
		t.resolved, t.err = js.Resolve(nil)
		t.full = s
	})
	return t.full, t.err
}

// InputSchema returns the full JSON Schema. When models is non-empty, the
// model argument's description lists the aliases that match this tool.
func (t *Tool) InputSchema(models []string) map[string]any {
	s, _ := t.schema()
	if t.Model == nil || len(models) == 0 {
		return s
	}
	matching := t.Matching(models)
	if len(matching) == 0 {
		return s
	}
	// shallow copy down to the model property so the cached schema is untouched
	cp := make(map[string]any, len(s))
	for k, v := range s {
		cp[k] = v
	}
	props := make(map[string]any)
	for k, v := range s["properties"].(map[string]any) {
		props[k] = v
	}
	mp := make(map[string]any)
	for k, v := range props["model"].(map[string]any) {
		mp[k] = v
	}
	mp["description"] = mp["description"].(string) + " Aliases this key may use for this tool: " + strings.Join(matching, ", ") + "."
	mp["examples"] = matching
	props["model"] = mp
	cp["properties"] = props
	return cp
}

// Args are validated arguments.
type Args map[string]any

// Prepare parses and validates raw JSON arguments.
func (t *Tool) Prepare(raw json.RawMessage) (Args, error) {
	if _, err := t.schema(); err != nil {
		return nil, err
	}
	args := Args{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &diag.Error{Code: "invalid_payload", Message: "the payload for " + t.Name + " must be a JSON object: " + err.Error(),
				Exit: diag.ExitUsage, Help: "mediagen help payloads", Err: err}
		}
	}
	// Defaults in the schema document the upstream API's own defaults; they
	// are not filled in here, so only what the caller set is sent upstream.
	m := map[string]any(args)
	if err := t.resolved.Validate(m); err != nil {
		return nil, t.invalid(m, err)
	}
	if t.Check != nil {
		if err := t.Check(args); err != nil {
			return nil, err
		}
	}
	return Args(m), nil
}

// Call prepares and runs the tool.
func (t *Tool) Call(ctx context.Context, env *Env, raw json.RawMessage) (*Result, error) {
	args, err := t.Prepare(raw)
	if err != nil {
		return nil, err
	}
	if t.Model != nil {
		m, err := t.ResolveModel(ctx, env, args.String("model"))
		if err != nil {
			return nil, err
		}
		args["model"] = m
	}
	res, err := t.Run(ctx, env, args)
	if err != nil {
		d := diag.From(err).With("tool", t.Name)
		if t.Model != nil {
			d = d.With("model", args["model"])
			if d.Code == "model_not_found" {
				if models, err := env.API(t.Model.Provider).Models(ctx); err == nil {
					d = d.With("models_for_this_tool", t.Matching(models))
				}
			}
		}
		return nil, d
	}
	return res, nil
}

// Command is the shortest CLI name.
func (t *Tool) Command() string {
	if len(t.Aliases) > 0 {
		return t.Aliases[0]
	}
	return t.Name
}

// Matching picks the models that suit this tool.
func (t *Tool) Matching(models []string) []string {
	out := []string{}
	for _, m := range models {
		if t.Model != nil && t.Model.Match(m) {
			out = append(out, m)
		}
	}
	return out
}

// ResolveModel picks the model: explicit, then $ENV, then the first matching
// alias from the proxy (or the provider's default in direct mode).
func (t *Tool) ResolveModel(ctx context.Context, env *Env, explicit string) (string, error) {
	m := explicit
	if m == "" {
		m = config.Raw(t.Model.Env)
	}
	client := env.API(t.Model.Provider)
	if client.Endpoint().Direct() {
		if m == "" {
			m = t.Model.Direct
		}
		// proxy aliases are often "provider/model"; the provider wants "model"
		return strings.TrimPrefix(m, t.Model.Provider+"/"), nil
	}
	if m != "" {
		return m, nil
	}
	models, err := client.Models(ctx)
	if err != nil {
		return "", diag.From(err).With("tool", t.Name).With("while", "listing models to choose a default, because no model was given and $"+t.Model.Env+" is unset")
	}
	if match := t.Matching(models); len(match) > 0 {
		return match[0], nil
	}
	return "", &diag.Error{Code: "no_model", Message: "no model for " + t.Name + ": none was given and none of this key's aliases suits it",
		Details: map[string]any{"tool": t.Name, "variable": t.Model.Env, "aliases_this_key_may_use": models},
		Causes:  []string{"The proxy has no deployment for this kind of model, or the app key's allowed_models leaves it out.", "The alias has a name mediagen doesn't recognise."},
		Fixes: []string{"If one of the aliases listed is right, pass it: --set model=ALIAS, or export " + t.Model.Env + "=ALIAS", t.Model.Hint,
			"Otherwise add a deployment to simple-llm-proxy and allow it for this key."},
		Help: "mediagen help connections", Exit: diag.ExitConfig}
}

// String returns a string argument or "".
func (a Args) String(k string) string {
	s, _ := a[k].(string)
	return s
}

// Has reports whether k was given (or defaulted).
func (a Args) Has(k string) bool {
	_, ok := a[k]
	return ok
}

// Without returns a copy minus the named keys (used to build upstream bodies).
func (a Args) Without(keys ...string) map[string]any {
	out := make(map[string]any, len(a))
	for k, v := range a {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}
