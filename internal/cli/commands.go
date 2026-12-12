package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/pridkett/mediagen/internal/tool"
)

// flagDoc is a flag: the parser accepts exactly what is documented here.
type flagDoc struct {
	Name        string   `json:"name"`
	Short       string   `json:"short,omitempty"`
	Arg         string   `json:"argument,omitempty"` // placeholder; empty for switches
	Values      []string `json:"values,omitempty"`
	Repeatable  bool     `json:"repeatable,omitempty"`
	Description string   `json:"description"`
}

func (f flagDoc) usage() string {
	s := "--" + f.Name
	if f.Short != "" {
		s = "-" + f.Short + ", " + s
	}
	if f.Arg != "" {
		s += " " + f.Arg
	}
	return s
}

type argDoc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type exampleDoc struct {
	Command string `json:"command"`
	Note    string `json:"note"`
}

// command is one CLI command and its documentation.
type command struct {
	Name        string       `json:"name"`
	Aliases     []string     `json:"aliases,omitempty"`
	Summary     string       `json:"summary"`
	Description string       `json:"description"`
	Usage       []string     `json:"usage"`
	Args        []argDoc     `json:"arguments,omitempty"`
	Flags       []flagDoc    `json:"flags,omitempty"`
	Output      string       `json:"output"`
	Network     string       `json:"network"` // what it contacts and what that costs
	Examples    []exampleDoc `json:"examples"`
	SeeAlso     []string     `json:"see_also,omitempty"`
	MaxArgs     int          `json:"-"`
	Tool        *tool.Tool   `json:"-"`

	run func(ctx context.Context, a *app, p parsed) (int, error)
}

func (c *command) allFlags() []flagDoc { return append(slices.Clone(c.Flags), globalFlags...) }

var globalFlags = []flagDoc{
	{Name: "json", Description: "Print exactly one JSON document on stdout, errors included ({\"error\": {...}}). Compact when piped; indented and coloured on a terminal"},
	{Name: "color", Arg: "WHEN", Values: []string{"auto", "always", "never"}, Description: "Colour: auto (default: only on a terminal, and not when NO_COLOR is set), always, or never"},
	{Name: "help", Short: "h", Description: "Show help for the command"},
}

var modeFlag = flagDoc{Name: "mode", Arg: "MODE", Values: []string{"proxy", "direct"},
	Description: "Where requests go: proxy (simple-llm-proxy, the default) or direct (OpenAI and ElevenLabs with your own keys). Overrides $MEDIAGEN_MODE"}

var runFlags = []flagDoc{
	{Name: "payload", Short: "p", Arg: "JSON", Description: "Inline JSON object, merged over PAYLOAD"},
	{Name: "set", Arg: "FIELD=VALUE", Repeatable: true, Description: "Set one field, over everything else. VALUE is read as JSON when it can be (n=2, loop=true), otherwise as text. Dots nest: voice_settings.speed=1.1"},
	{Name: "out", Arg: "DIR", Description: "Output directory for this run. Overrides $MEDIAGEN_OUTPUT_DIR"},
	{Name: "dry-run", Description: "Check the payload and print it as JSON. Sends nothing, needs no key and costs nothing"},
	modeFlag,
}

const free = "Contacts nothing. Free."

// builtins are the commands that aren't generated from tools. It is a
// function because the commands' code refers back to the table.
func builtins() []*command {
	return []*command{
		{
			Name: "help", Summary: "Explain mediagen, a command or a topic", MaxArgs: 1, run: runHelp,
			Description: "With no argument, shows the overview. With a command or tool name, shows its full help, the same as `mediagen NAME --help`. With a topic name, shows that guide. `help all` prints everything at once, which suits an agent that wants the whole manual in one read.",
			Usage:       []string{"mediagen help [COMMAND | TOPIC | all] [--json]"},
			Args:        []argDoc{{"COMMAND | TOPIC", "A command, a tool or its alias, or a topic: " + strings.Join(topicNames(), ", ")}},
			Output:      "Text. With --json, the same content as data: commands, flags, every payload field with its type, limits and default, and examples.",
			Network:     free,
			Examples: []exampleDoc{
				{"mediagen help image", "every field image_generate takes"},
				{"mediagen help connections", "set up and test the proxy, or direct access"},
				{"mediagen help all --json", "the whole manual as one JSON document"},
			},
		},
		{
			Name: "doctor", Aliases: []string{"check_connection", "check", "test"}, Summary: "Test settings, connection and key, step by step (free)", run: runDoctor,
			Description: "Runs the checks in order and stops a chain at its first failure: the server is reachable (without a key), the key resolves and is accepted, each tool has a model, and the output directory is writable. It generates nothing. Each failure comes with its likely causes and what to try. In direct mode it tests OpenAI and ElevenLabs separately, and a provider without a key is only a warning.",
			Usage:       []string{"mediagen doctor [--mode proxy|direct] [--out DIR] [--json]"},
			Flags:       []flagDoc{modeFlag, runFlags[2]},
			Output:      "One line per check: ok, warn, fail or skip. With --json: {ok, mode, checks: [{name, status, detail, error?}], next_steps}. Exit code 0 when nothing failed, otherwise the first failure's code (see `mediagen help errors`).",
			Network:     "GET /health and GET /v1/models on the proxy; in direct mode GET /v1/models on each provider. Free.",
			Examples: []exampleDoc{
				{"mediagen doctor", "test the normal setup, through the proxy"},
				{"mediagen doctor --mode direct", "test your own provider keys"},
				{"mediagen doctor --json", "for scripts: check .ok or the exit code"},
			},
			SeeAlso: []string{"connections", "errors", "config"},
		},
		{
			Name: "config", Summary: "Show every setting, its value and where it came from", run: runConfig,
			Description: "Lists every environment variable mediagen reads, with the value in effect and its source. Keys are masked; 1Password references are shown but not resolved, so this never prompts.",
			Usage:       []string{"mediagen config [--json]"},
			Output:      "One setting per line. With --json: [{name, value, source, description, default, also_reads, mode}], where source is the variable that supplied the value, \"default\" or \"unset\".",
			Network:     free,
			Examples:    []exampleDoc{{"mediagen config", "see which key and URL are in use"}},
			SeeAlso:     []string{"environment", "doctor"},
		},
		{
			Name: "tools", Summary: "List the generation tools", run: runTools,
			Description: "Lists every tool with its aliases and what it is good for. Each one is both a command here and an MCP tool.",
			Usage:       []string{"mediagen tools [--json]"},
			Output:      "Name, aliases and description per tool. With --json: [{name, aliases, title, description}].",
			Network:     free,
			Examples:    []exampleDoc{{"mediagen tools", "see what can be generated"}},
			SeeAlso:     []string{"schema", "models"},
		},
		{
			Name: "schema", Summary: "Print a tool's JSON Schema", MaxArgs: 1, run: runSchema,
			Description: "Prints the JSON Schema (draft 2020-12) that payloads are checked against, exactly as MCP clients receive it: every field with its description, type, enum, limits and default, plus example payloads. `mediagen help TOOL` shows the same information for reading.",
			Usage:       []string{"mediagen schema [TOOL] [--live] [--mode proxy|direct]"},
			Args:        []argDoc{{"TOOL", "A tool name or alias. Without it, prints all of them, keyed by tool name"}},
			Flags:       []flagDoc{{Name: "live", Description: "Ask the server which models this key may use and name them in the model field. Needs a key"}, modeFlag},
			Output:      "Always JSON.",
			Network:     "Nothing, or GET /v1/models with --live. Free.",
			Examples: []exampleDoc{
				{"mediagen schema image", "the schema for image_generate"},
				{"mediagen schema music --live", "including the music models this key may use"},
			},
			SeeAlso: []string{"tools", "payloads"},
		},
		{
			Name: "mcp", Summary: "Serve every tool to an agent over MCP (stdio)", run: runMCP,
			Description: "Speaks the Model Context Protocol on stdin and stdout. An MCP client such as Claude Code starts it; you don't normally run it by hand. Settings come from the environment the client gives it.",
			Usage:       []string{"mediagen mcp [--mode proxy|direct] [--out DIR]"},
			Flags:       []flagDoc{modeFlag, runFlags[2]},
			Output:      "JSON-RPC messages on stdout, one per line; diagnostics on stderr.",
			Network:     "GET /v1/models at startup when a key is set, then whatever the tools are asked to do.",
			Examples: []exampleDoc{
				{"claude mcp add mediagen -e MEDIAGEN_PROXY_KEY=op://vault/item/field -- mediagen mcp", "add it to Claude Code"},
			},
			SeeAlso: []string{"mcp-setup", "doctor"},
		},
		{
			Name: "run", Summary: "Run a tool by name", MaxArgs: 0, run: runRun,
			Description: "`mediagen run TOOL ...` is the same as `mediagen TOOL ...`. Use it in scripts, where it can't collide with a built-in command.",
			Usage:       []string{"mediagen run TOOL [PAYLOAD] [flags]"},
			Args:        []argDoc{{"TOOL", strings.Join(toolNames(), ", ")}, {"PAYLOAD", "See `mediagen help payloads`"}},
			Output:      "The same as the tool's own command.",
			Network:     "The same as the tool's own command.",
			Examples:    []exampleDoc{{`mediagen run sound_effect '{"text":"coin pickup","duration_seconds":0.5}'`, "the same as `mediagen sfx ...`"}},
			SeeAlso:     []string{"tools", "payloads"},
		},
		{
			Name: "version", Summary: "Print the version", run: func(_ context.Context, a *app, _ parsed) (int, error) { return 0, a.cmdVersion() },
			Description: "Prints the version of this build.",
			Usage:       []string{"mediagen version [--json]"},
			Output:      "\"mediagen VERSION\". With --json: {name, version}.",
			Network:     free,
			Examples:    []exampleDoc{{"mediagen version", "for bug reports"}},
		},
	}
}

// commands is the whole table: built-ins, then one command per tool.
func commands() []*command {
	out := builtins()
	for _, t := range tool.All() {
		if t.Name == "check_connection" { // `doctor` presents it better
			continue
		}
		out = append(out, toolCommand(t))
	}
	return out
}

// toolCommand documents a tool as a command, from its schema and examples.
func toolCommand(t *tool.Tool) *command {
	c := &command{Name: t.Command(), Summary: t.Title, Description: t.Description, MaxArgs: 1, Tool: t, run: runTool}
	for _, n := range append([]string{t.Name}, t.Aliases...) {
		if n != c.Name {
			c.Aliases = append(c.Aliases, n)
		}
	}
	if t.ReadOnly {
		c.MaxArgs = 0
		c.Flags = []flagDoc{modeFlag}
		c.Usage = []string{"mediagen " + c.Name + " [--mode proxy|direct] [--json]"}
		c.Output = "A readable list. With --json: {data: {...}, notes}."
		c.Network = "GET /v1/models. Free."
		c.Examples = []exampleDoc{{"mediagen " + c.Name, strings.ToLower(t.Title)}, {"mediagen " + c.Name + " --json", "the same as JSON"}}
		c.SeeAlso = []string{"doctor", "schema"}
		return c
	}
	c.Flags = runFlags
	c.Usage = []string{"mediagen " + c.Name + " [PAYLOAD] [flags]"}
	main := mainField(t)
	c.Args = []argDoc{{"PAYLOAD", fmt.Sprintf("One of: inline JSON; a path to a JSON file; - for JSON on stdin; or plain text, which becomes the %s field. Optional when -p or --set gives everything", main)}}
	c.Output = "The saved files with their sidecars, then metadata such as the model and usage. With --json: {files: [{path, mime_type, bytes, sidecar}], meta, notes}. See `mediagen help output`."
	c.Network = "Sends one generation request, which costs money on the account behind the key. --dry-run sends nothing."
	for _, e := range t.Examples {
		c.Examples = append(c.Examples, exampleDoc{"mediagen " + c.Name + " " + shellQuote(e.Payload), e.Note})
	}
	if len(t.Examples) > 0 {
		c.Examples = append(c.Examples,
			exampleDoc{"mediagen " + c.Name + " payload.json --set output_name=take-2 --json", "a payload from a file, one field changed, result as JSON"},
			exampleDoc{"mediagen " + c.Name + " " + shellQuote(t.Examples[0].Payload) + " --dry-run", "check a payload for free"})
	}
	c.SeeAlso = []string{"payloads", "output", "models", "schema"}
	return c
}

func findCommand(name string) (*command, bool) {
	same := func(a, b string) bool { return strings.ReplaceAll(a, "-", "_") == strings.ReplaceAll(b, "-", "_") }
	for _, c := range commands() {
		if same(c.Name, name) || slices.ContainsFunc(c.Aliases, func(al string) bool { return same(al, name) }) {
			return c, true
		}
	}
	return nil, false
}

func commandNames() []string {
	var out []string
	for _, c := range commands() {
		out = append(append(out, c.Name), c.Aliases...)
	}
	return out
}

func toolNames() []string {
	var out []string
	for _, t := range tool.All() {
		out = append(append(out, t.Name), t.Aliases...)
	}
	return out
}
