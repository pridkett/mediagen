package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func runTool(ctx context.Context, t *tool.Tool, args []string) error {
	fs := newFlags(t.Name)
	inline := fs.String("p", "", "")
	var sets multi
	fs.Var(&sets, "set", "")
	model := fs.String("model", "", "")
	out := fs.String("out", "", "")
	dry := fs.Bool("dry-run", false, "")
	if err := parseFlags(fs, t.Name, args, map[string]bool{"p": true, "set": true, "out": true, "model": true}); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return usageErr("%s takes at most one PAYLOAD, got %d: %q", t.Name, fs.NArg(), fs.Args()).
			Hint("quote a prompt that has spaces: mediagen %s \"a red fox in snow\"", t.Name)
	}

	payload := map[string]any{}
	if fs.NArg() == 1 {
		if err := loadPayload(t, fs.Arg(0), payload); err != nil {
			return err
		}
	}
	if *inline != "" {
		if err := json.Unmarshal([]byte(*inline), &payload); err != nil {
			return errs.Wrap(errs.Usage, err, "-p is not a JSON object").
				With("received", *inline).
				Hint("quote it for the shell: -p '{\"prompt\":\"a red fox\"}'")
		}
	}
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return usageErr("--set %q is not KEY=VALUE", s).Hint("example: --set size=1536x1024 --set n=2")
		}
		x := parseValue(v)
		if _, isString := x.(string); !isString && isStringField(t, k) {
			x = v // e.g. image_size=512
		}
		setPath(payload, k, x)
	}
	if *model != "" {
		payload["model"] = *model
	}
	raw, _ := json.Marshal(payload)

	env, err := newEnv(*out)
	if err != nil {
		return err
	}
	if *dry {
		args, err := t.Prepare(raw)
		if err != nil {
			return err
		}
		plan := map[string]any{"tool": t.Name, "arguments": args, "mode": env.Config.Mode, "output_dir": env.Config.OutputDir}
		if t.Provider != "" {
			ep := env.Upstream.Endpoint(t.Provider)
			plan["request"] = strings.Replace(t.Endpoint, " /", " "+ep.BaseURL+"/", 1)
			plan["auth"] = ep.KeyVar + " via " + ep.AuthHeader
		}
		if t.Model != nil {
			if m, why, err := t.ResolveModel(ctx, env, args.String("model")); err == nil {
				plan["model"] = m
				plan["model_from"] = why
			} else {
				plan["model"] = nil
				plan["model_error"] = errs.As(err).Message
			}
		}
		if g.json {
			return printJSON(plan)
		}
		fmt.Println(bold("dry run: nothing was sent"))
		return printJSON(plan)
	}
	if _, err := t.Prepare(raw); err != nil {
		return err
	}
	if !g.json && isTTY(os.Stderr) && t.Provider != "" {
		fmt.Fprintf(os.Stderr, "%s %s via %s …\n", paintWith(colorError, "2", "→"), t.Name, env.Upstream.Describe(t.Provider))
	}
	res, err := t.Call(ctx, env, raw)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(res)
	}
	printResult(res)
	return nil
}

// loadPayload reads a file, stdin, inline JSON, or plain text for the main field.
func loadPayload(t *tool.Tool, arg string, into map[string]any) error {
	var data []byte
	source := arg
	switch {
	case arg == "-":
		if isTTY(os.Stdin) {
			fmt.Fprintln(os.Stderr, dim("reading the JSON payload from stdin; end with Ctrl-D"))
		}
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return errs.Wrap(errs.IO, err, "could not read the payload from stdin")
		}
		data, source = b, "stdin"
	case strings.HasPrefix(strings.TrimSpace(arg), "{"):
		data, source = []byte(arg), "inline argument"
	default:
		b, err := os.ReadFile(config.ExpandHome(arg))
		switch {
		case err == nil:
			data = b
		case errors.Is(err, fs.ErrNotExist) && looksLikePath(arg):
			// A missing file must not silently become a (billed) prompt.
			return errs.New(errs.IO, "payload file %q does not exist", arg).
				With("looked_in", cwdOr(".")).
				Hint("check the file name and directory").
				Hint("to use the text itself as the %s, say so: mediagen %s --set %s=%q", mainFieldOr(t), t.Name, mainFieldOr(t), arg)
		case errors.Is(err, fs.ErrNotExist) && mainField(t) != "":
			// not a file: treat it as the prompt/text
			into[mainField(t)] = arg
			return nil
		case errors.Is(err, fs.ErrNotExist):
			return errs.New(errs.Usage, "payload %q is neither a file nor a JSON object", arg).
				Hint("pass a JSON object: mediagen %s '{...}', a file path, or - for stdin", t.Name)
		default:
			return errs.Wrap(errs.IO, err, "could not read the payload file").With("path", arg)
		}
	}
	if err := json.Unmarshal(data, &into); err != nil {
		e := errs.Wrap(errs.Usage, err, "the payload from %s is not a JSON object", source).
			With("starts_with", truncate(strings.TrimSpace(string(data)), 120))
		var se *json.SyntaxError
		if errors.As(err, &se) {
			e.With("byte_offset", se.Offset)
		}
		return e.Hint("the payload must be one JSON object, e.g. {\"prompt\": \"...\"}; `mediagen help %s` shows the fields", t.Name)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// looksLikePath: one word with a slash or a file extension, e.g. coin.json,
// ./plan, ~/x. Prompts almost always contain spaces.
func looksLikePath(s string) bool {
	if strings.ContainsAny(s, " \t\n") {
		return false
	}
	if strings.ContainsAny(s, "/\\") || strings.HasPrefix(s, "~") {
		return true
	}
	ext := filepath.Ext(s)
	return len(ext) >= 2 && len(ext) <= 6 && ext != s
}

func cwdOr(def string) string {
	if d, err := os.Getwd(); err == nil {
		return d
	}
	return def
}

func mainFieldOr(t *tool.Tool) string {
	if f := mainField(t); f != "" {
		return f
	}
	return "prompt"
}

// mainField is the first of prompt/text/search the schema has.
func mainField(t *tool.Tool) string {
	props, _ := t.InputSchema(nil)["properties"].(map[string]any)
	for _, f := range []string{"prompt", "text", "search"} {
		if _, ok := props[f]; ok {
			return f
		}
	}
	return ""
}

func parseValue(v string) any {
	var x any
	if err := json.Unmarshal([]byte(v), &x); err == nil {
		return x
	}
	return v
}

// isStringField reports whether the schema takes only a string for a
// top-level field.
func isStringField(t *tool.Tool, name string) bool {
	props, _ := t.InputSchema(nil)["properties"].(map[string]any)
	f, _ := props[name].(map[string]any)
	return f["type"] == "string"
}

func setPath(m map[string]any, key string, v any) {
	parts := strings.Split(key, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

func printResult(res *tool.Result) {
	for _, f := range res.Files {
		fmt.Printf("%s %s  %s\n", green("✓"), bold(f.Path), dim(fmt.Sprintf("%s, %s", f.MIMEType, humanBytes(f.Bytes))))
		if f.Sidecar != "" {
			fmt.Printf("  %s %s\n", dim("sidecar "), f.Sidecar)
		}
	}
	if len(res.Meta) > 0 {
		keys := make([]string, 0, len(res.Meta))
		for k := range res.Meta {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := res.Meta[k]
			if v == nil || v == "" {
				continue
			}
			s, ok := v.(string)
			if !ok {
				b, _ := json.Marshal(v)
				s = string(b)
			}
			fmt.Printf("  %s %s\n", dim(fmt.Sprintf("%-8s", k)), s)
		}
	}
	for _, n := range res.Notes {
		fmt.Printf("  %s %s\n", yellow("note"), n)
	}
	if res.Data != nil {
		_ = printJSON(res.Data)
	}
}

func humanBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
