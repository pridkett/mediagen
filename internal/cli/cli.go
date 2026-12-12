// Package cli is mediagen's command line. Every generation command is the
// same registry call the MCP server makes, fed from a JSON payload. Every
// command documents itself (`mediagen help CMD`, `CMD --help`, `--json`).
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

// globals are flags accepted anywhere on the command line.
type globals struct {
	json    bool
	help    bool
	mode    string
	version string
}

var g globals

// Main runs the CLI and returns the exit code.
func Main(args []string, version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	g = globals{version: version}
	rest, err := extractGlobals(args)
	if err == nil {
		err = dispatch(ctx, rest)
	}
	if err != nil {
		return reportError(err)
	}
	return 0
}

// extractGlobals pulls --json, --mode, --color/--no-color and -h/--help out
// of the arguments wherever they appear (before a lone "--").
func extractGlobals(args []string) ([]string, error) {
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(rest, args[i:]...), nil
		case a == "--json" || a == "-json":
			g.json = true
		case a == "-h" || a == "--help" || a == "-help":
			g.help = true
		case a == "--no-color" || a == "--no-colour":
			setColor(false)
		case a == "--color" || a == "--colour":
			setColor(true)
		case a == "--mode" || a == "-mode":
			if i+1 >= len(args) {
				return nil, usageErr("--mode needs a value: proxy, direct or auto")
			}
			i++
			g.mode = args[i]
		case strings.HasPrefix(a, "--mode="):
			g.mode = strings.TrimPrefix(a, "--mode=")
		default:
			rest = append(rest, a)
		}
	}
	return rest, nil
}

func usageErr(format string, a ...any) *errs.Error {
	return errs.New(errs.Usage, format, a...).Hint("`mediagen help` lists every command; `mediagen help COMMAND` explains one")
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return showHelp(nil)
	}
	name, rest := args[0], args[1:]
	if c := findCommand(name); c != nil {
		if g.help {
			return showCommandHelp(c)
		}
		return c.Run(ctx, rest)
	}
	if t, ok := tool.Get(name); ok {
		if g.help {
			return showToolHelp(t)
		}
		return runTool(ctx, t, rest)
	}
	e := errs.New(errs.Usage, "unknown command %q", name)
	if sug := tool.Closest(name, allNames()); sug != "" {
		e.Hint("did you mean `mediagen %s`?", sug)
	}
	return e.With("commands", strings.Join(commandNames(), ", ")).
		With("tools", strings.Join(tool.Names(), ", ")).
		Hint("`mediagen help` lists every command and tool; `mediagen help NAME` explains one")
}

func allNames() []string {
	var out []string
	for _, c := range commands {
		out = append(out, c.Name)
	}
	return append(out, tool.Names()...)
}

func newEnv(outDir string) (*tool.Env, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if g.mode != "" {
		if err := cfg.SetMode(g.mode); err != nil {
			return nil, err
		}
		if g.mode != "auto" {
			cfg.ModeReason = "--mode " + g.mode
		}
	}
	if outDir != "" {
		cfg.OutputDir = config.ExpandHome(outDir)
	}
	return &tool.Env{Config: cfg, Upstream: upstream.New(cfg)}, nil
}

// silentExit ends with a code after the command already reported the problem.
type silentExit int

func (s silentExit) Error() string { return fmt.Sprintf("exit %d", int(s)) }

// reportError prints an error (JSON on stdout with --json, otherwise text on
// stderr) and returns its exit code.
func reportError(err error) int {
	var se silentExit
	if errors.As(err, &se) {
		return int(se)
	}
	e := errs.As(err)
	if g.json {
		_ = printJSON(e.JSON())
	} else {
		fmt.Fprint(os.Stderr, e.Render(stderrPainter()))
	}
	return errs.ExitCode(e.Kind)
}

// sortedKeys of a map.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
