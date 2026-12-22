package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/errs"
)

// check is one doctor step.
func printCheck(c diag.Check) {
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
	if !g.json {
		fmt.Println(bold("mediagen doctor") + dim(" — checking settings, keys, server, auth and models"))
		fmt.Println()
	}

	var emit func(diag.Check)
	if !g.json {
		emit = printCheck
	}
	env, err := newEnv(*out)
	var rep diag.Report
	if err != nil {
		rep = diag.FailedSettings(err, emit)
	} else {
		rep = diag.Run(ctx, env, liveSet, *out, emit)
		if len(liveSet) == 0 && !g.json {
			fmt.Println(dim("\n  (no live generation; add --live sfx to make a real 0.5 s sound, or --live all)"))
		}
	}
	return finishDoctor(rep)
}

func finishDoctor(rep diag.Report) error {
	if g.json {
		if err := printJSON(rep); err != nil {
			return err
		}
	} else {
		fmt.Println()
		if !rep.OK {
			fmt.Println(red(bold("✗ some checks failed")) + " — the → lines under each one say what to do. `mediagen help testing` has more.")
		} else {
			fmt.Println(green(bold("✓ all checks passed")))
		}
	}
	if !rep.OK {
		return silentExit(errs.ExitCode(rep.FirstKind))
	}
	return nil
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
			for _, k := range diag.LiveNames {
				out[k] = true
			}
		case "sfx", "image", "image_edit", "google_image", "google_image_edit", "music", "speech":
			out[p] = true
		case "":
		default:
			return nil, usageErr("--live: unknown check %q", p).Hint("use a comma list of sfx, image, image_edit, google_image, google_image_edit, music, speech, or all")
		}
	}
	return out, nil
}
