// Package cli is mediagen's command line. Every generation command is the
// same registry call the MCP server makes, fed from a JSON payload.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/mcpserver"
	"github.com/pridkett/mediagen/internal/proxy"
	"github.com/pridkett/mediagen/internal/tool"
)

// Main runs the CLI and returns the exit code.
func Main(args []string, version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, args, version); err != nil {
		var u usageError
		if errors.As(err, &u) {
			fmt.Fprintln(os.Stderr, red("error: ")+err.Error())
			fmt.Fprintln(os.Stderr, "run `mediagen help` for usage")
			return 2
		}
		fmt.Fprintln(os.Stderr, red("error: ")+err.Error())
		return 1
	}
	return 0
}

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

func run(ctx context.Context, args []string, version string) error {
	if len(args) == 0 {
		usage(os.Stdout)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		usage(os.Stdout)
		return nil
	case "version", "--version":
		fmt.Println("mediagen", version)
		return nil
	case "mcp":
		env, err := newEnv("")
		if err != nil {
			return err
		}
		return mcpserver.Serve(ctx, env, version)
	case "tools":
		return cmdTools(rest)
	case "schema":
		return cmdSchema(ctx, rest)
	case "config":
		return cmdConfig(rest)
	case "run":
		if len(rest) == 0 {
			return usageError{"run needs a tool name; see `mediagen tools`"}
		}
		return cmdRun(ctx, rest[0], rest[1:])
	}
	if _, ok := tool.Get(cmd); ok {
		return cmdRun(ctx, cmd, rest)
	}
	return usageError{fmt.Sprintf("unknown command %q", cmd)}
}

func newEnv(outDir string) (*tool.Env, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if outDir != "" {
		cfg.OutputDir = config.ExpandHome(outDir)
	}
	return &tool.Env{Config: cfg, Proxy: proxy.New(cfg)}, nil
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `%s generate images, music, sound effects and speech through simple-llm-proxy

%s
  mediagen mcp                          serve every tool over MCP (stdio)
  mediagen tools [--json]               list tools
  mediagen schema [TOOL] [--live]       print a tool's JSON Schema (all tools if none)
  mediagen config [--json]              show settings and where they come from
  mediagen TOOL [PAYLOAD] [flags]       run a tool (also: mediagen run TOOL ...)

%s
  PAYLOAD      a JSON file, "-" for stdin, inline JSON, or plain text for the
               tool's main field (prompt / text)
  -p JSON      inline JSON payload (merged over PAYLOAD)
  --set K=V    set one field; V is parsed as JSON when it can be (n=2,
               loop=true) and dotted keys nest (voice_settings.speed=1.1)
  --out DIR    output directory for this run (default $MEDIAGEN_OUTPUT_DIR)
  --json       print the result as JSON
  --dry-run    validate and print the payload without calling the proxy

%s
`, bold("mediagen"), bold("Usage"), bold("Run flags"), bold("Tools"))
	for _, t := range tool.All() {
		names := t.Name
		if len(t.Aliases) > 0 {
			names += " (" + strings.Join(t.Aliases, ", ") + ")"
		}
		fmt.Fprintf(w, "  %-36s %s\n", names, t.Title)
	}
	fmt.Fprintf(w, `
%s
  mediagen image "pixel-art tavern sign, 16 colours" --set size=1536x1024
  mediagen sfx '{"text":"coin pickup, retro 8-bit","duration_seconds":0.6}'
  mediagen music payload.json --out ~/realms/audio
  echo '{"prompt":"lofi chiptune"}' | mediagen music - --set force_instrumental=true

%s
`, bold("Examples"), bold("Environment"))
	for _, v := range config.Vars {
		d := v.Description
		if v.Default != "" {
			d += " (default " + v.Default + ")"
		}
		fmt.Fprintf(w, "  %-24s %s\n", v.Name, d)
	}
}

func cmdTools(args []string) error {
	fs := flag.NewFlagSet("tools", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	type row struct {
		Name        string   `json:"name"`
		Aliases     []string `json:"aliases,omitempty"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
	}
	var rows []row
	for _, t := range tool.All() {
		rows = append(rows, row{t.Name, t.Aliases, t.Title, t.Description})
	}
	if *asJSON {
		return printJSON(rows)
	}
	for _, r := range rows {
		fmt.Printf("%s  %s\n", bold(r.Name), dim(strings.Join(r.Aliases, ", ")))
		fmt.Printf("  %s\n\n", wrap(r.Description, 76, "  "))
	}
	return nil
}

func cmdSchema(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	live := fs.Bool("live", false, "ask the proxy for model aliases and list them in the schema")
	if err := fs.Parse(reorder(args, map[string]bool{})); err != nil {
		return usageError{err.Error()}
	}
	var models []string
	if *live {
		env, err := newEnv("")
		if err != nil {
			return err
		}
		if models, err = env.Proxy.Models(ctx); err != nil {
			return err
		}
	}
	if fs.NArg() == 0 {
		all := map[string]any{}
		for _, t := range tool.All() {
			all[t.Name] = map[string]any{"title": t.Title, "description": t.Description, "inputSchema": t.InputSchema(models)}
		}
		return printJSON(all)
	}
	t, ok := tool.Get(fs.Arg(0))
	if !ok {
		return usageError{fmt.Sprintf("unknown tool %q", fs.Arg(0))}
	}
	return printJSON(t.InputSchema(models))
}

func cmdConfig(args []string) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	type entry struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Source string `json:"source"`
	}
	var out []entry
	for _, v := range config.Vars {
		val, src := config.Raw(v.Name), config.Source(v.Name)
		switch {
		case val == "" && v.Default != "":
			val, src = v.Default, "default"
		case val == "":
			src = "unset"
		case v.Secret && strings.HasPrefix(val, "op://"):
			// show the reference, it's not a secret
		case v.Secret:
			val = mask(val)
		}
		if v.Name == "MEDIAGEN_OUTPUT_DIR" {
			val = cfg.OutputDir
		}
		out = append(out, entry{v.Name, val, src})
	}
	if *asJSON {
		return printJSON(out)
	}
	for _, e := range out {
		fmt.Printf("%-24s %s  %s\n", e.Name, e.Value, dim(e.Source))
	}
	return nil
}

func mask(s string) string {
	if len(s) <= 8 {
		return "********"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

// reorder moves flags ahead of positional arguments so `mediagen image
// "prompt" --json` works with the flag package.
func reorder(args []string, withValue map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if withValue[name] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func cmdRun(ctx context.Context, name string, args []string) error {
	t, ok := tool.Get(name)
	if !ok {
		return usageError{fmt.Sprintf("unknown tool %q", name)}
	}
	fs := flag.NewFlagSet(t.Name, flag.ContinueOnError)
	inline := fs.String("p", "", "inline JSON payload")
	var sets multi
	fs.Var(&sets, "set", "KEY=VALUE field (repeatable)")
	out := fs.String("out", "", "output directory")
	asJSON := fs.Bool("json", false, "JSON output")
	dry := fs.Bool("dry-run", false, "validate and print the payload only")
	if err := fs.Parse(reorder(args, map[string]bool{"p": true, "set": true, "out": true})); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() > 1 {
		return usageError{"give at most one PAYLOAD; quote a prompt with spaces"}
	}

	payload := map[string]any{}
	if fs.NArg() == 1 {
		if err := loadPayload(t, fs.Arg(0), payload); err != nil {
			return err
		}
	}
	if *inline != "" {
		if err := json.Unmarshal([]byte(*inline), &payload); err != nil {
			return usageError{"-p is not a JSON object: " + err.Error()}
		}
	}
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return usageError{fmt.Sprintf("--set %q: want KEY=VALUE", s)}
		}
		setPath(payload, k, parseValue(v))
	}
	raw, _ := json.Marshal(payload)

	if *dry {
		if _, err := t.Prepare(raw); err != nil {
			return err
		}
		return printJSON(payload)
	}
	env, err := newEnv(*out)
	if err != nil {
		return err
	}
	if !*asJSON && isTTY(os.Stderr) {
		fmt.Fprintf(os.Stderr, "%s %s via %s …\n", dim("→"), t.Name, env.Proxy.BaseURL())
	}
	res, err := t.Call(ctx, env, raw)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(res)
	}
	printResult(res)
	return nil
}

// loadPayload reads a file, stdin, inline JSON, or plain text for the main field.
func loadPayload(t *tool.Tool, arg string, into map[string]any) error {
	var data []byte
	switch {
	case arg == "-":
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		data = b
	case strings.HasPrefix(strings.TrimSpace(arg), "{"):
		data = []byte(arg)
	default:
		if b, err := os.ReadFile(config.ExpandHome(arg)); err == nil {
			data = b
		} else if f := mainField(t); f != "" {
			into[f] = arg
			return nil
		} else {
			return err
		}
	}
	if err := json.Unmarshal(data, &into); err != nil {
		return usageError{"payload is not a JSON object: " + err.Error()}
	}
	return nil
}

// mainField is the first of prompt/text the schema has.
func mainField(t *tool.Tool) string {
	props, _ := t.InputSchema(nil)["properties"].(map[string]any)
	for _, f := range []string{"prompt", "text"} {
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
			fmt.Printf("  %s %s\n", dim("sidecar"), f.Sidecar)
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
			fmt.Printf("  %s %s\n", dim(k), s)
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

func wrap(s string, width int, indent string) string {
	var b strings.Builder
	col := 0
	for _, w := range strings.Fields(s) {
		if col > 0 && col+1+len(w) > width {
			b.WriteString("\n" + indent)
			col = 0
		} else if col > 0 {
			b.WriteByte(' ')
			col++
		}
		b.WriteString(w)
		col += len(w)
	}
	return b.String()
}
