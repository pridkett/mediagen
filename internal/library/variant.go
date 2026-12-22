package library

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// Roles a variant can have.
var Roles = []string{"complement", "replacement"}

// VariantOptions describe how to make more takes of an item.
type VariantOptions struct {
	N         int            // how many takes (separate provider calls)
	Role      string         // complement (default) or replacement
	Prompt    string         // replaces the prompt
	PromptAdd string         // appended to the prompt
	Set       map[string]any // fields merged over the stored request
	Reference bool           // images: send the original to the edit tool of the same provider
}

// VariantReport lists the new takes.
type VariantReport struct {
	Of      string           `json:"of"`
	Group   string           `json:"group"`
	Role    string           `json:"role"`
	Tool    string           `json:"tool"`
	Request map[string]any   `json:"request"`
	Items   []map[string]any `json:"items"`
	Notes   []string         `json:"notes,omitempty"`
}

// generators maps a kind to the tool and main field used when an item has no
// stored request (files that came from elsewhere).
var generators = map[string][2]string{
	"sfx":   {"sound_effect", "text"},
	"music": {"music_compose", "prompt"},
	"image": {"image_generate", "prompt"},
}

// Plan works out the tool and arguments for a variant without running it.
func (l *Library) Plan(it *Item, o VariantOptions) (*tool.Tool, map[string]any, error) {
	req := map[string]any{}
	for k, v := range it.Request {
		req[k] = v
	}
	toolName := it.Tool
	if _, ok := tool.Get(toolName); !ok || len(req) == 0 {
		g, ok := generators[it.Kind]
		prompt := firstNonEmpty(o.Prompt, it.Prompt)
		if !ok || prompt == "" {
			return nil, nil, errs.New(errs.Validation, "no way to remake this item").With("id", it.ID).With("kind", it.Kind).
				Hint("an item can be remade when its sidecar has the request that made it, or when it is an sfx, music or image item with a prompt").
				Hint("pass a prompt (CLI: --prompt \"...\"); for a file that came from elsewhere, set its kind first if needed: mediagen lib set ID kind=sfx")
		}
		toolName = g[0]
		req = map[string]any{g[1]: prompt}
		if it.Model != "" {
			req["model"] = it.Model
		}
		if it.Kind == "sfx" && it.Seconds > 0 && it.Seconds <= 30 {
			req["duration_seconds"] = it.Seconds
		}
	}
	main := "prompt"
	if _, ok := req["text"]; ok {
		main = "text"
	}
	if o.Reference {
		if it.Kind != "image" {
			return nil, nil, errs.New(errs.Validation, "reference only works for images").With("kind", it.Kind)
		}
		p, _ := req["prompt"].(string)
		if p == "" {
			p = it.Prompt
		}
		req = map[string]any{"prompt": p, "images": []any{it.Path}}
		keep, editor := []string{"size", "quality", "background", "output_format", "model"}, "image_edit"
		if strings.HasPrefix(it.Tool, "google_image_") {
			keep, editor = []string{"aspect_ratio", "image_size", "background", "output_format", "thinking_level", "model"}, "google_image_edit"
		}
		for _, k := range keep {
			if v, ok := it.Request[k]; ok {
				req[k] = v
			}
		}
		toolName, main = editor, "prompt"
	}
	if o.Prompt != "" {
		req[main] = o.Prompt
	}
	if o.PromptAdd != "" {
		cur, _ := req[main].(string)
		cur = strings.TrimRight(strings.TrimSpace(cur), ".,;")
		if cur == "" {
			req[main] = o.PromptAdd
		} else {
			req[main] = cur + ", " + o.PromptAdd
		}
	}
	for k, v := range o.Set {
		req[k] = v
	}
	if _, ok := req["n"]; ok {
		req["n"] = 1 // one take per call; N counts calls
	}
	delete(req, "output_name")
	delete(req, "output_subdir")
	t, ok := tool.Get(toolName)
	if !ok {
		return nil, nil, errs.New(errs.Validation, "the tool that made this item (%s) is not available", toolName).
			Hint("`mediagen tools` lists the tools this build has")
	}
	return t, req, nil
}

// Variant makes more takes of an item with the tool and request that made
// it (changed as asked). The new items join the original's group as
// candidates, next to the original file, with its tags.
func (l *Library) Variant(ctx context.Context, env *tool.Env, ref string, o VariantOptions) (*VariantReport, error) {
	it, err := l.Get(ref)
	if err != nil {
		return nil, err
	}
	if o.N <= 0 {
		o.N = 1
	}
	if o.N > 10 {
		return nil, errs.New(errs.Validation, "at most 10 takes at a time, got %d", o.N).Hint("each take is a paid provider call")
	}
	if o.Role == "" {
		o.Role = "complement"
	}
	if o.Role != "complement" && o.Role != "replacement" {
		return nil, errs.New(errs.Validation, "unknown role %q", o.Role).With("roles", strings.Join(Roles, ", "))
	}
	t, req, err := l.Plan(it, o)
	if err != nil {
		return nil, err
	}
	group := it.Meta.Group
	if group == "" {
		group = "g-" + it.ID
		m := it.Meta
		m.Group = group
		if err := l.writeMeta(it, m); err != nil {
			return nil, err
		}
	}
	// write next to the original, named after it
	cfg := *env.Config
	cfg.OutputDir = filepath.Dir(it.Path)
	venv := &tool.Env{Config: &cfg, Upstream: env.Upstream}
	stem := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
	if len(stem) > 70 {
		stem = stem[:70]
	}
	args := map[string]any{}
	for k, v := range req {
		args[k] = v
	}
	args["output_name"] = sanitizeStem(stem + "-v")
	raw, _ := json.Marshal(args)
	rep := &VariantReport{Of: it.ID, Group: group, Role: o.Role, Tool: t.Name, Request: req}
	for i := 0; i < o.N; i++ {
		res, err := t.Call(ctx, venv, raw)
		if err != nil {
			if len(rep.Items) > 0 {
				e := errs.As(err)
				var made []string
				for _, x := range rep.Items {
					made = append(made, x["id"].(string))
				}
				return nil, e.With("made_before_failing", strings.Join(made, ", "))
			}
			return nil, err
		}
		if _, err := l.Scan(); err != nil {
			return nil, err
		}
		for _, f := range res.Files {
			nit, err := l.Get(f.Path)
			if err != nil {
				if dup := l.duplicateOf(f.Path); dup != "" {
					rep.Notes = append(rep.Notes, filepath.Base(f.Path)+" came back identical to "+dup+"; it is not a new take")
					continue
				}
				return nil, err
			}
			m := nit.Meta
			m.Kind, m.Group, m.VariantOf, m.Role, m.Status = it.Kind, group, it.ID, o.Role, "candidate"
			m.Tags = addTags(nil, it.Meta.Tags)
			if it.Meta.Title != "" {
				m.Title = it.Meta.Title + " (variant)"
			}
			if err := l.writeMeta(nit, m); err != nil {
				return nil, err
			}
			rep.Items = append(rep.Items, detail(nit))
		}
	}
	return rep, nil
}

func sanitizeStem(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := b.String()
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

// ReplaceReport says what a replace did.
type ReplaceReport struct {
	Old      string          `json:"old"`
	New      string          `json:"new"`
	Exported []*ExportReport `json:"exported,omitempty"`
	Pending  []Use           `json:"pending,omitempty"` // games still shipping the old file
}

// Replace marks a better take as the one to use: the old item becomes
// "replaced", the new one "keep" in the same group. With export set, every
// game manifest that ships the old file gets the new take in its place,
// under the same file name.
func (l *Library) Replace(ctx context.Context, oldRef, newRef string, export bool, enc Encoder) (*ReplaceReport, error) {
	old, err := l.Get(oldRef)
	if err != nil {
		return nil, err
	}
	nu, err := l.Get(newRef)
	if err != nil {
		return nil, err
	}
	if old.ID == nu.ID {
		return nil, errs.New(errs.Validation, "an item can't replace itself").With("id", old.ID)
	}
	group := firstNonEmpty(old.Meta.Group, nu.Meta.Group, "g-"+old.ID)
	om := old.Meta
	om.Status, om.Group = "replaced", group
	if err := l.writeMeta(old, om); err != nil {
		return nil, err
	}
	nm := nu.Meta
	nm.Status, nm.Group, nm.Role = "keep", group, "replacement"
	if nm.VariantOf == "" {
		nm.VariantOf = old.ID
	}
	if err := l.writeMeta(nu, nm); err != nil {
		return nil, err
	}
	rep := &ReplaceReport{Old: old.ID, New: nu.ID}
	for _, u := range old.Meta.UsedIn {
		if !export || u.Path == "" {
			rep.Pending = append(rep.Pending, u)
			continue
		}
		er, err := l.Export(ctx, []string{nu.ID}, ExportOptions{Dir: filepath.Dir(u.Path), Game: u.Game, Replaces: old}, enc)
		if err != nil {
			e := errs.As(err)
			return nil, e.With("manifest", u.Path).Hint("the library already marks %s replaced by %s; fix the problem and run the replace again", old.ID, nu.ID)
		}
		rep.Exported = append(rep.Exported, er)
	}
	return rep, nil
}
