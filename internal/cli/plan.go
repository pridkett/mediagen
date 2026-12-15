package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pridkett/mediagen/internal/audio"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/library"
	"github.com/pridkett/mediagen/internal/tool"
)

var planCommand = &command{
	Name:    "plan",
	Summary: "See what media a game still needs, and generate the gaps",
	Usage:   "mediagen plan [list | show | generate | loops | sync] [IDS...] [--game NAME] [--plan PATH] [--json]",
	Details: "A plan is a game's list of the media it needs (`mediagen help plans` explains the file). " +
		"`mediagen serve` has a page for each plan, for listening and choosing.\n\n" +
		"Subcommands:\n" +
		"  list               the plans that are set up (the default)\n" +
		"  show [IDS]         entries and how their takes stand\n" +
		"  generate [IDS]     make takes until every entry has --takes usable ones (paid calls)\n" +
		"  loops [IDS]        find where music takes can loop, for those without loop points\n" +
		"  sync [IDS]         run the game's import step again for entries that have takes\n\n" +
		"Judge a take with `mediagen lib set ID status=keep rating=4`.",
	Flags: []flagDoc{
		{"--game", "NAME", "Which plan; not needed when there is only one."},
		{"--plan", "PATH", "Use this plan file instead of the ones in library.plans."},
		{"--kind", "KIND", "show, generate, loops, sync: only this group, such as music or sfx."},
		{"--takes", "N", "generate: usable takes each entry should have (default 1, at most 10)."},
		{"--workers", "N", "generate: requests at once (default 2)."},
		{"--dry-run", "", "generate: check every request and report the amount, without sending anything."},
		{"--root", "DIR", "Library folder (default library.root)."},
	},
	Examples: []string{
		"mediagen plan show --kind music",
		"mediagen plan generate --dry-run",
		"mediagen plan generate hub town --takes 3",
		"mediagen plan sync --game therealms",
	},
	SeeAlso: []string{"help plans", "serve", "lib"},
	Run:     runPlan,
}

// addPlans puts plans from --plan ahead of the configured ones.
func addPlans(cfg *config.Config, paths []string) error {
	var add []string
	for _, p := range paths {
		if _, err := library.ReadPlan(p); err != nil {
			return err
		}
		abs, _ := filepath.Abs(config.ExpandHome(p))
		add = append(add, abs)
	}
	cfg.Plans = append(add, cfg.Plans...)
	return nil
}

func runPlan(ctx context.Context, args []string) error {
	fs := newFlags("plan")
	game := fs.String("game", "", "")
	path := fs.String("plan", "", "")
	kind := fs.String("kind", "", "")
	takes := fs.Int("takes", 1, "")
	workers := fs.Int("workers", 2, "")
	dry := fs.Bool("dry-run", false, "")
	root := fs.String("root", "", "")
	if err := parseFlags(fs, "plan", args, map[string]bool{"game": true, "plan": true, "kind": true, "takes": true, "workers": true, "root": true}); err != nil {
		return err
	}
	env, err := newEnv("")
	if err != nil {
		return err
	}
	if *root != "" {
		env.Config.LibraryRoot = config.ExpandHome(*root)
	}
	if *path != "" {
		env.Config.Plans = nil
		if err := addPlans(env.Config, []string{*path}); err != nil {
			return err
		}
	}
	sub, ids := "list", []string(nil)
	if fs.NArg() > 0 {
		sub, ids = fs.Arg(0), fs.Args()[1:]
	}
	if sub == "list" {
		if len(ids) > 0 {
			return usageErr("plan list takes no arguments")
		}
		return listPlans(env)
	}
	if sub != "show" && sub != "generate" && sub != "loops" && sub != "sync" {
		return usageErr("plan has no subcommand %q", sub).Hint("subcommands: list, show, generate, loops, sync")
	}
	p, err := library.FindPlan(env.Config, *game)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, _, err := p.Find(*kind, id); err != nil {
			return err
		}
	}
	l, _, err := library.Open(env.Config.LibraryRoot)
	if err != nil {
		return err
	}
	wanted := func(g *library.PlanGroup, e *library.PlanEntry) bool {
		if *kind != "" && g.Kind != *kind {
			return false
		}
		for _, id := range ids {
			if id == e.ID {
				return true
			}
		}
		return len(ids) == 0
	}
	switch sub {
	case "show":
		return showPlan(p, l, wanted)
	case "loops":
		return loopPlan(ctx, env, p, l, wanted)
	case "sync":
		return syncPlan(ctx, p, l, wanted, len(ids) > 0)
	}
	todo, err := p.Missing(l, *kind, ids, *takes, nil)
	if err != nil {
		return err
	}
	return fillPlan(ctx, env, p, todo, *workers, *dry)
}

func listPlans(env *tool.Env) error {
	plans, bad := library.Plans(env.Config)
	if g.json {
		out := []map[string]any{}
		for _, p := range plans {
			out = append(out, map[string]any{"game": p.Game, "title": p.Title, "plan": p.Path})
		}
		if bad != nil {
			return bad
		}
		return printJSON(map[string]any{"plans": out})
	}
	for _, p := range plans {
		fmt.Printf("%s  %s  %s\n", bold(p.Game), p.Title, dim(p.Path))
	}
	if bad == nil && len(plans) == 0 {
		fmt.Printf("no plans are set up: list them in library.plans in %s\n", config.Path())
	}
	return bad
}

func showPlan(p *library.Plan, l *library.Library, wanted func(*library.PlanGroup, *library.PlanEntry) bool) error {
	st := p.State(l)
	for i, pg := range p.Groups {
		var keep []library.EntryState
		for j, e := range pg.Entries {
			if wanted(pg, e) {
				keep = append(keep, st.Groups[i].Entries[j])
			}
		}
		st.Groups[i].Entries = keep
	}
	if g.json {
		return printJSON(st)
	}
	kept, all := 0, 0
	for _, pg := range st.Groups {
		if len(pg.Entries) == 0 {
			continue
		}
		fmt.Printf("%s\n", bold(pg.Title))
		for _, e := range pg.Entries {
			all++
			k, c, r := e.Count("keep"), e.Count("candidate"), e.Count("reject")+e.Count("replaced")
			mark := green("✓")
			if k > 0 {
				kept++
			} else if c > 0 {
				mark = yellow("?")
			} else {
				mark = red("✗")
			}
			fmt.Printf("  %s %-18s %d kept, %d to review, %d rejected\n", mark, e.ID, k, c, r)
		}
	}
	fmt.Printf("%d of %d entries have a kept take\n", kept, all)
	return nil
}

func syncPlan(ctx context.Context, p *library.Plan, l *library.Library, wanted func(*library.PlanGroup, *library.PlanEntry) bool, named bool) error {
	if len(p.OnChange) == 0 {
		return errs.New(errs.Validation, "this plan has no on_change command to run").With("plan", p.Path)
	}
	done := []map[string]any{}
	for _, pg := range p.Groups {
		for _, e := range pg.Entries {
			if !wanted(pg, e) || !named && len(p.Takes(l, pg.Kind, e.ID)) == 0 {
				continue
			}
			summary, err := p.Change(ctx, l, pg.Kind, e.ID)
			if err != nil {
				return errs.As(err).With("entry", pg.Kind+"/"+e.ID).With("synced_before_it", len(done))
			}
			done = append(done, map[string]any{"kind": pg.Kind, "id": e.ID, "summary": summary})
			if !g.json {
				fmt.Printf("%s %s: %s\n", green("✓"), e.ID, summary)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
	if g.json {
		return printJSON(map[string]any{"synced": done})
	}
	fmt.Printf("%d entries synced\n", len(done))
	return nil
}

// loopPlan finds loop points for every usable take that has none.
func loopPlan(ctx context.Context, env *tool.Env, p *library.Plan, l *library.Library, wanted func(*library.PlanGroup, *library.PlanEntry) bool) error {
	done := []map[string]any{}
	for _, pg := range p.Groups {
		for _, e := range pg.Entries {
			if !pg.Start || !wanted(pg, e) {
				continue
			}
			for _, take := range p.Takes(l, pg.Kind, e.ID) {
				if !library.Usable(take) || take.Meta.Start > 0 || take.Meta.End > 0 {
					continue
				}
				name := e.ID + " " + strings.TrimSuffix(filepath.Base(take.Path), filepath.Ext(take.Path))
				it, notes, err := l.SetLoop(ctx, env.Config, take.ID, -1)
				if errors.Is(err, audio.ErrNoLoop) {
					if !g.json {
						fmt.Printf("%s %s: %s\n", yellow("-"), name, audio.ErrNoLoop.Message)
					}
					continue
				}
				if err != nil {
					return errs.As(err).With("take", name).With("done_before_it", len(done))
				}
				done = append(done, map[string]any{"kind": pg.Kind, "id": e.ID, "take": it.ID, "start": it.Meta.Start, "end": it.Meta.End, "match": it.Meta.LoopMatch})
				if !g.json {
					fmt.Printf("%s %s %s\n", green("✓"), name, strings.Join(notes, "; "))
				}
			}
		}
	}
	if g.json {
		return printJSON(map[string]any{"loops": done})
	}
	fmt.Printf("%d take(s) given loop points\n", len(done))
	return nil
}

func fillPlan(ctx context.Context, env *tool.Env, p *library.Plan, todo []library.Missing, workers int, dry bool) error {
	n, seconds := 0, 0.0
	for _, m := range todo {
		req := m.Group.Request(m.Entry)
		raw, _ := json.Marshal(req)
		t, _ := tool.Get(m.Group.Tool)
		if _, err := t.Prepare(raw); err != nil {
			return errs.As(err).With("entry", m.Group.Kind+"/"+m.Entry.ID)
		}
		n += m.N
		seconds += float64(m.N) * library.RequestSeconds(req)
	}
	size := fmt.Sprintf("%d take(s)", n)
	if seconds > 0 {
		size += ", " + strconv.FormatFloat(seconds/60, 'f', 1, 64) + " minutes of audio"
	}
	if dry || n == 0 {
		if g.json {
			return printJSON(map[string]any{"takes": n, "seconds": seconds, "dry_run": dry})
		}
		if n == 0 {
			fmt.Println("nothing is missing")
		} else {
			fmt.Printf("%s every request is valid. Would generate %s: %s\n", green("✓"), size, strings.Trim(fmt.Sprint(todo), "[]"))
		}
		return nil
	}
	q := library.NewQueue(env, workers)
	if !g.json {
		fmt.Printf("%s: generating %s\n", bold(p.Title), size)
		q.Finished = func(j library.TakeJob) {
			if j.Status == "done" {
				fmt.Printf("%s %s take %d %s\n", green("✓"), j.ID, j.Take, dim(strconv.Itoa(int(j.Seconds))+" s"))
				if j.Note != "" {
					fmt.Printf("  %s %s\n", yellow("note"), j.Note)
				}
			} else {
				fmt.Printf("%s %s take %d: %s\n", red("✗"), j.ID, j.Take, j.Error)
			}
		}
	}
	for _, m := range todo {
		for range m.N {
			if _, err := q.Add(ctx, p, m.Group.Kind, m.Entry.ID, nil); err != nil {
				q.Cancel("", "stopped")
				q.Wait()
				return err
			}
		}
	}
	q.Wait()
	jobs := q.Jobs(p.Game)
	made := 0
	var first *library.TakeJob
	for i, j := range jobs {
		if j.Status == "done" {
			made++
		} else if first == nil || first.Status == "cancelled" && j.Status == "failed" {
			first = &jobs[i]
		}
	}
	if first != nil {
		e := errs.New(errs.Upstream, "%d of %d takes were made; %s: %s", made, len(jobs), first.ID, first.Error).With("jobs", jobs)
		if !g.json {
			e.Fields = nil
		}
		if first.Hint != "" {
			e.Hint("%s", first.Hint)
		}
		return e.Hint("run the same command again to fill the gaps")
	}
	if g.json {
		return printJSON(map[string]any{"made": made, "jobs": jobs})
	}
	fmt.Printf("%d take(s) made. Listen and choose with `mediagen serve`, under Plans.\n", made)
	return nil
}
