package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/library"
	"github.com/pridkett/mediagen/internal/tool"
)

var libCommand = &command{
	Name:    "lib",
	Summary: "Search, tag and reuse media made earlier (the media library)",
	Usage:   "mediagen lib SUBCOMMAND [ARGS] [--root DIR] [--json]",
	Details: "The library is the output folder (library.root, default output_dir): every media file with a JSON sidecar " +
		"next to it is an item, whichever game it was made for. Each subcommand runs the same code as the matching " +
		"library_* MCP tool, so an agent and the shell see the same thing.\n\n" +
		"Subcommands:\n" +
		"  scan                      re-read the folder and report what changed\n" +
		"  search [WORDS...]  (ls)   find items by words and filters\n" +
		"  show ID                   everything about one item\n" +
		"  tag ID [+]TAG... -TAG...  add tags (bare or +tag), remove them (-tag)\n" +
		"  set ID KEY=VALUE...       title, status, rating, start, notes, kind, source, group\n" +
		"  add FILE [flags]          bring in a file mediagen didn't make\n" +
		"  tags                      every tag in use, with counts\n" +
		"  import MANIFEST           link a game's manifest.json clips to the library\n" +
		"  export ID... --to DIR     copy items into a game folder (Opus/WebP) and its manifest\n" +
		"  pack MANIFEST --release R zip the raw takes behind a manifest for a release\n" +
		"  variant ID [--n N]        more takes of an item (paid generation calls)\n" +
		"  replace OLD NEW           make NEW the take to use; --export swaps it into games\n\n" +
		"Search words must all appear in the prompt, title, tags, notes or path. `scan` also lists media files " +
		"without a sidecar and exact duplicates. `add` copies a file from outside the library into it and writes " +
		"its sidecar. " +
		"ID is the 12-character id shown by search, a unique prefix of at least 4 characters, or the file's path. " +
		"Rejected and replaced items are hidden from search unless --status is given. The library only writes the " +
		"\"library\" block of a sidecar; media files are never changed. The index in <root>/.mediagen/ is a cache and " +
		"can be deleted. See `mediagen help library`.",
	Flags: []flagDoc{
		{"--root", "DIR", "Library folder for this run (default library.root / $MEDIAGEN_LIBRARY_ROOT, else the output directory)."},
		{"--kind", "KIND", "search, add: image, music, sfx, speech or other."},
		{"--tag", "TAG", "search: must have this tag (repeatable). add: give it this tag (repeatable)."},
		{"--status", "STATUS", "search: candidate, keep, reject, replaced or any."},
		{"--game", "NAME", "search: used by this game. import, export: the game name to record."},
		{"--unused", "", "search: used by no game yet."},
		{"--tool", "TOOL", "search: made by this tool (sound_effect, music_compose, image_generate, ...)."},
		{"--model", "TEXT", "search: model contains this text. add: the model that made it."},
		{"--group", "NAME", "search: in this group."},
		{"--min-seconds / --max-seconds", "N", "search: audio length bounds."},
		{"--min-rating", "N", "search: rated at least N (1-5)."},
		{"--sort", "ORDER", "search: newest (default), oldest, rating, name, longest, shortest."},
		{"--limit / --offset", "N", "search: page size (default 20) and start."},
		{"--previews", "", "search --json: include image previews (base64) in the result."},
		{"--title / --source / --notes", "TEXT", "add: details written to the new sidecar (and --prompt)."},
		{"--subdir", "DIR", "add: folder under the root to copy into (default imported)."},
		{"--move", "", "add: move the file instead of copying it."},
		{"--to", "DIR", "export: the game folder (must exist); its manifest.json is created or updated."},
		{"--pool", "NAME", "export: also add the files to this pool in the manifest."},
		{"--name", "STEM", "export: file name for a single item (default: from its title or original name)."},
		{"--format", "auto|keep", "export: auto encodes audio to Opus and images to WebP with ffmpeg; keep copies."},
		{"--release", "NAME", "pack: release (and zip) name, e.g. exultimate-ambience-r2."},
		{"--repo", "OWNER/NAME", "pack: repo holding the release (default library.release.repo)."},
		{"--out", "DIR", "pack: where to write the zip (default releases/ in the library)."},
		{"--dry-run", "", "import, export, variant: report what would happen, change nothing."},
		{"--n", "N", "variant: how many takes (1-10, default 1); each is a paid provider call."},
		{"--role", "ROLE", "variant: complement (more takes for variety, the default) or replacement (candidates to replace it)."},
		{"--prompt / --prompt-add", "TEXT", "variant: replace the stored prompt, or add to its end."},
		{"--set", "KEY=VALUE", "variant: change one field of the stored request (repeatable), e.g. --set duration_seconds=2."},
		{"--reference", "", "variant: images only; send the original to image_edit (google_image_edit for a Google image) as a reference."},
		{"--export", "", "replace: put the new take into every game manifest that ships the old one."},
	},
	Examples: []string{
		"mediagen lib search door creak --kind sfx --max-seconds 3",
		"mediagen lib ls --kind music --unused --sort rating",
		"mediagen lib show a896766ee1cc",
		"mediagen lib tag a896 bird region:forest -draft",
		"mediagen lib set a896 status=keep rating=4 title=\"Song thrush\"",
		"mediagen lib add ~/Downloads/keeper.png --source chatgpt --prompt \"weathered lighthouse keeper\" --tag character",
		"mediagen lib scan --json",
		"mediagen lib import ~/Documents/workspace/exultimate/assets/ambience/manifest.json",
		"mediagen lib export 5a67 --to ~/Documents/workspace/realms/assets/sfx --pool door",
		"mediagen lib pack ~/Documents/workspace/realms/assets/sfx/manifest.json --release realms-sfx-r1",
		"mediagen lib variant 5a67 --n 2 --dry-run",
		"mediagen lib variant 03ae --reference --prompt \"the same keeper, holding a lantern\"",
		"mediagen lib replace 5a67 9e1f --export",
	},
	SeeAlso: []string{"help library", "help library_search", "config"},
	Run:     runLib,
}

func runLib(ctx context.Context, args []string) error {
	fs := newFlags("lib")
	root := fs.String("root", "", "")
	kind := fs.String("kind", "", "")
	var tags multi
	fs.Var(&tags, "tag", "")
	status := fs.String("status", "", "")
	game := fs.String("game", "", "")
	unused := fs.Bool("unused", false, "")
	toolName := fs.String("tool", "", "")
	model := fs.String("model", "", "")
	group := fs.String("group", "", "")
	minS := fs.Float64("min-seconds", 0, "")
	maxS := fs.Float64("max-seconds", 0, "")
	minR := fs.Int("min-rating", 0, "")
	sortBy := fs.String("sort", "", "")
	limit := fs.Int("limit", 0, "")
	offset := fs.Int("offset", 0, "")
	previews := fs.Bool("previews", false, "")
	prompt := fs.String("prompt", "", "")
	title := fs.String("title", "", "")
	source := fs.String("source", "", "")
	notes := fs.String("notes", "", "")
	subdir := fs.String("subdir", "", "")
	move := fs.Bool("move", false, "")
	to := fs.String("to", "", "")
	pool := fs.String("pool", "", "")
	name := fs.String("name", "", "")
	format := fs.String("format", "", "")
	release := fs.String("release", "", "")
	repo := fs.String("repo", "", "")
	outDir := fs.String("out", "", "")
	dry := fs.Bool("dry-run", false, "")
	n := fs.Int("n", 0, "")
	role := fs.String("role", "", "")
	promptAdd := fs.String("prompt-add", "", "")
	var sets multi
	fs.Var(&sets, "set", "")
	reference := fs.Bool("reference", false, "")
	export := fs.Bool("export", false, "")
	withValue := map[string]bool{}
	for _, n := range []string{"root", "kind", "tag", "status", "game", "tool", "model", "group", "min-seconds", "max-seconds",
		"min-rating", "sort", "limit", "offset", "prompt", "title", "source", "notes", "subdir",
		"to", "pool", "name", "format", "release", "repo", "out", "n", "role", "prompt-add", "set"} {
		withValue[n] = true
	}
	// "-tag" removes a tag in `lib tag`; keep those away from the flag parser.
	var removes []string
	if len(args) > 0 && args[0] == "tag" {
		var keep []string
		for _, a := range args {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 1 && a != "-h" {
				removes = append(removes, a[1:])
				continue
			}
			keep = append(keep, a)
		}
		args = keep
	}
	if err := parseFlags(fs, "lib", args, withValue); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) == 0 {
		return usageErr("lib needs a subcommand: scan, search, show, tag, set, add or tags").
			Hint("`mediagen help lib` explains each one")
	}
	env, err := newEnv("")
	if err != nil {
		return err
	}
	if *root != "" {
		env.Config.LibraryRoot = config.ExpandHome(*root)
	}
	call := func(name string, payload map[string]any) (*tool.Result, error) {
		t, _ := tool.Get(name)
		raw, _ := json.Marshal(payload)
		return t.Call(ctx, env, raw)
	}
	sub, rest := pos[0], pos[1:]
	switch sub {
	case "scan":
		if len(rest) > 0 {
			return usageErr("lib scan takes no arguments")
		}
		res, err := call("library_scan", map[string]any{})
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		printScan(res.Data.(*library.ScanReport))
		return nil

	case "search", "ls", "find":
		p := map[string]any{}
		if len(rest) > 0 {
			p["query"] = strings.Join(rest, " ")
		}
		for k, v := range map[string]string{"kind": *kind, "status": *status, "game": *game, "tool": *toolName, "model": *model, "group": *group, "sort": *sortBy} {
			if v != "" {
				p[k] = v
			}
		}
		if len(tags) > 0 {
			p["tags"] = []string(tags)
		}
		if *unused {
			p["unused"] = true
		}
		for k, v := range map[string]float64{"min_seconds": *minS, "max_seconds": *maxS} {
			if v != 0 {
				p[k] = v
			}
		}
		for k, v := range map[string]int{"min_rating": *minR, "limit": *limit, "offset": *offset} {
			if v != 0 {
				p[k] = v
			}
		}
		if *previews {
			p["previews"] = true
		}
		res, err := call("library_search", p)
		if err != nil {
			return err
		}
		if g.json {
			if *previews {
				return printJSON(res)
			}
			return printJSON(res.Data)
		}
		printSearch(res.Data.(map[string]any))
		return nil

	case "show", "get":
		if len(rest) != 1 {
			return usageErr("lib show takes one ID, got %d", len(rest)).Hint("`mediagen lib search` lists ids")
		}
		res, err := call("library_get", map[string]any{"id": rest[0], "preview": false})
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		printItem(res.Data.(map[string]any))
		return nil

	case "tag", "untag":
		if len(rest) < 1 || (len(rest) < 2 && len(removes) == 0) {
			return usageErr("lib tag needs an ID and at least one tag").
				Hint("mediagen lib tag ID bird +dawn -draft   (bare or + adds, - removes)")
		}
		var add []string
		for _, t := range rest[1:] {
			if sub == "untag" {
				removes = append(removes, strings.TrimPrefix(t, "-"))
				continue
			}
			add = append(add, strings.TrimPrefix(t, "+"))
		}
		p := map[string]any{"id": rest[0]}
		if len(add) > 0 {
			p["add_tags"] = add
		}
		if len(removes) > 0 {
			p["remove_tags"] = removes
		}
		return libUpdate(call, p)

	case "set":
		if len(rest) < 2 {
			return usageErr("lib set needs an ID and KEY=VALUE pairs").
				Hint("keys: title, status, rating, start, notes, kind, source, group. Example: mediagen lib set a896 status=keep rating=4")
		}
		p := map[string]any{"id": rest[0]}
		allowed := []string{"title", "status", "rating", "start", "notes", "kind", "source", "group"}
		for _, kv := range rest[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || !slices.Contains(allowed, k) {
				return usageErr("lib set: %q is not KEY=VALUE with a known key", kv).With("keys", strings.Join(allowed, ", ")).
					Hint("tags have their own subcommand: mediagen lib tag ID +tag -tag")
			}
			if k == "rating" {
				n, err := strconv.Atoi(v)
				if err != nil {
					return usageErr("rating must be a whole number 0-5, got %q", v)
				}
				p[k] = n
				continue
			}
			if k == "start" {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return usageErr("start must be a number of seconds, got %q", v)
				}
				p[k] = n
				continue
			}
			p[k] = v
		}
		return libUpdate(call, p)

	case "add":
		if len(rest) != 1 {
			return usageErr("lib add takes one FILE, got %d", len(rest)).
				Hint("mediagen lib add ~/Downloads/creak.wav --kind sfx --title \"Door creak\"")
		}
		p := map[string]any{"path": rest[0]}
		for k, v := range map[string]string{"kind": *kind, "prompt": *prompt, "title": *title, "source": *source, "model": *model, "notes": *notes, "subdir": *subdir} {
			if v != "" {
				p[k] = v
			}
		}
		if len(tags) > 0 {
			p["tags"] = []string(tags)
		}
		if *move {
			p["move"] = true
		}
		res, err := call("library_add", p)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		d := res.Data.(map[string]any)
		item := d["item"].(map[string]any)
		verb := "indexed"
		if d["copied"] == true {
			verb = "copied into the library"
		}
		fmt.Printf("%s %s %s\n", green("✓"), verb, dim(fmt.Sprint(item["id"])))
		printItem(item)
		return nil

	case "import":
		if len(rest) != 1 {
			return usageErr("lib import takes one manifest.json, got %d", len(rest)).
				Hint("mediagen lib import ~/Documents/workspace/exultimate/assets/ambience/manifest.json")
		}
		p := map[string]any{"manifest": rest[0]}
		if *game != "" {
			p["game"] = *game
		}
		if *dry {
			p["dry_run"] = true
		}
		res, err := call("library_import_manifest", p)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		r := res.Data.(*library.ImportReport)
		verb := ""
		if *dry {
			verb = dim(" (dry run: nothing changed)")
		}
		fmt.Printf("%s %s: %d clips for %s%s\n", green("✓"), r.Manifest, r.Clips, bold(r.Game), verb)
		for _, m := range r.Matched {
			fmt.Printf("  %s %-28s %s %s\n", green("linked  "), m.File, cyan(m.ID), dim("by "+m.By))
		}
		for _, m := range r.Imported {
			fmt.Printf("  %s %-28s %s\n", cyan("imported"), m.File, cyan(m.ID))
		}
		for _, f := range r.Missing {
			fmt.Printf("  %s %-28s %s\n", yellow("missing "), f, dim("no file next to the manifest and no library match"))
		}
		return nil

	case "export":
		if len(rest) == 0 || *to == "" {
			return usageErr("lib export needs item ids and --to DIR").
				Hint("mediagen lib export 5a67 c3d4 --to ~/Documents/workspace/realms/assets/sfx [--pool door]")
		}
		p := map[string]any{"ids": rest, "dir": *to}
		for k, v := range map[string]string{"pool": *pool, "name": *name, "format": *format, "game": *game} {
			if v != "" {
				p[k] = v
			}
		}
		if *dry {
			p["dry_run"] = true
		}
		res, err := call("library_export", p)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		r := res.Data.(*library.ExportReport)
		for _, f := range r.Files {
			size := ""
			if f.Bytes > 0 {
				size = humanBytes(int(f.Bytes))
			}
			fmt.Printf("%s %-7s %s  %s %s\n", green("✓"), f.Action, bold(f.Path), dim(f.Encoded), dim(size))
		}
		where := r.Manifest
		if r.Pool != "" {
			where += " (pool " + r.Pool + ")"
		}
		if r.DryRun {
			fmt.Println(dim("dry run: nothing was written; " + where + " would be updated"))
		} else {
			fmt.Println(dim("updated " + where + " for " + r.Game))
		}
		return nil

	case "pack":
		if len(rest) != 1 || *release == "" {
			return usageErr("lib pack needs one manifest.json and --release NAME").
				Hint("mediagen lib pack assets/ambience/manifest.json --release exultimate-ambience-r2")
		}
		p := map[string]any{"manifest": rest[0], "release": *release}
		if *repo != "" {
			p["repo"] = *repo
		}
		if *outDir != "" {
			p["out_dir"] = *outDir
		}
		res, err := call("library_pack", p)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		r := res.Data.(*library.PackReport)
		fmt.Printf("%s %s  %s\n", green("✓"), bold(r.Zip), dim(fmt.Sprintf("%d files, %s", r.Files, humanBytes(int(r.Bytes)))))
		fmt.Printf("  %s %s\n", dim("sha256 "), r.SHA256)
		fmt.Printf("  %s %s\n", dim("recorded"), "in "+r.Manifest+" as its source")
		for _, n := range res.Notes {
			fmt.Printf("  %s %s\n", yellow("note"), n)
		}
		fmt.Printf("\nto publish it:\n  %s\n", cyan(r.Upload))
		return nil

	case "variant", "variants":
		if len(rest) != 1 {
			return usageErr("lib variant takes one ID, got %d", len(rest)).
				Hint("mediagen lib variant 5a67 --n 2 [--role replacement] [--prompt-add \"more distant\"]")
		}
		p := map[string]any{"id": rest[0]}
		if *n != 0 {
			p["n"] = *n
		}
		for k, v := range map[string]string{"role": *role, "prompt": *prompt, "prompt_add": *promptAdd} {
			if v != "" {
				p[k] = v
			}
		}
		if len(sets) > 0 {
			set := map[string]any{}
			for _, kv := range sets {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || k == "" {
					return usageErr("--set %q is not KEY=VALUE", kv).Hint("example: --set duration_seconds=2")
				}
				setPath(set, k, parseValue(v))
			}
			p["set"] = set
		}
		if *reference {
			p["reference"] = true
		}
		if *dry {
			p["dry_run"] = true
		}
		res, err := call("library_variant", p)
		if err != nil {
			return err
		}
		if g.json || *dry {
			return printJSON(res.Data)
		}
		r := res.Data.(*library.VariantReport)
		fmt.Printf("%s %d new %s take(s) of %s via %s, group %s\n", green("✓"), len(r.Items), r.Role, cyan(r.Of), r.Tool, r.Group)
		for _, it := range r.Items {
			fmt.Println()
			printItem(it)
		}
		return nil

	case "replace":
		if len(rest) != 2 {
			return usageErr("lib replace takes OLD and NEW ids, got %d arguments", len(rest)).
				Hint("mediagen lib replace 5a67 9e1f [--export]")
		}
		res, err := call("library_replace", map[string]any{"old": rest[0], "new": rest[1], "export": *export})
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(res.Data)
		}
		r := res.Data.(*library.ReplaceReport)
		fmt.Printf("%s %s replaces %s\n", green("✓"), cyan(r.New), cyan(r.Old))
		for _, e := range r.Exported {
			for _, f := range e.Files {
				fmt.Printf("  %s %s %s\n", green(f.Action), f.Path, dim("("+e.Game+")"))
			}
		}
		for _, u := range r.Pending {
			fmt.Printf("  %s %s still ships %s %s\n", yellow("note"), u.Game, u.File, dim("(--export swaps it in)"))
		}
		return nil

	case "tags":
		l, _, err := library.Open(env.Config.LibraryRoot)
		if err != nil {
			return err
		}
		counts := l.Tags()
		if g.json {
			return printJSON(counts)
		}
		if len(counts) == 0 {
			fmt.Println(dim("no tags yet; add some with `mediagen lib tag ID TAG`"))
			return nil
		}
		names := sortedKeys(counts)
		slices.SortStableFunc(names, func(a, b string) int { return counts[b] - counts[a] })
		for _, n := range names {
			fmt.Printf("%5d  %s\n", counts[n], n)
		}
		return nil
	}
	e := usageErr("unknown lib subcommand %q", sub).With("subcommands", "scan, search (ls), show, tag, set, add, tags, import, export, pack, variant, replace")
	if s := tool.Closest(sub, []string{"scan", "search", "show", "tag", "set", "add", "tags", "import", "export", "pack", "variant", "replace"}); s != "" {
		e.Hint("did you mean `mediagen lib %s`?", s)
	}
	return e
}

func libUpdate(call func(string, map[string]any) (*tool.Result, error), p map[string]any) error {
	res, err := call("library_update", p)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(res.Data)
	}
	d := res.Data.(map[string]any)
	fmt.Printf("%s updated %s\n", green("✓"), dim(fmt.Sprint(d["id"])))
	printItem(d)
	for _, n := range res.Notes {
		fmt.Printf("%s %s\n", green("✓"), n)
	}
	return nil
}

func printScan(r *library.ScanReport) {
	fmt.Printf("%s %d items in %s %s\n", green("✓"), r.Items, r.Root, dim("("+r.Took+")"))
	if r.New+r.Changed+r.Removed > 0 {
		fmt.Printf("  %d new, %d changed, %d removed, %d files hashed\n", r.New, r.Changed, r.Removed, r.Hashed)
	}
	if len(r.Untracked) > 0 {
		fmt.Printf("  %s %d media files have no sidecar (add them with `mediagen lib add FILE`):\n", yellow("note"), len(r.Untracked))
		for i, u := range r.Untracked {
			if i == 10 {
				fmt.Printf("    %s\n", dim(fmt.Sprintf("… and %d more (--json lists all)", len(r.Untracked)-10)))
				break
			}
			fmt.Printf("    %s\n", u)
		}
	}
	for id, paths := range r.Duplicates {
		fmt.Printf("  %s %s has identical copies: %s\n", yellow("note"), id, strings.Join(paths, ", "))
	}
}

func printSearch(d map[string]any) {
	items := d["items"].([]library.Summary)
	total := d["total"].(int)
	if total == 0 {
		fmt.Println(dim("nothing matched in " + fmt.Sprint(d["root"]) + "; try fewer words, or --status any to include rejected items"))
		return
	}
	for _, s := range items {
		size := ""
		switch {
		case s.Seconds > 0:
			size = fmt.Sprintf("%.1fs", s.Seconds)
		case s.Width > 0:
			size = fmt.Sprintf("%dx%d", s.Width, s.Height)
		}
		name := s.Title
		if name == "" {
			name = filepath.Base(s.Path)
		}
		line := fmt.Sprintf("%s  %-6s %-9s %s", cyan(s.ID), s.Kind, size, bold(name))
		if s.Status != "candidate" {
			line += "  " + statusColor(s.Status)
		}
		if s.Rating > 0 {
			line += "  " + yellow(strings.Repeat("★", s.Rating))
		}
		fmt.Println(line)
		if s.Prompt != "" {
			fmt.Printf("    %s\n", dim(wrap(trunc(s.Prompt, 150), 90, "    ")))
		}
		var extra []string
		if len(s.Tags) > 0 {
			extra = append(extra, "tags: "+strings.Join(s.Tags, ", "))
		}
		if len(s.Games) > 0 {
			extra = append(extra, "used in: "+strings.Join(s.Games, ", "))
		}
		if len(extra) > 0 {
			fmt.Printf("    %s\n", magenta(strings.Join(extra, " · ")))
		}
	}
	shown := len(items)
	off := d["offset"].(int)
	fmt.Println(dim(fmt.Sprintf("%d–%d of %d · `mediagen lib show ID` for details", off+1, off+shown, total)))
}

func statusColor(s string) string {
	switch s {
	case "keep":
		return green(s)
	case "reject", "replaced":
		return red(s)
	}
	return s
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func printItem(d map[string]any) {
	meta, _ := d["library"].(library.Meta)
	title := meta.Title
	if title == "" {
		title = filepath.Base(fmt.Sprint(d["path"]))
	}
	fmt.Printf("%s  %s\n", bold(title), cyan(fmt.Sprint(d["id"])))
	row := func(k string, v any) {
		s := fmt.Sprint(v)
		if v == nil || s == "" || s == "0" || s == "[]" {
			return
		}
		fmt.Printf("  %s %s\n", dim(fmt.Sprintf("%-9s", k)), s)
	}
	row("kind", d["kind"])
	row("status", statusColor(fmt.Sprint(d["status"])))
	if meta.Rating > 0 {
		row("rating", yellow(strings.Repeat("★", meta.Rating)))
	}
	row("file", d["path"])
	if s, ok := d["seconds"].(float64); ok {
		row("length", fmt.Sprintf("%.2f s", s))
	}
	if w, ok := d["width"].(int); ok {
		row("size", fmt.Sprintf("%dx%d", w, d["height"]))
	}
	if b, ok := d["bytes"].(int64); ok {
		row("bytes", humanBytes(int(b)))
	}
	row("tool", d["tool"])
	row("model", d["model"])
	row("created", d["created"])
	if len(meta.Tags) > 0 {
		row("tags", strings.Join(meta.Tags, ", "))
	}
	row("source", meta.Source)
	row("group", meta.Group)
	if meta.VariantOf != "" {
		row("variant", meta.Role+" of "+meta.VariantOf)
	}
	for _, u := range meta.UsedIn {
		row("used in", strings.TrimSpace(u.Game+" "+u.Manifest+" "+u.File))
	}
	if p, ok := d["prompt"].(string); ok && p != "" {
		fmt.Printf("  %s\n    %s\n", dim("prompt"), wrap(p, 90, "    "))
	}
	if meta.Notes != "" {
		fmt.Printf("  %s\n    %s\n", dim("notes"), wrap(meta.Notes, 90, "    "))
	}
}
