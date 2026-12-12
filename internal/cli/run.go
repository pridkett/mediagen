package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/doctor"
	"github.com/pridkett/mediagen/internal/mcpserver"
	"github.com/pridkett/mediagen/internal/tool"
)

func (a *app) cmdVersion() error {
	if a.json {
		return a.out.json(map[string]string{"name": "mediagen", "version": a.version})
	}
	a.out.printf("mediagen %s\n", a.version)
	return nil
}

func runRun(context.Context, *app, parsed) (int, error) {
	e := diag.Usage("missing_tool", "`mediagen run` needs a tool name", "Give one of: "+strings.Join(toolNames(), ", "))
	e.Help = "mediagen help run"
	return 0, e
}

func runMCP(ctx context.Context, a *app, p parsed) (int, error) {
	env, err := a.env(p)
	if err != nil {
		return 0, err
	}
	if a.stdinTTY {
		a.err.para(a.err.yellow("note:")+" ", "  ", "this is an MCP server waiting for JSON-RPC on stdin. An MCP client should start it; see `mediagen help mcp-setup`. Press Ctrl-C to stop.")
	}
	return 0, mcpserver.Serve(ctx, env, a.version)
}

func runTools(_ context.Context, a *app, _ parsed) (int, error) {
	type row struct {
		Name        string   `json:"name"`
		Aliases     []string `json:"aliases,omitempty"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
	}
	rows := []row{}
	for _, t := range tool.All() {
		rows = append(rows, row{t.Name, t.Aliases, t.Title, t.Description})
	}
	if a.json {
		return 0, a.out.json(rows)
	}
	s := a.out
	for _, r := range rows {
		s.printf("%s  %s\n", s.bold(r.Name), s.dim("also: "+strings.Join(r.Aliases, ", ")))
		s.para("  ", "  ", r.Description)
		s.printf("\n")
	}
	s.printf("%s\n", s.inline("Every field of one tool: `mediagen help TOOL`"))
	return 0, nil
}

func runSchema(ctx context.Context, a *app, p parsed) (int, error) {
	models := map[string][]string{} // by tool
	if p.bool("live") {
		env, err := a.env(p)
		if err != nil {
			return 0, err
		}
		for _, t := range tool.All() {
			if t.Model == nil {
				continue
			}
			if models[t.Name], err = env.API(t.Model.Provider).Models(ctx); err != nil {
				return 0, err
			}
		}
	}
	if len(p.args) == 0 {
		all := map[string]any{}
		for _, t := range tool.All() {
			all[t.Name] = map[string]any{"title": t.Title, "description": t.Description, "inputSchema": t.InputSchema(models[t.Name])}
		}
		return 0, a.out.json(all)
	}
	t, ok := tool.Get(p.args[0])
	if !ok {
		return 0, unknown("tool", p.args[0], toolNames())
	}
	return 0, a.out.json(t.InputSchema(models[t.Name]))
}

func runConfig(_ context.Context, a *app, _ parsed) (int, error) {
	type entry struct {
		Name        string   `json:"name"`
		Value       string   `json:"value"`
		Source      string   `json:"source"`
		Description string   `json:"description"`
		Default     string   `json:"default,omitempty"`
		AlsoReads   []string `json:"also_reads,omitempty"`
		Mode        string   `json:"mode,omitempty"`
	}
	var out []entry
	for _, v := range config.Vars {
		val, src := config.Raw(v.Name), config.Source(v.Name)
		switch {
		case val == "" && v.Default != "":
			val, src = v.Default, "default"
		case val == "":
			src = "unset"
		case v.Secret && !strings.HasPrefix(val, "op://"): // a reference isn't secret
			val = mask(val)
		}
		if v.Name == "MEDIAGEN_OUTPUT_DIR" {
			val = config.ExpandHome(val)
		}
		out = append(out, entry{v.Name, val, src, v.Description, v.Default, config.Fallbacks(v.Name), v.Mode})
	}
	if a.json {
		return 0, a.out.json(out)
	}
	s := a.out
	mode := strings.ToLower(out[0].Value)
	for _, e := range out {
		val := e.Value
		if val == "" {
			val = "-"
		}
		src := e.Source
		if src == e.Name {
			src = "set"
		} else if src != "default" && src != "unset" {
			src = "from " + src
		}
		if e.Mode != "" && e.Mode != mode {
			src += ", only used in " + e.Mode + " mode"
		}
		s.printf("%s %s  %s\n", s.cyan(fmt.Sprintf("%-24s", e.Name)), val, s.dim(src))
	}
	s.printf("\n%s\n", s.inline("What each one means: `mediagen help environment`. Test them: `mediagen doctor`"))
	return 0, nil
}

func mask(s string) string {
	if len(s) < 20 {
		return "********"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

func runDoctor(ctx context.Context, a *app, p parsed) (int, error) {
	env, err := a.env(p)
	if err != nil {
		return 0, err
	}
	r := doctor.Run(ctx, env)
	if a.json {
		return r.ExitCode(), a.out.json(r)
	}
	s := a.out
	label := map[string]string{doctor.OK: s.green("ok  "), doctor.Warn: s.yellow("warn"), doctor.Fail: s.red("fail"), doctor.Skip: s.dim("skip")}
	for _, c := range r.Checks {
		s.para(label[c.Status]+"  "+s.bold(c.Name)+"  ", "      ", c.Detail)
	}
	s.printf("\n")
	for _, c := range r.Checks {
		if c.Error != nil {
			a.printError(c.Error)
			s.printf("\n")
		}
	}
	for i, n := range r.Next {
		if r.OK && i > 0 {
			s.printf("  %s\n", s.green(n))
		} else {
			s.para("", "", n)
		}
	}
	return r.ExitCode(), nil
}

func runTool(ctx context.Context, a *app, p parsed) (int, error) {
	t := p.tool
	payload, err := a.payload(t, p)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	// checked before loading settings, so a bad payload is reported first
	if _, err := t.Prepare(raw); err != nil {
		return 0, err
	}
	if p.bool("dry-run") {
		return 0, a.out.json(payload)
	}
	env, err := a.env(p)
	if err != nil {
		return 0, err
	}
	if !a.json && a.err.tty && t.WritesFiles {
		ep := env.API(t.Model.Provider).Endpoint()
		a.err.printf("%s %s via %s …\n", a.err.dim("→"), t.Name, ep.Name)
	}
	res, err := t.Call(ctx, env, raw)
	if err != nil {
		return 0, err
	}
	if a.json {
		return 0, a.out.json(res)
	}
	a.printResult(t, res)
	return 0, nil
}

// payload merges PAYLOAD, then -p, then --set.
func (a *app) payload(t *tool.Tool, p parsed) (map[string]any, error) {
	out := map[string]any{}
	if len(p.args) == 1 {
		if err := a.loadPayload(t, p.args[0], out); err != nil {
			return nil, err
		}
	}
	for _, v := range p.flags["payload"] {
		if err := decodeObject([]byte(v), out, "-p"); err != nil {
			return nil, err
		}
	}
	for _, s := range p.flags["set"] {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			e := diag.Usage("invalid_flag", fmt.Sprintf("--set %q has no field name and value", s),
				"Write --set FIELD=VALUE, e.g. --set "+t.Fields()[0].Name+"=VALUE", "Quote the whole thing when VALUE has spaces: --set 'prompt=a red fox'")
			e.Help = "mediagen help payloads"
			return nil, e
		}
		setPath(out, k, parseValue(v))
	}
	return out, nil
}

// loadPayload reads a file, stdin, inline JSON, or plain text for the main field.
func (a *app) loadPayload(t *tool.Tool, arg string, into map[string]any) error {
	switch {
	case arg == "-":
		b, err := io.ReadAll(a.stdin)
		if err != nil {
			return err
		}
		return decodeObject(b, into, "stdin")
	case strings.HasPrefix(strings.TrimSpace(arg), "{"):
		return decodeObject([]byte(arg), into, "the inline payload")
	}
	b, err := os.ReadFile(config.ExpandHome(arg))
	if err == nil {
		return decodeObject(b, into, "the file "+arg)
	}
	// A mistyped file name must not be sold to the API as a prompt.
	if strings.HasSuffix(strings.ToLower(arg), ".json") || !errors.Is(err, os.ErrNotExist) && strings.Contains(arg, "/") && !strings.Contains(arg, " ") {
		wd, _ := os.Getwd()
		return &diag.Error{Code: "payload_file_unreadable", Message: "cannot read the payload file: " + err.Error() + " (nothing was sent)",
			Details: map[string]any{"path": arg, "working_directory": wd},
			Fixes: []string{"Check the path; relative paths start from the working directory above.",
				"If it really is the text to use, set it explicitly: --set " + shellQuote(mainField(t)+"="+arg)},
			Help: "mediagen help payloads", Exit: diag.ExitUsage, Err: err}
	}
	into[mainField(t)] = arg
	return nil
}

func decodeObject(data []byte, into map[string]any, from string) error {
	err := json.Unmarshal(data, &into)
	if err == nil && into != nil {
		return nil
	}
	e := diag.Usage("invalid_json", from+" is not a JSON object (nothing was sent)")
	e.Help = "mediagen help payloads"
	text := strings.TrimSpace(string(data))
	e.Details = map[string]any{"received": clip(text, 200)}
	if err != nil {
		e.Err = err
		e.Details["parse_error"] = err.Error()
	}
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		e.Details["at_byte"] = syn.Offset
		lo, hi := max(0, int(syn.Offset)-20), min(len(data), int(syn.Offset)+20)
		e.Details["near"] = string(data[lo:hi])
	}
	if text == "" {
		e.Causes = []string{"It is empty. A pipe whose first command failed produces this."}
	} else {
		e.Causes = []string{"JSON needs double quotes around names and strings, and no trailing commas.", "The shell removed the quotes: wrap inline JSON in single quotes."}
	}
	e.Fixes = []string{`A payload looks like this: '{"field":"text","other":1}'`, "Or avoid JSON: plain text as PAYLOAD, and --set FIELD=VALUE for the rest."}
	return e
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// mainField is the field plain text goes to.
func mainField(t *tool.Tool) string {
	props, _ := t.InputSchema(nil)["properties"].(map[string]any)
	for _, f := range []string{"prompt", "text"} {
		if _, ok := props[f]; ok {
			return f
		}
	}
	return "prompt"
}

func parseValue(v string) any {
	var x any
	if err := json.Unmarshal([]byte(v), &x); err == nil {
		return x
	}
	return v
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

func (a *app) printResult(t *tool.Tool, res *tool.Result) {
	s := a.out
	for _, f := range res.Files {
		s.printf("%s %s  %s\n", s.green("✓"), s.bold(f.Path), s.dim(fmt.Sprintf("%s, %s", f.MIMEType, humanBytes(f.Bytes))))
		if f.Sidecar != "" {
			s.printf("  %s %s\n", s.dim("sidecar"), f.Sidecar)
		}
	}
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
		text, ok := v.(string)
		if !ok {
			b, _ := json.Marshal(v)
			text = string(b)
		}
		s.printf("  %s %s\n", s.dim(k), text)
	}
	if t.Name == "list_models" {
		a.printModels(res.Data)
	} else if res.Data != nil {
		_ = s.json(res.Data)
	}
	for _, n := range res.Notes {
		s.para(s.yellow("note:")+" ", "  ", n)
	}
}

func (a *app) printModels(data any) {
	s := a.out
	b, _ := json.Marshal(data)
	var d struct {
		Servers  []string            `json:"servers"`
		Models   []string            `json:"models"`
		ByTool   map[string][]string `json:"by_tool"`
		Defaults map[string]string   `json:"defaults"`
	}
	_ = json.Unmarshal(b, &d)
	s.printf("%s\n", s.dim("from "+strings.Join(d.Servers, ", ")))
	for _, t := range tool.All() {
		if t.Model == nil {
			continue
		}
		s.printf("\n%s\n", s.heading(t.Name))
		list := d.ByTool[t.Name]
		def := d.Defaults[t.Name]
		if def != "" && !slices.Contains(list, def) {
			list = append([]string{def}, list...)
		}
		for _, m := range list {
			if m == def {
				s.printf("  %s %s\n", s.green(m), s.dim("(default)"))
			} else {
				s.printf("  %s\n", m)
			}
		}
		if len(list) == 0 {
			s.para("  ", "  ", s.yellow("none")+" that this key may use. Set "+t.Model.Env+" or pass model if one has an unusual name.")
		}
	}
	s.printf("\n%s\n", s.dim(fmt.Sprintf("%d models in all; --json lists every one.", len(d.Models))))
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
