package library

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// MaxPreviews caps the image previews one search returns.
const MaxPreviews = 8

// Summary is the short form of an item in search results.
type Summary struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title,omitempty"`
	Path    string   `json:"path"`
	Prompt  string   `json:"prompt,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Status  string   `json:"status"`
	Rating  int      `json:"rating,omitempty"`
	Seconds float64  `json:"seconds,omitempty"`
	Width   int      `json:"width,omitempty"`
	Height  int      `json:"height,omitempty"`
	Model   string   `json:"model,omitempty"`
	Created string   `json:"created,omitempty"`
	Games   []string `json:"used_in,omitempty"`
}

// Summarize shortens an item; prompts are cut to n characters (0 = whole).
func Summarize(it *Item, n int) Summary {
	p := it.Prompt
	if n > 0 && len([]rune(p)) > n {
		p = string([]rune(p)[:n]) + "…"
	}
	return Summary{
		ID: it.ID, Kind: it.Kind, Title: it.Meta.Title, Path: it.Path, Prompt: p, Tags: it.Meta.Tags,
		Status: it.Status(), Rating: it.Meta.Rating, Seconds: it.Seconds, Width: it.Width, Height: it.Height,
		Model: it.Model, Created: it.Created, Games: it.Games(),
	}
}

func open(env *tool.Env) (*Library, *ScanReport, error) {
	return Open(env.Config.LibraryRoot)
}

func preview(it *Item) tool.File {
	f := tool.File{Path: it.Path, MIMEType: it.MIMEType, Bytes: int(it.Bytes), Sidecar: it.Sidecar}
	if strings.HasPrefix(it.MIMEType, "image/") {
		if b, err := os.ReadFile(it.Path); err == nil {
			f.Preview = tool.Preview(b)
		}
	}
	return f
}

func strs(a tool.Args, k string) []string {
	list, _ := a[k].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func num(a tool.Args, k string) float64 {
	f, _ := a[k].(float64)
	return f
}

func strp(a tool.Args, k string) *string {
	if !a.Has(k) {
		return nil
	}
	s := a.String(k)
	return &s
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "library_search",
		Title: "Search the media library",
		Description: "Find images, music, sound effects and speech made earlier, for any game, by words in the prompt, title, " +
			"tags, notes or file name, and by kind, tag, status, game, length or rating. Use it before generating something " +
			"new: a sound made for one game may already fit another. Rejected and replaced items are hidden unless status is " +
			"given. Returns short summaries (id, path, prompt, tags, status, length or size, games using it); " +
			"library_get gives everything about one item. Free and local: nothing is generated.",
		Aliases:  []string{"lib_search"},
		Schema:   searchSchema,
		ReadOnly: true,
		Output:   "JSON: total, shown, offset, items (summaries), and with previews=true small JPEGs of the image items.",
		Examples: []tool.Example{
			{Title: "Door sounds under 3 seconds", Args: `{"query":"door","kind":"sfx","max_seconds":3}`},
			{Title: "Music that no game uses yet", Args: `{"kind":"music","unused":true,"sort":"rating"}`},
			{Title: "Everything tagged for the forest, with previews", Args: `{"tags":["region:forest"],"previews":true}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			q := Query{
				Text: a.String("query"), Kind: a.String("kind"), Tags: strs(a, "tags"), Status: a.String("status"),
				Game: a.String("game"), Tool: a.String("tool"), Model: a.String("model"), Group: a.String("group"),
				MinSeconds: num(a, "min_seconds"), MaxSeconds: num(a, "max_seconds"), MinRating: int(num(a, "min_rating")),
				Sort: a.String("sort"), Limit: int(num(a, "limit")), Offset: int(num(a, "offset")),
			}
			q.Unused, _ = a["unused"].(bool)
			if q.Limit == 0 {
				q.Limit = 20
			}
			items, total := l.Search(q)
			res := &tool.Result{}
			sums := make([]Summary, 0, len(items))
			for _, it := range items {
				sums = append(sums, Summarize(it, 200))
			}
			if p, _ := a["previews"].(bool); p {
				n := 0
				for _, it := range items {
					if n < MaxPreviews && strings.HasPrefix(it.MIMEType, "image/") {
						res.Files = append(res.Files, preview(it))
						n++
					}
				}
			}
			res.Data = map[string]any{"root": l.Root, "total": total, "shown": len(sums), "offset": q.Offset, "items": sums}
			if total > q.Offset+len(sums) {
				res.Notes = append(res.Notes, "more results: pass offset="+jsonNum(q.Offset+len(sums)))
			}
			return res, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_get",
		Title: "Show one library item",
		Description: "Everything about one item in the media library: file path, kind, size or length, the full prompt and " +
			"request that made it, model, provider metadata, tags, status, rating, notes, lineage, and which games use it. " +
			"Images come with a small preview. Pass the id from library_search (or a unique prefix, or the file's path).",
		Aliases:  []string{"lib_get"},
		Schema:   getSchema,
		ReadOnly: true,
		Output:   "JSON: the item, its sidecar as stored, and (images) a preview.",
		Examples: []tool.Example{{Title: "By id", Args: `{"id":"a896766ee1cc"}`}},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			it, err := l.Get(a.String("id"))
			if err != nil {
				return nil, err
			}
			res := &tool.Result{Data: detail(it)}
			if p, ok := a["preview"].(bool); !ok || p {
				res.Files = []tool.File{preview(it)}
			}
			return res, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_update",
		Title: "Tag, rate or annotate a library item",
		Description: "Change an item's library information: title, tags (add, remove or replace), status (candidate, keep, " +
			"reject, replaced), rating 1-5, notes, kind, source or group. It is written to the item's JSON sidecar; the media " +
			"file is never touched. Use key:value tags for facets (region:forest, mood:tense, game:realms). When the item is a " +
			"take in a game's plan, a new status, rating, start or end also runs that game's import step; the notes say what it did.",
		Aliases: []string{"lib_update"},
		Schema:  updateSchema,
		Output:  "JSON: the updated item.",
		Examples: []tool.Example{
			{Title: "Keep it and tag it", Args: `{"id":"a896766ee1cc","status":"keep","rating":4,"add_tags":["bird","dawn"]}`},
			{Title: "Hide a bad take", Args: `{"id":"5d2e01a9","status":"reject","notes":"clipping at the end"}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			p := Patch{
				Title: strp(a, "title"), Kind: strp(a, "kind"), Status: strp(a, "status"), Notes: strp(a, "notes"),
				Source: strp(a, "source"), Group: strp(a, "group"),
				AddTags: strs(a, "add_tags"), RemoveTags: strs(a, "remove_tags"),
			}
			if a.Has("tags") {
				p.Tags, p.SetTags = strs(a, "tags"), true
			}
			if a.Has("rating") {
				r := int(num(a, "rating"))
				p.Rating = &r
			}
			if a.Has("start") {
				s := num(a, "start")
				p.Start = &s
			}
			if a.Has("end") {
				e := num(a, "end")
				p.End = &e
			}
			it, notes, err := l.Review(ctx, env.Config, a.String("id"), p)
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: detail(it), Notes: notes}, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_loop",
		Title: "Find where music can loop",
		Description: "Find two moments in a piece of music that sound alike, at least 20 seconds apart, so a player can jump from " +
			"the later one back to the earlier one without it being noticed, and save them as the item's start and end. It " +
			"compares loudness, pitch range and notes, then lines the waveforms up. New music made for a plan gets this " +
			"automatically. Local and free; needs ffmpeg. For a take in a game's plan it also runs the game's import step.",
		Aliases: []string{"lib_loop"},
		Schema:  loopSchema,
		Output:  "JSON: the item; library.start and library.end are the points, library.loop_match how alike they are (0 to 1).",
		Examples: []tool.Example{
			{Title: "Find both points", Args: `{"id":"a896766ee1cc"}`},
			{Title: "Start at the main theme", Args: `{"id":"a896766ee1cc","from":39.5}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			from := -1.0
			if a.Has("from") {
				from = num(a, "from")
			}
			it, notes, err := l.SetLoop(ctx, env.Config, a.String("id"), from)
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: detail(it), Notes: notes}, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_add",
		Title: "Add a file to the media library",
		Description: "Bring in an image or audio file that mediagen didn't make (a ChatGPT image, a Suno song, a hand-edited " +
			"sound) so it can be searched and reused like the rest. A file outside the library is copied into it (under " +
			"\"imported/\" unless subdir says otherwise) and a JSON sidecar is written next to it with the prompt and details given.",
		Aliases: []string{"lib_add"},
		Schema:  addSchema,
		Output:  "JSON: the new item, and whether the file was copied.",
		Examples: []tool.Example{
			{Title: "A ChatGPT image", Args: `{"path":"~/Downloads/keeper.png","source":"chatgpt","prompt":"weathered lighthouse keeper, 16-colour pixel art","tags":["character"]}`},
			{Title: "A sound effect made elsewhere", Args: `{"path":"~/sfx/creak.wav","kind":"sfx","title":"Door creak","tags":["door"]}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			mv, _ := a["move"].(bool)
			it, copied, err := l.Add(config.ExpandHome(a.String("path")), AddOptions{
				Prompt: a.String("prompt"), Kind: a.String("kind"), Title: a.String("title"), Tags: strs(a, "tags"),
				Source: a.String("source"), Model: a.String("model"), Notes: a.String("notes"), Subdir: a.String("subdir"), Move: mv,
			})
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: map[string]any{"copied": copied, "item": detail(it)}, Files: []tool.File{preview(it)}}, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_scan",
		Title: "Rescan the media library",
		Description: "Re-read the library folder: new and changed files are indexed, removed ones dropped. Other library " +
			"tools already do a quick rescan, so call this only for the report: item count, what changed, media files " +
			"that have no sidecar yet (bring them in with library_add), and files that are exact duplicates.",
		Aliases:  []string{"lib_scan"},
		Schema:   json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Output:   "JSON: root, items, new, changed, removed, hashed, untracked, duplicates, index, took.",
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			_, rep, err := open(env)
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: rep}, nil
		},
	})
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "library_import_manifest",
		Title: "Import a game's media manifest",
		Description: "Read a game folder's manifest.json and link every clip to the library: matched by library id, raw take " +
			"hash, or file hash. Matched items record that the game uses them (shown by library_search and library_get). " +
			"Clips the library doesn't have yet are copied in (under imported/<game>/) with the manifest's prompt and model, " +
			"and extra clip fields such as region or time become tags (region:forest). The game folder is not changed.",
		Aliases: []string{"lib_import"},
		Schema:  importSchema,
		Output:  "JSON: manifest, game, clips, matched [{file, id, matched_by}], imported [{file, id}], missing (no file, no match).",
		Examples: []tool.Example{
			{Title: "Link exultimate's ambience", Args: `{"manifest":"~/Documents/workspace/exultimate/assets/ambience/manifest.json"}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			dry, _ := a["dry_run"].(bool)
			rep, err := l.Import(config.ExpandHome(a.String("manifest")), a.String("game"), dry)
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: rep}, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_export",
		Title: "Export library items into a game",
		Description: "Copy items into a game's folder ready to ship, and add them to that folder's manifest.json with their " +
			"prompt, model, id and raw take hash. Audio is encoded to Opus and images to WebP with ffmpeg (format \"keep\" " +
			"copies instead). Use it to reuse a sound or song made for one game in another. pool adds the files to a named " +
			"pool the game rotates through. An item already in the manifest is re-exported in place under the same name. " +
			"Each item records that the game uses it.",
		Aliases: []string{"lib_export"},
		Schema:  exportSchema,
		Output:  "JSON: manifest, game, pool, files [{id, file, path, action (added/updated), encoded (opus/webp/copied), bytes}].",
		Examples: []tool.Example{
			{Title: "Reuse a door sound in another game", Args: `{"ids":["5a67bf40cc96"],"dir":"~/Documents/workspace/realms/assets/sfx"}`},
			{Title: "Three tavern songs as a rotating pool", Args: `{"ids":["a1b2","c3d4","e5f6"],"dir":"~/Documents/workspace/realms/assets/music","pool":"tavern"}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			dry, _ := a["dry_run"].(bool)
			rep, err := l.Export(ctx, strs(a, "ids"), ExportOptions{
				Dir: a.String("dir"), Pool: a.String("pool"), Name: a.String("name"), Format: a.String("format"),
				Game: a.String("game"), DryRun: dry,
			}, EncoderFromConfig())
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: rep}, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_pack",
		Title: "Zip a manifest's raw takes for a release",
		Description: "Build the zip of raw takes (the library's original files behind a manifest's clips, plus the manifest) " +
			"for a GitHub release, and record the zip's name, release and SHA-256 in the manifest's \"source\". Nothing is " +
			"uploaded: the result gives the gh command that publishes it.",
		Aliases: []string{"lib_pack"},
		Schema:  packSchema,
		Output:  "JSON: zip, sha256, bytes, release, repo, files, missing, upload_command.",
		Examples: []tool.Example{
			{Title: "Second revision of a set", Args: `{"manifest":"~/Documents/workspace/exultimate/assets/ambience/manifest.json","release":"exultimate-ambience-r2"}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			repo := a.String("repo")
			if repo == "" {
				repo = config.Raw("MEDIAGEN_RELEASE_REPO")
			}
			rep, err := l.Pack(config.ExpandHome(a.String("manifest")), a.String("release"), repo, a.String("out_dir"))
			if err != nil {
				return nil, err
			}
			res := &tool.Result{Data: rep}
			if len(rep.Missing) > 0 {
				res.Notes = append(res.Notes, "some clips have no raw take in the library: "+strings.Join(rep.Missing, ", "))
			}
			if repo == "" {
				res.Notes = append(res.Notes, "no repo given: set library.release.repo in the config, or pass repo")
			}
			return res, nil
		},
	})
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "library_variant",
		Title: "Make more takes of a library item",
		Description: "Run the request that made an item again (the providers give a different take each time), optionally " +
			"with a changed prompt or fields, to get complementing takes for variety (role complement) or candidates to " +
			"replace it (role replacement). New takes are saved next to the original, join its group with its tags, and " +
			"start as candidates; pick a replacement with library_replace, or put complements in a game pool with " +
			"library_export. Each take is a paid provider call; dry_run shows the request first.",
		Aliases:     []string{"lib_variant"},
		Schema:      variantSchema,
		WritesFiles: false,
		Output:      "JSON: of, group, role, tool, request, items (the new takes); image previews.",
		Examples: []tool.Example{
			{Title: "Two more footsteps for variety", Args: `{"id":"5a67bf40cc96","n":2}`},
			{Title: "A darker version of a song", Args: `{"id":"c3d4","role":"replacement","prompt_add":"darker, slower, minor key"}`},
			{Title: "Same character, new pose", Args: `{"id":"03ae","reference":true,"prompt":"the same keeper, holding a lantern"}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			set, _ := a["set"].(map[string]any)
			ref, _ := a["reference"].(bool)
			o := VariantOptions{N: int(num(a, "n")), Role: a.String("role"), Prompt: a.String("prompt"), PromptAdd: a.String("prompt_add"), Set: set, Reference: ref}
			if dry, _ := a["dry_run"].(bool); dry {
				it, err := l.Get(a.String("id"))
				if err != nil {
					return nil, err
				}
				t, req, err := l.Plan(it, o)
				if err != nil {
					return nil, err
				}
				if _, err := t.Prepare(mustJSON(req)); err != nil {
					return nil, err
				}
				n := o.N
				if n == 0 {
					n = 1
				}
				return &tool.Result{Data: map[string]any{"dry_run": true, "of": it.ID, "tool": t.Name, "request": req, "calls": n}}, nil
			}
			rep, err := l.Variant(ctx, env, a.String("id"), o)
			if err != nil {
				return nil, err
			}
			res := &tool.Result{Data: rep}
			for _, x := range rep.Items {
				if it, err := l.Get(x["id"].(string)); err == nil {
					res.Files = append(res.Files, preview(it))
				}
			}
			return res, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "library_replace",
		Title: "Replace a library item with a better take",
		Description: "Mark a better take as the one to use: the old item becomes \"replaced\" (hidden from searches) and the " +
			"new one \"keep\", in the same group. With export, every game manifest that ships the old file gets the new take " +
			"in its place under the same file name; otherwise the result lists the games still shipping the old one.",
		Aliases: []string{"lib_replace"},
		Schema:  replaceSchema,
		Output:  "JSON: old, new, exported (export reports), pending (games still using the old file).",
		Examples: []tool.Example{
			{Title: "Swap in the second take everywhere", Args: `{"old":"5a67bf40cc96","new":"9e1f","export":true}`},
		},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			exp, _ := a["export"].(bool)
			rep, err := l.Replace(ctx, a.String("old"), a.String("new"), exp, EncoderFromConfig())
			if err != nil {
				return nil, err
			}
			res := &tool.Result{Data: rep}
			// Both takes are in one group now; a plan's game follows its reviews.
			nu, err := l.Get(rep.New)
			if err != nil {
				return nil, err
			}
			p, kind, id, err := planOf(env.Config, nu.Meta.Group)
			if err != nil {
				return nil, err
			}
			if p != nil {
				summary, err := p.Change(ctx, l, kind, id)
				if err != nil {
					return nil, errs.As(err).Hint("the library already marks %s replaced by %s; `mediagen plan sync %s` tries the game again", rep.Old, rep.New, id)
				}
				rep.Pending = slices.DeleteFunc(rep.Pending, func(u Use) bool { return u.Game == p.Game && u.Manifest == p.manifest() })
				if summary != "" {
					res.Notes = append(res.Notes, summary)
				}
			}
			return res, nil
		},
	})

	tool.Register(&tool.Tool{
		Name:  "plan_status",
		Title: "Show what media a game still needs",
		Description: "A plan is a game's list of the music, sound effects and images it needs, with the request that makes each. " +
			"This lists the entries with their takes, so you can see what has none. To make a take for an entry, call the " +
			"group's tool with the entry's request and library {\"group\": the entry's group}; judge it with library_update. " +
			"Free and local: nothing is generated.",
		Schema:   planSchema,
		ReadOnly: true,
		Output:   "JSON: the plan, its groups and entries: request, group, takes, files in the game.",
		Examples: []tool.Example{{Title: "Music with no usable take", Args: `{"game":"therealms","kind":"music","missing":true}`}},
		Run: func(ctx context.Context, env *tool.Env, a tool.Args) (*tool.Result, error) {
			p, err := FindPlan(env.Config, a.String("game"))
			if err != nil {
				return nil, err
			}
			l, _, err := open(env)
			if err != nil {
				return nil, err
			}
			st := p.State(l)
			missing, _ := a["missing"].(bool)
			st.Groups = slices.DeleteFunc(st.Groups, func(g GroupState) bool { return a.String("kind") != "" && g.Kind != a.String("kind") })
			for i := range st.Groups {
				g := &st.Groups[i]
				g.Entries = slices.DeleteFunc(g.Entries, func(e EntryState) bool {
					return a.String("id") != "" && e.ID != a.String("id") || missing && e.Count("keep")+e.Count("candidate") > 0
				})
				for j := range g.Entries {
					for k := range g.Entries[j].Takes {
						g.Entries[j].Takes[k].Request = nil // library_get has it
					}
				}
			}
			return &tool.Result{Data: st}, nil
		},
	})
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Detail is the full form of an item.
func detail(it *Item) map[string]any {
	out := map[string]any{
		"id": it.ID, "kind": it.Kind, "path": it.Path, "rel_path": it.RelPath, "sidecar": it.Sidecar,
		"sha256": it.SHA256, "bytes": it.Bytes, "mime_type": it.MIMEType, "status": it.Status(),
		"library": it.Meta,
	}
	for k, v := range map[string]any{
		"seconds": it.Seconds, "width": it.Width, "height": it.Height, "tool": it.Tool, "model": it.Model,
		"prompt": it.Prompt, "created": it.Created,
	} {
		switch x := v.(type) {
		case string:
			if x == "" {
				continue
			}
		case int:
			if x == 0 {
				continue
			}
		case float64:
			if x == 0 {
				continue
			}
		}
		out[k] = v
	}
	if sc, err := readSidecar(it.Sidecar); err == nil {
		side := map[string]any{}
		for k, raw := range sc.fields {
			if k == "library" {
				continue
			}
			var v any
			_ = json.Unmarshal(raw, &v)
			side[k] = v
		}
		out["sidecar_data"] = side
	}
	return out
}

func jsonNum(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
