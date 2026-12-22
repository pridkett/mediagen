// Package tool is mediagen's core: a registry of self-describing tools that
// both the MCP server and the CLI call. A provider (OpenAI and Google images, ElevenLabs,
// later ComfyUI workflows) adds tools with Register; nothing else in the
// program knows which providers exist.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/upstream"
)

// Env is what a tool gets to do its work.
type Env struct {
	Config   *config.Config
	Upstream *upstream.Client
}

// Example is a worked call shown in help.
type Example struct {
	Title string
	Args  string // JSON object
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
	// Provider is the upstream API family, or "" for local/info tools.
	Provider upstream.Provider
	// Endpoint is the upstream path, for docs ("/v1/images/generations").
	Endpoint string
	// Schema is the JSON Schema (draft 2020-12) of the arguments. It must be an
	// object schema. Every field should have a description, and enums and
	// defaults wherever the upstream API has them: this is the documentation.
	Schema json.RawMessage
	// Model, when set, adds a "model" argument.
	Model *ModelSpec
	// WritesFiles adds the output_name / output_subdir arguments.
	WritesFiles bool
	// ReadOnly marks tools that change nothing (MCP readOnlyHint).
	ReadOnly bool
	// Examples are shown by `mediagen help TOOL`.
	Examples []Example
	// Output describes what the tool returns, for help.
	Output string
	// Check runs extra validation after the schema passes (combinations the
	// schema can't express without top-level oneOf).
	Check func(args Args) error
	// Run does the work. args has been validated against Schema.
	Run func(ctx context.Context, env *Env, args Args) (*Result, error)

	once     sync.Once
	full     map[string]any
	order    []string
	resolved *jsonschema.Resolved
	err      error
}

// ModelSpec says how the "model" argument defaults.
type ModelSpec struct {
	// Env is the variable that names the default model.
	Env string
	// Match picks candidate aliases from the proxy's GET /v1/models, best first.
	Match func(alias string) bool
	// Prefer ranks the matching aliases when no model is named: the first
	// entry that some alias contains wins. Empty takes the first match.
	Prefer []string
	// Hint describes what kind of alias to pass (proxy mode).
	Hint string
	// DirectDefault is the provider model id used in direct mode.
	DirectDefault string
	// DirectChoices lists known provider model ids, for docs.
	DirectChoices []string
}

// Result is what a tool produced.
type Result struct {
	// Files written to disk.
	Files []File `json:"files,omitempty"`
	// Meta is provider metadata (model, usage, cost hints, ids).
	Meta map[string]any `json:"meta,omitempty"`
	// Data is structured output for tools that don't write files.
	Data any `json:"data,omitempty"`
	// Notes are human-readable remarks.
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
	name = strings.ReplaceAll(strings.ToLower(name), "-", "_")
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

// Names lists every tool name and alias, for suggestions.
func Names() []string {
	var out []string
	for _, t := range All() {
		out = append(out, t.Name)
		out = append(out, t.Aliases...)
	}
	return out
}

// common argument schemas merged into tools.
var (
	modelProp = func(m *ModelSpec) map[string]any {
		d := "Model to use. Proxy mode (normal): a simple-llm-proxy alias (model_name). " + m.Hint +
			" Direct mode: the provider's own model id"
		if m.DirectDefault != "" {
			d += " (default " + m.DirectDefault + ")"
		}
		if len(m.DirectChoices) > 0 {
			d += ", e.g. " + strings.Join(m.DirectChoices, ", ")
		}
		d += ". If omitted: $" + m.Env + ", else (proxy) a matching alias this key may use. " +
			"Call list_models to see the aliases."
		return map[string]any{"type": "string", "minLength": 1, "description": d}
	}
	outputProps = map[string]any{
		"output_name": map[string]any{
			"type":        "string",
			"pattern":     `^[A-Za-z0-9._-]{1,80}$`,
			"description": "File name stem for the output (letters, digits, . _ -; no extension, no slashes). Default: a timestamp plus a slug of the prompt. Existing files are never overwritten; a numeric suffix is added.",
		},
		"output_subdir": map[string]any{
			"type":        "string",
			"pattern":     `^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`,
			"description": "Subdirectory under the output directory ($MEDIAGEN_OUTPUT_DIR) to write into, e.g. \"realms/sfx\". Relative only; \"..\" is rejected. Created if missing.",
		},
		"library": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"description":          "File the output in the media library as it is made (all optional; not sent to the provider). library_update can change these later.",
			"properties": map[string]any{
				"title": map[string]any{"type": "string", "maxLength": 200, "description": "Short human name."},
				"tags": map[string]any{"type": "array", "maxItems": 50, "items": map[string]any{"type": "string", "minLength": 1, "maxLength": 64},
					"description": "Tags, e.g. [\"door\", \"scene:tavern\"]. Use key:value for facets."},
				"group": map[string]any{"type": "string", "maxLength": 100, "description": "Group tying takes of one idea together."},
			},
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
		t.order = propertyOrder(t.Schema)
		props, _ := s["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
			s["properties"] = props
		}
		if t.Model != nil {
			if _, ok := props["model"]; !ok {
				props["model"] = modelProp(t.Model)
				t.order = append(t.order, "model")
			}
		}
		if t.WritesFiles {
			for _, k := range []string{"output_name", "output_subdir", "library"} {
				props[k] = outputProps[k]
				t.order = append(t.order, k)
			}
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

// PropertyOrder is the order fields appear in the schema file, then the
// common fields. Help lists fields in this order.
func (t *Tool) PropertyOrder() []string {
	t.schema()
	return t.order
}

// propertyOrder reads the top-level "properties" keys in file order.
func propertyOrder(raw []byte) []string {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	return ObjectKeys(top["properties"])
}

// ObjectKeys returns a JSON object's keys in document order.
func ObjectKeys(raw json.RawMessage) []string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return keys
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

// InputSchema returns the full JSON Schema. When models is non-empty, the
// model argument's description lists the aliases that match this tool.
func (t *Tool) InputSchema(models []string) map[string]any {
	s, _ := t.schema()
	matching := t.MatchingModels(models)
	if len(matching) == 0 {
		return s
	}
	// copy down to the model property so the cached schema is untouched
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

// MatchingModels filters a proxy alias list to the ones that suit this tool.
func (t *Tool) MatchingModels(models []string) []string {
	if t.Model == nil || t.Model.Match == nil {
		return nil
	}
	var out []string
	for _, m := range models {
		if t.Model.Match(m) {
			out = append(out, m)
		}
	}
	return out
}

// Args are validated arguments.
type Args map[string]any

// Prepare parses and validates raw JSON arguments. Errors explain every
// problem found, with the field's documentation.
func (t *Tool) Prepare(raw json.RawMessage) (Args, error) {
	s, err := t.schema()
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "tool %s has a broken schema", t.Name)
	}
	args := Args{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, errs.Wrap(errs.Usage, err, "arguments for %s are not a JSON object", t.Name).
				With("received", truncate(string(raw), 300)).
				Hint("pass a JSON object such as {\"prompt\": \"...\"}; `mediagen help %s` shows every field", t.Name)
		}
	}
	// Defaults in the schema document the upstream API's own defaults; they
	// are not filled in, so only what the caller set is sent upstream.
	if probs := check(s, map[string]any(args), ""); len(probs) > 0 {
		return nil, validationError(t, probs, args)
	}
	if err := t.resolved.Validate(map[string]any(args)); err != nil {
		return nil, errs.Wrap(errs.Validation, err, "invalid arguments for %s", t.Name).
			Hint("`mediagen help %s` lists every field with its type, allowed values and default", t.Name)
	}
	if t.Check != nil {
		if err := t.Check(args); err != nil {
			e := errs.As(err)
			if e.Kind == errs.Internal {
				e.Kind = errs.Validation
			}
			return nil, e.Hint("`mediagen help %s` lists every field", t.Name)
		}
	}
	return args, nil
}

// Call prepares and runs the tool.
func (t *Tool) Call(ctx context.Context, env *Env, raw json.RawMessage) (*Result, error) {
	args, err := t.Prepare(raw)
	if err != nil {
		return nil, err
	}
	if t.Model != nil {
		m, _, err := t.ResolveModel(ctx, env, args.String("model"))
		if err != nil {
			return nil, err
		}
		args["model"] = m
	}
	lib, _ := args["library"].(map[string]any)
	delete(args, "library")
	res, err := t.Run(ctx, env, args)
	if err != nil {
		e := errs.As(err)
		return nil, e.With("tool", t.Name).With("model", args.String("model"))
	}
	if len(lib) > 0 {
		for _, f := range res.Files {
			fileLibrary(f.Sidecar, lib)
		}
	}
	return res, nil
}

// fileLibrary adds the caller's library fields to a new sidecar. Best effort:
// the media file is already saved.
func fileLibrary(sidecar string, lib map[string]any) {
	if sidecar == "" {
		return
	}
	b, err := os.ReadFile(sidecar)
	if err != nil {
		return
	}
	var sc map[string]any
	if json.Unmarshal(b, &sc) != nil {
		return
	}
	block := map[string]any{"status": "candidate"}
	if old, ok := sc["library"].(map[string]any); ok {
		for k, v := range old { // what the provider recorded (e.g. kind)
			block[k] = v
		}
	}
	for k, v := range lib {
		block[k] = v
	}
	sc["library"] = block
	if out, err := json.MarshalIndent(sc, "", "  "); err == nil {
		_ = os.WriteFile(sidecar, append(out, '\n'), 0o644)
	}
}

// ResolveModel picks the model and says why: explicit, then $ENV, then (proxy)
// the first matching alias from the proxy or (direct) the provider default.
func (t *Tool) ResolveModel(ctx context.Context, env *Env, explicit string) (model, why string, err error) {
	direct := env.Upstream.Direct()
	norm := func(m string) string {
		if direct {
			// accept proxy-style "openai/gpt-image-..." names in direct mode
			if i := strings.Index(m, "/"); i >= 0 {
				return m[i+1:]
			}
		}
		return m
	}
	if explicit != "" {
		return norm(explicit), "the \"model\" argument", nil
	}
	if v := config.Raw(t.Model.Env); v != "" {
		return norm(v), "$" + config.Source(t.Model.Env), nil
	}
	if direct {
		if t.Model.DirectDefault != "" {
			return t.Model.DirectDefault, "direct-mode default", nil
		}
		return "", "", errs.New(errs.Validation, "%s needs a model in direct mode", t.Name).
			Hint("pass \"model\" or set $%s", t.Model.Env)
	}
	models, err := env.Upstream.Models(ctx)
	if err != nil {
		e := errs.As(err)
		if e.Kind != errs.Config {
			e.Hint("or skip the model lookup: pass \"model\" or set $%s", t.Model.Env)
		}
		return "", "", e
	}
	if matching := t.MatchingModels(models); len(matching) > 0 {
		for _, want := range t.Model.Prefer {
			for _, m := range matching {
				if strings.Contains(strings.ToLower(m), want) {
					return m, "best matching alias from the proxy", nil
				}
			}
		}
		return matching[0], "first matching alias from the proxy", nil
	}
	return "", "", errs.New(errs.Config, "no model alias for %s: this proxy key has none that looks right", t.Name).
		With("aliases_on_key", strings.Join(models, ", ")).
		With("looking_for", t.Model.Hint).
		Hint("if one of the aliases above is right, pass it as \"model\" or set $%s", t.Model.Env).
		Hint("otherwise add a suitable model to the proxy's model_list and to this app key's allowed_models")
}

// String returns a string argument or "".
func (a Args) String(k string) string {
	s, _ := a[k].(string)
	return s
}

// Has reports whether k was given.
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
