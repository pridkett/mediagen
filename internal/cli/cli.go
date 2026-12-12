// Package cli is mediagen's command line. Every generation command is the
// same registry call the MCP server makes, fed from a JSON payload. The
// command table in commands.go drives parsing and help alike.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

// app is one invocation.
type app struct {
	out, err *stream
	stdin    io.Reader
	stdinTTY bool
	json     bool
	version  string
}

// Main runs the CLI and returns the exit code.
func Main(args []string, version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	a := &app{out: newStream(os.Stdout, ""), err: newStream(os.Stderr, ""), stdin: os.Stdin, version: version}
	a.stdinTTY = newStream(os.Stdin, "never").tty
	return a.main(ctx, args)
}

func (a *app) main(ctx context.Context, args []string) int {
	// Known before parsing, so that a parse error is reported in the right form.
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--json" || arg == "-json" {
			a.json = true
		}
	}
	code, err := a.run(ctx, args)
	if err == nil {
		return code
	}
	d := diag.From(err)
	if a.json {
		// stdout always holds exactly one JSON document with --json
		_ = a.out.json(map[string]any{"error": d})
	} else {
		a.printError(d)
	}
	return d.Exit
}

func (a *app) run(ctx context.Context, args []string) (int, error) {
	// flags may come before the command: mediagen --json tools
	var lead []string
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		n := 1
		if f, ok := findFlag(globalFlags, args[0]); ok && f.Arg != "" && !strings.Contains(args[0], "=") {
			n = min(2, len(args))
		}
		if args[0] == "--version" {
			return 0, a.cmdVersion()
		}
		lead, args = append(lead, args[:n]...), args[n:]
	}
	if len(args) == 0 {
		args = []string{"help"}
	}
	name, rest := args[0], append(lead, args[1:]...)

	if name == "run" && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		if _, ok := tool.Get(args[1]); !ok {
			return 0, unknown("tool", args[1], toolNames())
		}
		name, rest = args[1], append(lead, args[2:]...)
	}
	c, ok := findCommand(name)
	if !ok {
		return 0, unknown("command", name, commandNames())
	}
	p, err := parse(c, rest)
	if err != nil {
		return 0, err
	}
	a.json = p.bool("json")
	if mode := p.value("color"); mode != "" {
		a.out.setColor(mode)
		a.err.setColor(mode)
	}
	if p.bool("help") {
		return 0, a.helpCommand(c)
	}
	return c.run(ctx, a, p)
}

func unknown(kind, name string, names []string) *diag.Error {
	e := diag.Usage("unknown_"+kind, fmt.Sprintf("there is no %s called %q", kind, name))
	e.Details = map[string]any{kind + "s": strings.Join(names, ", ")}
	if c := diag.Closest(name, names); c != "" {
		e.Fixes = append(e.Fixes, "Did you mean `mediagen "+c+"`?")
	}
	if strings.Contains(name, " ") || strings.HasPrefix(name, "{") {
		e.Causes = []string{"A prompt or payload was given without a tool name before it."}
		e.Fixes = append(e.Fixes, "Name the tool first, e.g. mediagen image "+shellQuote(name))
	}
	e.Fixes = append(e.Fixes, "List everything: mediagen help")
	e.Help = "mediagen help"
	return e
}

// parsed is a command's parsed arguments.
type parsed struct {
	flags map[string][]string
	args  []string
	tool  *tool.Tool // set for tool commands
}

func (p parsed) bool(name string) bool { return len(p.flags[name]) > 0 }
func (p parsed) value(name string) string {
	if v := p.flags[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func findFlag(flags []flagDoc, arg string) (flagDoc, bool) {
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	for _, f := range flags {
		if f.Name == name || f.Short != "" && f.Short == name {
			return f, true
		}
	}
	return flagDoc{}, false
}

// parse reads flags in any position. Only flags in the command's help exist.
func parse(c *command, args []string) (parsed, error) {
	p := parsed{flags: map[string][]string{}, tool: c.Tool}
	flags := c.allFlags()
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			p.args = append(p.args, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			p.args = append(p.args, arg)
			continue
		}
		f, ok := findFlag(flags, arg)
		if !ok {
			return p, unknownFlag(c, arg, flags)
		}
		_, v, hasValue := strings.Cut(arg, "=")
		if f.Arg == "" {
			if hasValue {
				return p, flagError(c, "--"+f.Name+" takes no value", f)
			}
			p.flags[f.Name] = append(p.flags[f.Name], "true")
			continue
		}
		if !hasValue {
			// a following --flag is never a value; --out=--odd is the way to say so
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return p, flagError(c, "--"+f.Name+" needs a value: "+f.usage(), f)
			}
			i++
			v = args[i]
		}
		if len(f.Values) > 0 && !slices.Contains(f.Values, v) {
			return p, flagError(c, fmt.Sprintf("--%s is %q; it must be one of: %s", f.Name, v, strings.Join(f.Values, ", ")), f)
		}
		p.flags[f.Name] = append(p.flags[f.Name], v)
	}
	if !p.bool("help") && c.MaxArgs >= 0 && len(p.args) > c.MaxArgs {
		e := diag.Usage("too_many_arguments", fmt.Sprintf("`mediagen %s` takes at most %d argument(s), got %d", c.Name, c.MaxArgs, len(p.args)))
		e.Details = map[string]any{"arguments": p.args}
		if c.Tool != nil {
			e.Causes = []string{"A prompt with spaces wasn't quoted, so the shell split it into words."}
			e.Fixes = []string{"Quote it: mediagen " + c.Name + " " + shellQuote(strings.Join(p.args, " "))}
		}
		e.Help = "mediagen help " + c.Name
		return p, e
	}
	return p, nil
}

func flagError(c *command, msg string, f flagDoc) *diag.Error {
	e := diag.Usage("invalid_flag", msg, "--"+f.Name+": "+f.Description)
	e.Help = "mediagen help " + c.Name
	return e
}

func unknownFlag(c *command, arg string, flags []flagDoc) *diag.Error {
	name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	var names []string
	for _, f := range flags {
		names = append(names, f.Name)
	}
	e := diag.Usage("unknown_flag", fmt.Sprintf("`mediagen %s` has no flag %s", c.Name, strings.SplitN(arg, "=", 2)[0]))
	e.Details = map[string]any{"flags": "--" + strings.Join(names, ", --")}
	if c.Tool != nil {
		field := strings.ReplaceAll(name, "-", "_")
		for _, f := range c.Tool.Fields() {
			if f.Name == field {
				if !hasValue {
					value = "VALUE"
				}
				e.Causes = []string{"`" + field + "` is a payload field, not a flag."}
				e.Fixes = append(e.Fixes, "Set it with: --set "+shellQuote(field+"="+value))
			}
		}
	}
	if len(e.Fixes) == 0 {
		if best := diag.Closest(name, names); best != "" {
			e.Fixes = append(e.Fixes, "Did you mean --"+best+"?")
		}
	}
	e.Fixes = append(e.Fixes, "If it is text that starts with a dash, put -- before it.")
	e.Help = "mediagen help " + c.Name
	return e
}

// env loads settings, honouring --mode and --out.
func (a *app) env(p parsed) (*tool.Env, error) {
	cfg, err := config.Load(p.value("mode"))
	if err != nil {
		return nil, err
	}
	if out := p.value("out"); out != "" {
		cfg.OutputDir = config.ExpandHome(out)
	}
	return tool.NewEnv(cfg), nil
}

// printError writes the whole explanation to stderr.
func (a *app) printError(d *diag.Error) {
	s := a.err
	s.para(s.red("error:")+" ", "  ", d.Message)
	s.printf("\n%s\n", s.heading("Details"))
	s.printf("  %s %s\n", s.dim("code:"), d.Code)
	for _, k := range d.DetailKeys() {
		if ps, ok := d.Details[k].([]tool.Problem); ok {
			s.printf("  %s\n", s.dim(k+":"))
			for _, pr := range ps {
				s.para("    "+s.yellow("•")+" ", "      ", pr.String())
			}
			continue
		}
		v := d.Details[k]
		text := fmt.Sprint(v)
		if list, ok := v.([]string); ok {
			text = strings.Join(list, ", ")
		}
		s.para("  "+s.dim(k+":")+" ", "    ", text)
	}
	section := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		s.printf("\n%s\n", s.heading(title))
		for _, it := range items {
			s.para("  "+s.yellow("•")+" ", "    ", it)
		}
	}
	section("Likely causes", d.Causes)
	section("Try next", d.Fixes)
	if d.Help != "" {
		s.printf("\n%s %s\n", s.dim("More:"), s.green(d.Help))
	}
	s.printf("%s\n", s.dim(fmt.Sprintf("Exit code %d. Add --json for this as JSON.", d.Exit)))
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./=:,+@%", r))
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
