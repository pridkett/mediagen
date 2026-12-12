package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

func runHelp(_ context.Context, a *app, p parsed) (int, error) {
	if len(p.args) == 0 {
		return 0, a.helpOverview()
	}
	name := p.args[0]
	if name == "all" {
		return 0, a.helpAll()
	}
	if c, ok := findCommand(name); ok {
		return 0, a.helpCommand(c)
	}
	for _, t := range topics() {
		if t.Name == name {
			if a.json {
				return 0, a.out.json(t)
			}
			a.printTopic(t)
			return 0, nil
		}
	}
	e := unknown("command", name, append(commandNames(), topicNames()...))
	e.Code, e.Message = "unknown_help_topic", fmt.Sprintf("there is no command or help topic called %q", name)
	e.Details["topics"] = strings.Join(topicNames(), ", ")
	if c := diag.Closest(name, append(commandNames(), topicNames()...)); c != "" {
		e.Fixes[0] = "Did you mean `mediagen help " + c + "`?"
	}
	return 0, e
}

// commandHelp is a command's help as data.
type commandHelp struct {
	*command
	ToolName    string       `json:"tool,omitempty"`
	Payload     []tool.Field `json:"payload_fields,omitempty"`
	GlobalFlags []flagDoc    `json:"global_flags"`
}

func helpData(c *command) commandHelp {
	h := commandHelp{command: c, GlobalFlags: globalFlags}
	if c.Tool != nil {
		h.ToolName, h.Payload = c.Tool.Name, c.Tool.Fields()
	}
	return h
}

type varHelp struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Default     string   `json:"default,omitempty"`
	AlsoReads   []string `json:"also_reads,omitempty"`
	Mode        string   `json:"mode,omitempty"`
}

func envHelp() []varHelp {
	var out []varHelp
	for _, v := range config.Vars {
		out = append(out, varHelp{v.Name, v.Description, v.Default, config.Fallbacks(v.Name), v.Mode})
	}
	return out
}

func (a *app) helpOverview() error {
	if a.json {
		type brief struct {
			Name    string   `json:"name"`
			Aliases []string `json:"aliases,omitempty"`
			Summary string   `json:"summary"`
			Help    string   `json:"help"`
		}
		var cs, ts []brief
		for _, c := range commands() {
			cs = append(cs, brief{c.Name, c.Aliases, c.Summary, "mediagen help " + c.Name + " --json"})
		}
		for _, t := range topics() {
			ts = append(ts, brief{t.Name, nil, t.Summary, "mediagen help " + t.Name + " --json"})
		}
		return a.out.json(map[string]any{"name": "mediagen", "version": a.version, "summary": tagline,
			"commands": cs, "topics": ts, "global_flags": globalFlags, "environment": envHelp(), "everything": "mediagen help all --json"})
	}
	s := a.out
	s.para(s.bold("mediagen")+"  ", "  ", tagline)
	s.printf("\n%s\n", s.heading("Start here"))
	for _, e := range []exampleDoc{
		{"mediagen doctor", "test the setup, free"},
		{"mediagen help quickstart", "from nothing to a first file"},
		{"mediagen help image", "everything one command takes"},
		{"mediagen help all", "the whole manual at once"},
	} {
		s.printf("  %s %s\n", s.green(fmt.Sprintf("%-28s", e.Command)), s.dim(e.Note))
	}
	list := func(title string, want func(*command) bool) {
		s.printf("\n%s\n", s.heading(title))
		for _, c := range commands() {
			if !want(c) {
				continue
			}
			also := ""
			if len(c.Aliases) > 0 {
				also = s.dim("  (" + strings.Join(c.Aliases, ", ") + ")")
			}
			s.printf("  %s %s%s\n", s.bold(fmt.Sprintf("%-10s", c.Name)), c.Summary, also)
		}
	}
	list("Generate", func(c *command) bool { return c.Tool != nil && !c.Tool.ReadOnly })
	list("Set up and inspect", func(c *command) bool { return c.Tool == nil || c.Tool.ReadOnly })
	s.printf("\n%s\n", s.heading("Topics (mediagen help TOPIC)"))
	for _, t := range topics() {
		s.printf("  %s %s\n", s.bold(fmt.Sprintf("%-12s", t.Name)), t.Summary)
	}
	s.printf("\n%s\n", s.heading("Flags every command takes"))
	a.printFlags(globalFlags)
	s.printf("\n%s\n", s.heading("Examples"))
	for _, e := range []string{
		`mediagen image "pixel-art tavern sign, 16 colours" --set size=1536x1024`,
		`mediagen sfx '{"text":"coin pickup, retro 8-bit","duration_seconds":0.6}'`,
		`mediagen music payload.json --out ~/realms/audio --json`,
	} {
		s.printf("  %s\n", s.green(e))
	}
	return nil
}

func (a *app) helpAll() error {
	if a.json {
		var cs []commandHelp
		for _, c := range commands() {
			cs = append(cs, helpData(c))
		}
		return a.out.json(map[string]any{"name": "mediagen", "version": a.version, "summary": tagline,
			"commands": cs, "topics": topics(), "environment": envHelp()})
	}
	if err := a.helpOverview(); err != nil {
		return err
	}
	rule := func() { a.out.printf("\n%s\n\n", a.out.dim(strings.Repeat("─", min(a.out.width, 80)))) }
	for _, t := range topics() {
		rule()
		a.printTopic(t)
	}
	for _, c := range commands() {
		rule()
		if err := a.helpCommand(c); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) helpCommand(c *command) error {
	if a.json {
		return a.out.json(helpData(c))
	}
	s := a.out
	s.printf("%s  %s\n", s.bold("mediagen "+c.Name), c.Summary)
	if len(c.Aliases) > 0 {
		s.printf("%s\n", s.dim("also: "+strings.Join(c.Aliases, ", ")))
	}
	s.printf("\n")
	s.para("", "", c.Description)
	s.printf("\n%s\n", s.heading("Usage"))
	for _, u := range c.Usage {
		s.printf("  %s\n", s.green(u))
	}
	if len(c.Args) > 0 {
		s.printf("\n%s\n", s.heading("Arguments"))
		for _, d := range c.Args {
			s.printf("  %s\n", s.bold(d.Name))
			s.para("      ", "      ", d.Description)
		}
	}
	s.printf("\n%s\n", s.heading("Flags"))
	a.printFlags(c.allFlags())
	if c.Tool != nil && !c.Tool.ReadOnly {
		s.printf("\n%s\n", s.heading("Payload fields"))
		s.para("  ", "  ", "Put these in the JSON payload, or set them with `--set FIELD=VALUE`. Defaults are the API's own; a field you leave out is not sent.")
		for _, f := range c.Tool.Fields() {
			a.printField(f)
		}
	}
	s.printf("\n%s\n", s.heading("Output"))
	s.para("  ", "  ", c.Output)
	s.printf("\n%s\n", s.heading("Network and cost"))
	s.para("  ", "  ", c.Network)
	s.printf("\n%s\n", s.heading("Examples"))
	for _, e := range c.Examples {
		s.printf("  %s\n  %s\n", s.dim("# "+e.Note), s.green(e.Command))
	}
	if len(c.SeeAlso) > 0 {
		s.printf("\n%s\n", s.heading("See also"))
		for _, n := range c.SeeAlso {
			s.printf("  %s\n", s.green("mediagen help "+n))
		}
	}
	return nil
}

func (a *app) printFlags(flags []flagDoc) {
	s := a.out
	for _, f := range flags {
		rep := ""
		if f.Repeatable {
			rep = s.dim("  (repeatable)")
		}
		s.printf("  %s%s\n", s.yellow(f.usage()), rep)
		s.para("      ", "      ", f.Description)
	}
}

func (a *app) printField(f tool.Field) {
	s := a.out
	pad := strings.Repeat("  ", f.Nested+1)
	req := ""
	if f.Required {
		req = "  " + s.red("required")
	}
	s.printf("%s%s  %s%s\n", pad, s.yellow(f.Name), s.dim(f.Type), req)
	in := pad + "    "
	s.para(in, in, f.Description)
	if l := f.Limits(); l != "" {
		s.para(in+s.dim("accepts: "), in, l)
	}
	if f.Default != nil {
		b, _ := json.Marshal(f.Default)
		s.printf("%s%s%s\n", in, s.dim("default: "), b)
	}
}

// printTopic renders a guide: "# " headings, four-space command lines
// (with optional # comments), and paragraphs.
func (a *app) printTopic(t topic) {
	s := a.out
	s.printf("%s  %s\n", s.bold(t.Name), t.Summary)
	for _, line := range strings.Split(strings.Trim(t.Text, "\n"), "\n") {
		switch {
		case line == "":
			s.printf("\n")
		case strings.HasPrefix(line, "# "):
			s.printf("%s\n", s.heading(line[2:]))
		case strings.HasPrefix(line, "    "):
			code, comment, found := strings.Cut(line, "  # ")
			switch {
			case strings.HasPrefix(line, "    # "):
				s.printf("%s\n", s.dim(line))
			case found:
				s.printf("%s  %s\n", s.green(code), s.dim("# "+comment))
			default:
				s.printf("%s\n", s.green(line))
			}
		case strings.HasPrefix(line, "- "):
			s.para("  "+s.yellow("•")+" ", "    ", line[2:])
		default:
			s.para("", "", line)
		}
	}
}
