package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/mcpserver"
	"github.com/pridkett/mediagen/internal/providers/comfyui"
	"github.com/pridkett/mediagen/internal/tool"
)

// flagDoc documents one flag.
type flagDoc struct {
	Name string `json:"name"`
	Arg  string `json:"arg,omitempty"`
	Desc string `json:"description"`
}

// command is a built-in (non-tool) command.
type command struct {
	Name     string                                         `json:"name"`
	Summary  string                                         `json:"summary"`
	Usage    string                                         `json:"usage"`
	Details  string                                         `json:"details,omitempty"`
	Flags    []flagDoc                                      `json:"flags,omitempty"`
	Examples []string                                       `json:"examples,omitempty"`
	SeeAlso  []string                                       `json:"see_also,omitempty"`
	Run      func(ctx context.Context, args []string) error `json:"-"`
}

// globalFlags work with every command.
var globalFlags = []flagDoc{
	{"--json", "", "Machine-readable output. Compact on a pipe; indented and coloured on a terminal. Errors become {\"error\":{...}} on stdout."},
	{"--mode", "MODE", "direct (the default: OpenAI/Google/ElevenLabs with your own keys) or proxy (through a simple-llm-proxy). Overrides MEDIAGEN_MODE and the config file."},
	{"--color / --no-color", "", "Force colour on or off. Default: on when the stream is a terminal and NO_COLOR is unset."},
	{"-h, --help", "", "Show help for the command (or tool) instead of running it."},
}

var runFlags = []flagDoc{
	{"PAYLOAD", "", "The arguments: a JSON file path, \"-\" for stdin, an inline JSON object, or plain text for the tool's main field (prompt/text)."},
	{"-p", "JSON", "Inline JSON object merged over PAYLOAD."},
	{"--set", "KEY=VALUE", "Set one field; repeatable. VALUE is parsed as JSON when it can be (n=2, loop=true, images='[\"a.png\"]'), else taken as a string. Dotted keys nest (voice_settings.speed=1.1)."},
	{"--model", "MODEL", "Shortcut for --set model=MODEL."},
	{"--out", "DIR", "Output directory for this run (default $MEDIAGEN_OUTPUT_DIR, else ~/mediagen)."},
	{"--dry-run", "", "Validate and print the final arguments, the model that would be used and where the request would go, without calling anything."},
}

var commands []*command

func init() {
	commands = []*command{
		{
			Name: "help", Summary: "Show the manual, a command's help, a tool's fields, or a topic",
			Usage: "mediagen help [COMMAND | TOOL | TOPIC] [--json]",
			Details: "With no argument: the overview. With a command or tool name: everything about it, including every field, " +
				"its type, allowed values and default. With a topic: a guide (see the TOPICS list). --json returns the same " +
				"information as structured data; `mediagen help --json` is the complete machine-readable manual.",
			Examples: []string{"mediagen help", "mediagen help sfx", "mediagen help testing", "mediagen help --json"},
			Run: func(ctx context.Context, args []string) error {
				if len(args) > 1 {
					return usageErr("help takes at most one name, got %d", len(args))
				}
				return showHelp(args)
			},
		},
		{
			Name: "doctor", Summary: "Test the configuration and the connection, step by step",
			Usage: "mediagen doctor [--live TOOLS] [--mode MODE] [--json]",
			Details: "Checks, in order: settings and where they came from; that each needed key is set; " +
				"that the server answers (proxy /health, or the provider APIs in direct mode); that the key is accepted " +
				"(GET /v1/models); and which model every tool would use. With --live it also makes tiny real generations " +
				"(these cost a little): sfx is a 0.5 s sound, image is one low-quality 1024px image, music is 3 s, speech " +
				"is one short line (needs a voice: MEDIAGEN_DOCTOR_VOICE_ID). Every failed step says why and how to fix it. " +
				"Exit code is 0 when everything checked passes. See `mediagen help testing`.",
			Flags: []flagDoc{
				{"--live", "TOOLS", "Also run real generations: comma list of sfx, image, image_edit (makes an image, then edits it), google_image, google_image_edit, music, speech, or \"all\". Default: none."},
				{"--out", "DIR", "Where --live writes its files (default: a temp directory)."},
			},
			Examples: []string{"mediagen doctor", "mediagen doctor --live sfx", "mediagen doctor --mode direct --live sfx,image", "mediagen doctor --json"},
			SeeAlso:  []string{"help testing", "help config", "config"},
			Run:      runDoctor,
		},
		{
			Name: "config", Summary: "Show settings, find or create the config file",
			Usage: "mediagen config [show | path | init [--force]] [--json]",
			Details: "Settings come from (highest first) flags, environment variables, the config file, defaults. " +
				"The file is TOML at $MEDIAGEN_CONFIG, else $XDG_CONFIG_HOME/mediagen/config.toml, else ~/.config/mediagen/config.toml. " +
				"`config` (or `config show`) lists every setting: its file key, environment variable, the value in effect " +
				"(keys masked) and where it came from; plus the mode, why it was chosen, and where each tool's requests go. " +
				"`config path` prints the file's path and whether it exists. `config init` writes a commented template there " +
				"(mode 0600, directory 0700; --mode proxy starts it in proxy mode); it refuses to overwrite an existing file without --force.",
			Flags: []flagDoc{{"--force", "", "config init: overwrite an existing file."}},
			Examples: []string{"mediagen config", "mediagen config --json", "mediagen config path", "mediagen config init",
				"mediagen config init --mode proxy", "MEDIAGEN_CONFIG=./test.toml mediagen config"},
			SeeAlso: []string{"help config", "doctor"},
			Run:     runConfig,
		},
		{
			Name: "tools", Summary: "List the generation tools",
			Usage:    "mediagen tools [--json]",
			Details:  "One line per tool with its aliases. `mediagen help TOOL` gives the details.",
			Examples: []string{"mediagen tools", "mediagen tools --json"},
			Run:      runTools,
		},
		{
			Name: "schema", Summary: "Print a tool's JSON Schema (what MCP clients see)",
			Usage: "mediagen schema [TOOL] [--live]",
			Details: "Prints the exact input schema the MCP server advertises: every field with description, type, enum, " +
				"range and default. Without TOOL, prints all tools as {name: {title, description, inputSchema}}. " +
				"--live asks the proxy which model aliases this key may use and lists them in the model field, as the MCP server does. Always JSON.",
			Flags:    []flagDoc{{"--live", "", "Include the live model aliases (needs a working proxy key)."}},
			Examples: []string{"mediagen schema image", "mediagen schema music_compose --live", "mediagen schema > tools.json"},
			SeeAlso:  []string{"help TOOL"},
			Run:      runSchema,
		},
		{
			Name: "run", Summary: "Run a tool by name (same as `mediagen TOOL`)",
			Usage:    "mediagen run TOOL [PAYLOAD] [-p JSON] [--set K=V]... [--model M] [--out DIR] [--dry-run] [--json]",
			Details:  "Every tool is also a command of its own: `mediagen run sound_effect ...` equals `mediagen sfx ...`.",
			Flags:    runFlags,
			Examples: []string{"mediagen run image_generate '{\"prompt\":\"a red fox\"}'"},
			SeeAlso:  []string{"help payloads", "help output"},
			Run: func(ctx context.Context, args []string) error {
				if len(args) == 0 {
					return usageErr("run needs a tool name").Hint("`mediagen tools` lists them")
				}
				t, ok := tool.Get(args[0])
				if !ok {
					e := usageErr("unknown tool %q", args[0])
					if s := tool.Closest(args[0], tool.Names()); s != "" {
						e.Hint("did you mean %q?", s)
					}
					return e
				}
				return runTool(ctx, t, args[1:])
			},
		},
		{
			Name: "mcp", Summary: "Serve every tool over MCP on stdin/stdout",
			Usage: "mediagen mcp",
			Details: "Speaks the Model Context Protocol (JSON-RPC over stdio) for Claude Code, Claude Desktop, Codex, ChatGPT " +
				"and other MCP clients. Configuration comes from the environment, so pass keys in the client's env block. " +
				"Logs and startup warnings go to stderr. See `mediagen help mcp` for client setup and how to test it by hand.",
			Examples: []string{
				"claude mcp add mediagen -e MEDIAGEN_PROXY_URL=https://proxy.example.com -e MEDIAGEN_PROXY_KEY=sk-... -- mediagen mcp",
				`printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | mediagen mcp`,
			},
			SeeAlso: []string{"help mcp", "doctor"},
			Run: func(ctx context.Context, args []string) error {
				if len(args) > 0 {
					return usageErr("mcp takes no arguments, got %q", strings.Join(args, " "))
				}
				env, err := newEnv("")
				if err != nil {
					return err
				}
				return mcpserver.Serve(ctx, env, g.version)
			},
		},
		libCommand,
		planCommand,
		serveCommand,
		{
			Name: "version", Summary: "Print the version",
			Usage: "mediagen version [--json]",
			Run: func(ctx context.Context, args []string) error {
				if g.json {
					return printJSON(map[string]string{"name": "mediagen", "version": g.version, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH})
				}
				fmt.Printf("mediagen %s (%s, %s/%s)\n", g.version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
				return nil
			},
		},
	}
}

func findCommand(name string) *command {
	for _, c := range commands {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// newFlags makes a FlagSet whose errors become verbose usage errors.
func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseFlags(fs *flag.FlagSet, cmd string, args []string, withValue map[string]bool) error {
	if err := fs.Parse(reorder(args, withValue)); err != nil {
		var names []string
		fs.VisitAll(func(f *flag.Flag) { names = append(names, "--"+f.Name) })
		e := usageErr("%s: %v", cmd, err).
			With("accepted_flags", strings.Join(names, " ")+" (plus the global --json --mode --color --no-color --help)")
		return e.Hint("`mediagen help %s` documents each flag", cmd)
	}
	return nil
}

// reorder moves flags ahead of positional arguments so flags work anywhere.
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

func runTools(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usageErr("tools takes no arguments")
	}
	type row struct {
		Name     string   `json:"name"`
		Aliases  []string `json:"aliases,omitempty"`
		Title    string   `json:"title"`
		Provider string   `json:"provider,omitempty"`
		Endpoint string   `json:"endpoint,omitempty"`
		Summary  string   `json:"description"`
	}
	var rows []row
	for _, t := range tool.All() {
		rows = append(rows, row{t.Name, t.Aliases, t.Title, string(t.Provider), t.Endpoint, t.Description})
	}
	if g.json {
		return printJSON(rows)
	}
	for _, r := range rows {
		fmt.Printf("%s  %s\n", bold(r.Name), dim(strings.Join(r.Aliases, ", ")))
		fmt.Printf("  %s\n\n", wrap(r.Summary, 76, "  "))
	}
	fmt.Println(dim("`mediagen help TOOL` lists every field; `mediagen TOOL --help` does the same."))
	return nil
}

func runSchema(ctx context.Context, args []string) error {
	fs := newFlags("schema")
	live := fs.Bool("live", false, "")
	if err := parseFlags(fs, "schema", args, nil); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return usageErr("schema takes at most one tool name")
	}
	var models []string
	if *live {
		env, err := newEnv("")
		if err != nil {
			return err
		}
		if models, err = env.Upstream.Models(ctx); err != nil {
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
		return unknownTool(fs.Arg(0))
	}
	return printJSON(t.InputSchema(models))
}

func unknownTool(name string) *errs.Error {
	e := usageErr("unknown tool %q", name).With("tools", strings.Join(tool.Names(), ", "))
	if s := tool.Closest(name, tool.Names()); s != "" {
		e.Hint("did you mean %q?", s)
	}
	return e
}

func runConfig(ctx context.Context, args []string) error {
	sub := "show"
	force := false
	var rest []string
	for _, a := range args {
		if a == "--force" || a == "-f" {
			force = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) > 0 {
		sub = rest[0]
		rest = rest[1:]
	}
	if len(rest) > 0 {
		return usageErr("unexpected argument %q after `config %s`", rest[0], sub)
	}
	switch sub {
	case "show":
	case "path":
		return runConfigPath()
	case "init":
		return runConfigInit(force)
	default:
		e := usageErr("unknown config subcommand %q", sub).With("subcommands", "show, path, init")
		if sub == "help" {
			e.Hint("did you mean `mediagen help config`?")
		}
		return e
	}
	if force {
		return usageErr("--force only applies to `mediagen config init`")
	}
	env, err := newEnv("")
	if err != nil {
		return err
	}
	cfg := env.Config
	type entry struct {
		Name        string `json:"name"`
		Key         string `json:"file_key"`
		Value       string `json:"value"`
		Source      string `json:"source"`
		Description string `json:"description"`
	}
	var vars []entry
	for _, v := range config.Vars {
		val, src := config.Raw(v.Name), config.Source(v.Name)
		switch {
		case val == "" && v.Default != "":
			val, src = v.Default, "default"
		case val == "":
			src = "unset"
		case v.Secret:
			val = mask(val)
		}
		switch v.Name {
		case "MEDIAGEN_OUTPUT_DIR":
			val = cfg.OutputDir
		case "MEDIAGEN_LIBRARY_ROOT":
			val = cfg.LibraryRoot
		case "MEDIAGEN_COMFYUI_WORKFLOWS":
			val = comfyui.Dir()
		case "MEDIAGEN_PROXY_URL":
			val = cfg.ProxyURL
		case "MEDIAGEN_OPENAI_BASE_URL":
			val = cfg.OpenAIURL
		case "MEDIAGEN_GOOGLE_BASE_URL":
			val = cfg.GoogleURL
		case "MEDIAGEN_ELEVENLABS_BASE_URL":
			val = cfg.ElevenLabsURL
		case "MEDIAGEN_MODE":
			val = string(cfg.Mode)
			if cfg.ModeReason != src && cfg.ModeReason != "the default" {
				val += " (" + cfg.ModeReason + ")"
			}
		}
		vars = append(vars, entry{v.Name, v.Key, val, src, v.Description})
	}
	routes := map[string]any{}
	for _, t := range tool.All() {
		if t.Provider == "" {
			continue
		}
		ep := env.Upstream.Endpoint(t.Provider)
		path := t.Endpoint
		if f := strings.Fields(t.Endpoint); len(f) > 1 {
			path = f[1]
		}
		routes[t.Name] = map[string]string{"url": ep.BaseURL + path, "key": ep.KeyVar, "auth": ep.AuthHeader}
	}
	file, _ := config.LoadFile()
	out := map[string]any{
		"config_file": map[string]any{"path": file.Path, "exists": file.Exists},
		"mode":        cfg.Mode,
		"mode_reason": cfg.ModeReason,
		"output_dir":  cfg.OutputDir,
		"timeout":     cfg.Timeout.String(),
		"variables":   vars,
		"routes":      routes,
	}
	if g.json {
		return printJSON(out)
	}
	fmt.Printf("%s %s  %s\n", bold("mode:"), cyan(string(cfg.Mode)), dim("("+cfg.ModeReason+")"))
	fmt.Printf("%s %s\n", bold("output:"), cfg.OutputDir)
	fstate := dim("(not created; `mediagen config init` writes one)")
	if file.Exists {
		fstate = green("(loaded)")
	}
	fmt.Printf("%s %s %s\n\n", bold("config file:"), file.Path, fstate)
	fmt.Printf("  %s\n", dim(fmt.Sprintf("%-20s %-30s %s", "FILE KEY", "ENV VARIABLE", "VALUE  SOURCE")))
	for _, e := range vars {
		val := e.Value
		if e.Source == "unset" {
			val = dim("(unset)")
		}
		fmt.Printf("  %-20s %-30s %s  %s\n", e.Key, e.Name, val, dim(e.Source))
	}
	fmt.Printf("\n%s\n", bold("requests go to:"))
	for _, name := range sortedKeys(routes) {
		r := routes[name].(map[string]string)
		fmt.Printf("  %-16s %s  %s\n", name, r["url"], dim("key "+r["key"]+" via "+r["auth"]))
	}
	fmt.Printf("\n%s\n", dim("`mediagen help config` explains each variable; `mediagen doctor` tests the connection."))
	return nil
}

func runConfigPath() error {
	f, err := config.LoadFile()
	out := map[string]any{"path": f.Path, "exists": f.Exists}
	if err != nil {
		out["error"] = errs.As(err).Message
	}
	if g.json {
		return printJSON(out)
	}
	fmt.Println(f.Path)
	if !f.Exists {
		fmt.Fprintln(os.Stderr, dim("(does not exist yet; `mediagen config init` creates it)"))
	}
	return err
}

func runConfigInit(force bool) error {
	path := config.Path()
	if _, err := os.Stat(path); err == nil && !force {
		return errs.New(errs.Usage, "%s already exists", path).
			Hint("edit it directly, or `mediagen config init --force` to replace it with a fresh template").
			Hint("`mediagen config` shows what it currently sets")
	}
	mode := config.ModeDirect
	if g.mode != "" {
		var c config.Config
		if err := c.SetMode(g.mode); err != nil {
			return err
		}
		mode = c.Mode
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errs.Wrap(errs.IO, err, "could not create the config directory").With("path", filepath.Dir(path))
	}
	if err := os.WriteFile(path, []byte(config.Template(mode)), 0o600); err != nil {
		return errs.Wrap(errs.IO, err, "could not write the config file").With("path", path)
	}
	_ = os.Chmod(path, 0o600) // WriteFile keeps an existing file's mode
	config.ResetFile()
	if g.json {
		return printJSON(map[string]any{"path": path, "created": true, "mode": mode})
	}
	fmt.Printf("%s %s %s\n", green("✓"), "wrote", path)
	fmt.Println(dim("Fill in your keys there, then run `mediagen doctor` to test the connection."))
	return nil
}

func mask(s string) string {
	if len(s) <= 12 {
		return "********"
	}
	return s[:4] + "…" + s[len(s)-4:] + fmt.Sprintf(" (%d chars)", len(s))
}
