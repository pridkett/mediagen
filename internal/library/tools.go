package library

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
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
			"file is never touched. Use key:value tags for facets (region:forest, mood:tense, game:realms).",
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
			it, err := l.Update(a.String("id"), p)
			if err != nil {
				return nil, err
			}
			return &tool.Result{Data: detail(it)}, nil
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
