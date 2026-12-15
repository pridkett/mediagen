package library

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// Plan is a game's list of the media it needs, kept in the game's repository.
// Each entry is one sound or picture and the request that makes it. Its takes
// are library items in the group "<game>/<kind>/<id>". `mediagen help plans`
// documents the file.
type Plan struct {
	Path     string       `json:"-"`
	Title    string       `json:"title"`
	Game     string       `json:"game"`
	OnChange []string     `json:"on_change"`
	Groups   []*PlanGroup `json:"groups"`
}

// PlanGroup holds the entries made with one tool.
type PlanGroup struct {
	Kind     string         `json:"kind"`
	Title    string         `json:"title"`
	Tool     string         `json:"tool"`
	Start    bool           `json:"start"`
	Playing  []string       `json:"playing"`
	Defaults map[string]any `json:"defaults"`
	Entries  []*PlanEntry   `json:"entries"`
}

// PlanEntry is one thing the game needs.
type PlanEntry struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Detail   string          `json:"detail"`
	Note     string          `json:"note"`
	Request  map[string]any  `json:"request"`
	raw      json.RawMessage // as written, for on_change
}

func (e *PlanEntry) UnmarshalJSON(b []byte) error {
	type plain PlanEntry
	e.raw = slices.Clone(b)
	return json.Unmarshal(b, (*plain)(e))
}

// Plan names become folder names and parts of a group.
var planName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// ReadPlan loads and checks a plan.
func ReadPlan(path string) (*Plan, error) {
	abs, err := filepath.Abs(config.ExpandHome(path))
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "bad path").With("path", path)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not read the plan").With("path", abs).
			Hint("plans are listed in library.plans in the config file, or passed with --plan")
	}
	p := &Plan{Path: abs}
	if err := json.Unmarshal(b, p); err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the plan is not valid").With("path", abs).Hint("`mediagen help plans` shows the format")
	}
	bad := func(format string, args ...any) error {
		return errs.New(errs.Validation, format, args...).With("path", abs).Hint("`mediagen help plans` shows the format")
	}
	if !planName.MatchString(p.Game) {
		return nil, bad("the plan needs a \"game\" name made of letters, digits, . _ and -, got %q", p.Game)
	}
	if p.Title == "" {
		p.Title = p.Game
	}
	kinds := map[string]bool{}
	for _, g := range p.Groups {
		if !slices.Contains(Kinds, g.Kind) || kinds[g.Kind] {
			return nil, bad("each group needs its own kind (%s), got %q", strings.Join(Kinds, ", "), g.Kind)
		}
		kinds[g.Kind] = true
		if g.Title == "" {
			g.Title = g.Kind
		}
		if t, ok := tool.Get(g.Tool); !ok || !t.WritesFiles {
			return nil, bad("group %s needs the mediagen tool that makes it, got %q", g.Kind, g.Tool)
		}
		ids := map[string]bool{}
		for _, e := range g.Entries {
			if !planName.MatchString(e.ID) || ids[e.ID] {
				return nil, bad("each entry in %s needs its own \"id\" of letters, digits, . _ and -, got %q", g.Kind, e.ID)
			}
			ids[e.ID] = true
		}
	}
	return p, nil
}

// Plans reads the configured plans. Those that can't be read are reported in
// err, beside the ones that can.
func Plans(cfg *config.Config) ([]*Plan, error) {
	var out []*Plan
	var bad []error
	games := map[string]string{}
	for _, path := range cfg.Plans {
		p, err := ReadPlan(path)
		if err == nil && games[p.Game] == p.Path {
			continue // listed twice
		}
		if err == nil && games[p.Game] != "" {
			err = errs.New(errs.Validation, "two plans are for the game %q", p.Game).With("plans", games[p.Game]+", "+p.Path).
				Hint("takes are filed under the game's name, so each plan needs its own")
		}
		if err != nil {
			bad = append(bad, err)
			continue
		}
		games[p.Game] = p.Path
		out = append(out, p)
	}
	return out, errors.Join(bad...)
}

// FindPlan picks a configured plan by game name. With no name, there must be
// just one.
func FindPlan(cfg *config.Config, game string) (*Plan, error) {
	plans, err := Plans(cfg)
	var names []string
	for _, p := range plans {
		if p.Game == game {
			return p, nil
		}
		names = append(names, p.Game)
	}
	if err != nil {
		return nil, err
	}
	if game == "" && len(plans) == 1 {
		return plans[0], nil
	}
	if len(plans) == 0 {
		return nil, errs.New(errs.Config, "no plans are set up").
			Hint("add the plan's path to library.plans in %s, or pass --plan PATH", config.Path()).
			Hint("`mediagen help plans` explains plans")
	}
	if game == "" {
		return nil, errs.New(errs.Usage, "which plan?").With("plans", strings.Join(names, ", ")).Hint("pass --game NAME")
	}
	return nil, errs.New(errs.Validation, "no plan for %q", game).With("plans", strings.Join(names, ", "))
}

// Find returns an entry and its group. An empty kind searches every group.
func (p *Plan) Find(kind, id string) (*PlanGroup, *PlanEntry, error) {
	for _, g := range p.Groups {
		if kind != "" && g.Kind != kind {
			continue
		}
		for _, e := range g.Entries {
			if e.ID == id {
				return g, e, nil
			}
		}
	}
	return nil, nil, errs.New(errs.Validation, "the plan has no entry %q", strings.TrimPrefix(kind+"/"+id, "/")).With("plan", p.Path).
		Hint("`mediagen plan show` lists them")
}

// Request is an entry's whole request: the group's defaults, then its own.
func (g *PlanGroup) Request(e *PlanEntry) map[string]any {
	req := map[string]any{}
	maps.Copy(req, g.Defaults)
	maps.Copy(req, e.Request)
	return req
}

// RequestSeconds is how much audio a request asks for.
func RequestSeconds(req map[string]any) float64 {
	if ms, ok := req["music_length_ms"].(float64); ok {
		return ms / 1000
	}
	s, _ := req["duration_seconds"].(float64)
	return s
}

// Group is the library group that holds an entry's takes.
func (p *Plan) Group(kind, id string) string { return p.Game + "/" + kind + "/" + id }

// Dir is where an entry's new takes are written, inside the library.
func (p *Plan) Dir(root, kind, id string) string { return filepath.Join(root, p.Game, kind, id) }

// manifest names the plan in the used_in records it makes.
func (p *Plan) manifest() string {
	_, rel := GameOf(p.Path)
	return rel
}

var takeStem = regexp.MustCompile(`^take-(\d+)$`)

// TakeNumber is N for a file called take-N, else 0.
func TakeNumber(path string) int {
	if m := takeStem.FindStringSubmatch(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// Takes lists an entry's takes, oldest first.
func (p *Plan) Takes(l *Library, kind, id string) []*Item {
	var out []*Item
	group := p.Group(kind, id)
	for _, it := range l.items {
		if it.Meta.Group == group {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := TakeNumber(out[i].Path), TakeNumber(out[j].Path)
		if a != b && a > 0 && b > 0 {
			return a < b
		}
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out
}

// Usable reports whether a take still counts towards what an entry needs.
func Usable(it *Item) bool { s := it.Status(); return s != "reject" && s != "replaced" }

// Playing lists the files the game uses for an entry now, relative to the plan.
func (p *Plan) Playing(g *PlanGroup, id string) []string {
	out := []string{}
	for _, pattern := range g.Playing {
		found, _ := filepath.Glob(filepath.Join(filepath.Dir(p.Path), filepath.FromSlash(strings.ReplaceAll(pattern, "{id}", id))))
		for _, f := range found {
			rel, _ := filepath.Rel(filepath.Dir(p.Path), f)
			if !slices.Contains(out, filepath.ToSlash(rel)) {
				out = append(out, filepath.ToSlash(rel))
			}
		}
	}
	return out
}

// SaveRequest makes a request the entry's own in the plan file. Everything
// else in the file stays as it was.
func (p *Plan) SaveRequest(kind, id string, req map[string]any) error {
	changeMu.Lock()
	defer changeMu.Unlock()
	group, _, err := p.Find(kind, id)
	if err != nil {
		return err
	}
	t, _ := tool.Get(group.Tool)
	if _, err := t.Prepare(mustJSON(req)); err != nil {
		return err
	}
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not read the plan").With("path", p.Path)
	}
	err = errs.New(errs.Validation, "the plan changed while it was being saved").With("path", p.Path).Hint("reload the page and try again")
	top, perr := parseObject(p.Path, b)
	if perr != nil {
		return err
	}
	var groups, entries []json.RawMessage
	if json.Unmarshal(top.fields["groups"], &groups) != nil {
		return err
	}
	saved := false
	for i, rawGroup := range groups {
		g, perr := parseObject("", rawGroup)
		if perr != nil || g.str("kind") != kind || json.Unmarshal(g.fields["entries"], &entries) != nil {
			continue
		}
		for j, rawEntry := range entries {
			e, perr := parseObject("", rawEntry)
			if perr != nil || e.str("id") != id {
				continue
			}
			own := newSidecar("")
			if old, perr := parseObject("", e.fields["request"]); perr == nil {
				own.order = old.order
			}
			keys := sortedNames(req)
			for _, k := range append(slices.Clone(own.order), keys...) {
				v, ok := req[k]
				if !ok || own.fields[k] != nil {
					continue
				}
				if d, ok := group.Defaults[k]; ok && bytes.Equal(mustJSON(d), mustJSON(v)) {
					continue
				}
				own.fields[k] = literal(v)
				if !slices.Contains(own.order, k) {
					own.order = append(own.order, k)
				}
			}
			e.put("request", own.encode(""))
			entries[j] = e.encode("")
			saved = true
		}
		g.put("entries", literal(entries))
		groups[i] = g.encode("")
	}
	if !saved {
		return err
	}
	top.put("groups", literal(groups))
	return writeAtomic(p.Path, append(top.encode(""), '\n'))
}

// put sets a field to JSON that is already encoded.
func (s *sidecar) put(k string, raw json.RawMessage) {
	if _, ok := s.fields[k]; !ok {
		s.order = append(s.order, k)
	}
	s.fields[k] = raw
}

// literal encodes JSON without turning <, > and & into escapes.
func literal(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSpace(buf.Bytes())
}

// changeMu keeps reviews and on_change commands one at a time: the commands
// write the game's files.
var changeMu sync.Mutex

const changeTimeout = 5 * time.Minute

// Change runs the plan's on_change command for one entry, then records which
// takes the game uses. It returns the command's summary.
func (p *Plan) Change(ctx context.Context, l *Library, kind, id string) (string, error) {
	changeMu.Lock()
	defer changeMu.Unlock()
	if _, err := l.Scan(); err != nil {
		return "", err
	}
	return p.change(ctx, l, kind, id)
}

func (p *Plan) change(ctx context.Context, l *Library, kind, id string) (string, error) {
	if len(p.OnChange) == 0 {
		return "", nil
	}
	_, e, err := p.Find(kind, id)
	if err != nil {
		return "", err
	}
	takes := []map[string]any{}
	items := p.Takes(l, kind, id)
	for _, it := range items {
		takes = append(takes, map[string]any{
			"id": it.ID, "path": it.Path, "sha256": it.SHA256, "status": it.Status(), "rating": it.Meta.Rating, "start": it.Meta.Start, "end": it.Meta.End,
			"seconds": it.Seconds, "prompt": it.Prompt, "model": it.Model, "tool": it.Tool, "created": it.Created,
		})
	}
	input := mustJSON(map[string]any{"game": p.Game, "kind": kind, "id": id, "entry": e.raw, "takes": takes})
	args := make([]string, len(p.OnChange))
	for i, a := range p.OnChange {
		args[i] = strings.NewReplacer("{id}", id, "{kind}", kind).Replace(a)
	}
	dir := filepath.Dir(p.Path)
	// Closing the page must not stop a command that is changing the game's files.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	name := args[0]
	if strings.ContainsRune(name, '/') && !filepath.IsAbs(name) {
		name = filepath.Join(dir, name)
	}
	cmd := exec.CommandContext(ctx, name, args[1:]...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var res struct {
		Summary string            `json:"summary"`
		Used    map[string]string `json:"used"`
		Error   string            `json:"error"`
		Hint    string            `json:"hint"`
	}
	jsonErr := json.Unmarshal(stdout.Bytes(), &res)
	if runErr != nil || jsonErr != nil || res.Error != "" {
		out := errs.New(errs.IO, "%s", firstNonEmpty(res.Error, "the game's on_change command failed"))
		if runErr != nil {
			out.Cause = runErr
		} else if jsonErr != nil {
			out.Cause = jsonErr
		}
		out.With("command", strings.Join(args, " ")).With("in", dir).With("plan", p.Path).With("it_said", tail(stderr.String(), 600))
		if res.Hint != "" {
			out.Hint("%s", res.Hint)
		}
		return "", out
	}
	if res.Used != nil {
		if err := p.recordUse(l, items, res.Used); err != nil {
			return "", err
		}
	}
	return res.Summary, nil
}

// recordUse makes the takes' used_in match what the game says it uses.
func (p *Plan) recordUse(l *Library, items []*Item, used map[string]string) error {
	rel := p.manifest()
	for _, it := range items {
		m := it.Meta
		m.UsedIn = slices.DeleteFunc(slices.Clone(m.UsedIn), func(u Use) bool { return u.Game == p.Game && u.Manifest == rel })
		if file := used[it.ID]; file != "" {
			m.UsedIn = append(m.UsedIn, Use{Game: p.Game, Manifest: rel, File: file})
		}
		if slices.Equal(m.UsedIn, it.Meta.UsedIn) {
			continue
		}
		if err := l.writeMeta(it, m); err != nil {
			return err
		}
	}
	return nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

// planOf finds the plan entry a group belongs to. A group that looks like a
// plan's but has none is only an error when a plan could not be read.
func planOf(cfg *config.Config, group string) (*Plan, string, string, error) {
	parts := strings.Split(group, "/")
	if len(parts) != 3 {
		return nil, "", "", nil
	}
	plans, err := Plans(cfg)
	for _, p := range plans {
		if p.Game == parts[0] {
			if _, _, ferr := p.Find(parts[1], parts[2]); ferr != nil {
				return nil, "", "", nil
			}
			return p, parts[1], parts[2], nil
		}
	}
	return nil, "", "", err
}

// Review updates an item. When it is a take in a plan and the change matters
// to the game, the plan's on_change command runs too; if that fails, the item
// goes back to how it was.
func (l *Library) Review(ctx context.Context, cfg *config.Config, ref string, patch Patch) (*Item, []string, error) {
	changeMu.Lock()
	defer changeMu.Unlock()
	if _, err := l.Scan(); err != nil { // another review may have finished since l was opened
		return nil, nil, err
	}
	it, err := l.Get(ref)
	if err != nil {
		return nil, nil, err
	}
	before := it.Meta
	it, err = l.Update(ref, patch)
	if err != nil {
		return nil, nil, err
	}
	after := it.Meta
	if before.Status == after.Status && before.Rating == after.Rating && before.Start == after.Start && before.End == after.End && before.Group == after.Group {
		return it, nil, nil
	}
	groups := []string{after.Group}
	if before.Group != after.Group {
		groups = append(groups, before.Group)
	}
	var notes []string
	for _, group := range groups {
		p, kind, id, err := planOf(cfg, group)
		summary := ""
		if err == nil && p != nil {
			summary, err = p.change(ctx, l, kind, id)
		}
		if err != nil {
			if werr := l.writeMeta(it, before); werr != nil {
				return nil, nil, werr
			}
			return nil, nil, errs.As(err).Hint("the review was not saved, because the game was not updated")
		}
		if summary != "" {
			notes = append(notes, summary)
		}
	}
	return it, notes, nil
}

// Missing is an entry that needs N more takes.
type Missing struct {
	Group *PlanGroup
	Entry *PlanEntry
	N     int
}

// Missing lists what it takes to give every entry that many usable takes.
// pending counts takes already on their way.
func (p *Plan) Missing(l *Library, kind string, ids []string, takes int, pending func(kind, id string) int) ([]Missing, error) {
	if kind != "" && !slices.ContainsFunc(p.Groups, func(g *PlanGroup) bool { return g.Kind == kind }) {
		return nil, errs.New(errs.Validation, "the plan has no %q group", kind).With("plan", p.Path)
	}
	if takes < 1 || takes > 10 {
		return nil, errs.New(errs.Validation, "takes must be 1 to 10, got %d", takes)
	}
	for _, id := range ids {
		if _, _, err := p.Find(kind, id); err != nil {
			return nil, err
		}
	}
	var out []Missing
	for _, g := range p.Groups {
		if kind != "" && g.Kind != kind {
			continue
		}
		for _, e := range g.Entries {
			if len(ids) > 0 && !slices.Contains(ids, e.ID) {
				continue
			}
			have := 0
			for _, it := range p.Takes(l, g.Kind, e.ID) {
				if Usable(it) {
					have++
				}
			}
			if pending != nil {
				have += pending(g.Kind, e.ID)
			}
			if have < takes {
				out = append(out, Missing{g, e, takes - have})
			}
		}
	}
	return out, nil
}

// PlanTake is a take as the page and plan_status show it.
type PlanTake struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Number  int            `json:"take,omitempty"`
	MIME    string         `json:"mime_type"`
	Seconds float64        `json:"seconds,omitempty"`
	Status  string         `json:"status"`
	Rating  int            `json:"rating"`
	Start   float64        `json:"start"`
	End     float64        `json:"end,omitempty"`
	Match   float64        `json:"loop_match,omitempty"` // set when mediagen chose the loop
	Created string         `json:"created,omitempty"`
	File    string         `json:"file,omitempty"` // what the game calls it
	Request map[string]any `json:"request,omitempty"`
}

// EntryState is an entry, its takes and what the game has now.
type EntryState struct {
	ID       string         `json:"id"`
	Group    string         `json:"group"`
	Category string         `json:"category,omitempty"`
	Detail   string         `json:"detail,omitempty"`
	Note     string         `json:"note,omitempty"`
	Seconds  float64        `json:"seconds,omitempty"`
	Request  map[string]any `json:"request"`
	Playing  []string       `json:"playing"`
	Takes    []PlanTake     `json:"takes"`
}

// Count is how many of an entry's takes have a status.
func (e EntryState) Count(status string) int {
	n := 0
	for _, t := range e.Takes {
		if t.Status == status {
			n++
		}
	}
	return n
}

// GroupState is a group and its entries.
type GroupState struct {
	Kind    string       `json:"kind"`
	Title   string       `json:"title"`
	Tool    string       `json:"tool"`
	Start   bool         `json:"start"`
	Entries []EntryState `json:"entries"`
}

// PlanState is everything about a plan and its takes.
type PlanState struct {
	Title  string       `json:"title"`
	Game   string       `json:"game"`
	Plan   string       `json:"plan"`
	Takes  string       `json:"takes"`
	Groups []GroupState `json:"groups"`
}

// State reports every entry, its takes and the gaps.
func (p *Plan) State(l *Library) *PlanState {
	st := &PlanState{Title: p.Title, Game: p.Game, Plan: p.Path, Takes: filepath.Join(l.Root, p.Game)}
	rel := p.manifest()
	for _, g := range p.Groups {
		gs := GroupState{Kind: g.Kind, Title: g.Title, Tool: g.Tool, Start: g.Start, Entries: []EntryState{}}
		for _, e := range g.Entries {
			req := g.Request(e)
			es := EntryState{ID: e.ID, Group: p.Group(g.Kind, e.ID), Category: e.Category, Detail: e.Detail, Note: e.Note,
				Seconds: RequestSeconds(req), Request: req, Playing: p.Playing(g, e.ID), Takes: []PlanTake{}}
			for _, it := range p.Takes(l, g.Kind, e.ID) {
				t := PlanTake{ID: it.ID, Name: strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path)), Number: TakeNumber(it.Path),
					MIME: it.MIMEType, Seconds: it.Seconds, Status: it.Status(), Rating: it.Meta.Rating, Start: it.Meta.Start, End: it.Meta.End, Match: it.Meta.LoopMatch, Created: it.Created, Request: it.Request}
				for _, u := range it.Meta.UsedIn {
					if u.Game == p.Game && u.Manifest == rel {
						t.File = u.File
					}
				}
				es.Takes = append(es.Takes, t)
			}
			gs.Entries = append(gs.Entries, es)
		}
		st.Groups = append(st.Groups, gs)
	}
	return st
}

// nextTake is a number no file in the folder uses yet.
func nextTake(dir string) int {
	n := 0
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 1 // Save never overwrites, so the worst case is an odd name
	}
	for _, f := range files {
		n = max(n, TakeNumber(f.Name()))
	}
	return n + 1
}

func (m Missing) String() string { return fmt.Sprintf("%s/%s ×%d", m.Group.Kind, m.Entry.ID, m.N) }
