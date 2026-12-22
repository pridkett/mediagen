package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// showHelp handles `mediagen help [NAME]` and bare `mediagen`.
func showHelp(args []string) error {
	if len(args) == 0 {
		if g.json {
			return printJSON(manual())
		}
		fmt.Println(overview())
		return nil
	}
	name := args[0]
	if c := findCommand(name); c != nil {
		return showCommandHelp(c)
	}
	if t, ok := tool.Get(name); ok {
		return showToolHelp(t)
	}
	if tp := findTopic(name); tp != nil {
		if g.json {
			return printJSON(map[string]string{"topic": tp.Name, "summary": tp.Summary, "text": tp.Text})
		}
		fmt.Println(styleText(tp.Text))
		return nil
	}
	e := usageErr("no command, tool or topic called %q", name).
		With("commands", strings.Join(commandNames(), ", ")).
		With("tools", strings.Join(tool.Names(), ", ")).
		With("topics", strings.Join(topicNames(), ", "))
	var cands []string
	cands = append(cands, commandNames()...)
	cands = append(cands, tool.Names()...)
	cands = append(cands, topicNames()...)
	if s := tool.Closest(name, cands); s != "" {
		e.Hint("did you mean `mediagen help %s`?", s)
	}
	return e
}

func commandNames() []string {
	var out []string
	for _, c := range commands {
		out = append(out, c.Name)
	}
	return out
}

func overview() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("%s %s\n", bold("mediagen"), dim(g.version))
	w("%s\n\n", wrap("Generate images, music, sound effects and speech from the shell or from an AI agent over MCP. "+
		"By default it calls OpenAI and Google (images) and ElevenLabs (audio) directly with your own keys; proxy mode sends everything "+
		"through a simple-llm-proxy with one app key instead. Settings live in ~/.config/mediagen/config.toml or environment variables. Every tool documents its arguments as JSON Schema, and the CLI and the MCP server run the same code.", 78, ""))
	w("%s\n", bold("USAGE"))
	w("  mediagen %s [PAYLOAD] [flags]      run a generation tool\n", cyan("TOOL"))
	w("  mediagen %s [args] [flags]      run a built-in command\n", cyan("COMMAND"))
	w("  mediagen help %s    full documentation for any of them\n\n", cyan("COMMAND|TOOL|TOPIC"))

	w("%s\n", bold("TOOLS"))
	for _, t := range tool.All() {
		names := t.Name
		if len(t.Aliases) > 0 {
			names += " (" + strings.Join(t.Aliases, ", ") + ")"
		}
		w("  %s%s %s\n", cyan(names), strings.Repeat(" ", max(1, 34-len(names))), t.Title)
	}
	w("\n%s\n", bold("COMMANDS"))
	for _, c := range commands {
		w("  %s%s %s\n", cyan(c.Name), strings.Repeat(" ", max(1, 12-len(c.Name))), c.Summary)
	}
	w("\n%s\n", bold("TOPICS")+dim("  (mediagen help TOPIC)"))
	for _, tp := range topics {
		w("  %s%s %s\n", cyan(tp.Name), strings.Repeat(" ", max(1, 12-len(tp.Name))), tp.Summary)
	}
	w("\n%s\n", bold("RUN FLAGS")+dim("  (for any TOOL)"))
	for _, f := range runFlags {
		w("%s\n", flagLine(f))
	}
	w("\n%s\n", bold("GLOBAL FLAGS")+dim("  (anywhere on the line)"))
	for _, f := range globalFlags {
		w("%s\n", flagLine(f))
	}
	w("\n%s\n", bold("QUICK START"))
	w("%s\n", styleText(`  $ mediagen config init                # writes ~/.config/mediagen/config.toml; add your keys
  $ mediagen doctor                     # check settings, connection and models
  $ mediagen sfx "retro 8-bit coin pickup" --set duration_seconds=0.6
  $ mediagen image "pixel-art tavern sign" --set quality=low --json
  $ mediagen help image                 # every field, allowed values, defaults`))
	w("\n%s\n", dim("Agents: `mediagen help --json` returns this whole manual as JSON; `mediagen schema` returns every tool's schema."))
	return b.String()
}

func flagLine(f flagDoc) string {
	name := f.Name
	if f.Arg != "" {
		name += " " + f.Arg
	}
	pad := 22
	if len(name) >= pad {
		return "  " + cyan(name) + "\n  " + strings.Repeat(" ", pad+1) + wrap(f.Desc, 54, "  "+strings.Repeat(" ", pad+1))
	}
	return "  " + cyan(name) + strings.Repeat(" ", pad+1-len(name)) + wrap(f.Desc, 54, "  "+strings.Repeat(" ", pad+1))
}

func showCommandHelp(c *command) error {
	if g.json {
		return printJSON(map[string]any{"command": c, "global_flags": globalFlags})
	}
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("%s %s\n\n", bold("mediagen "+c.Name), dim("— "+c.Summary))
	w("%s\n  %s\n\n", bold("USAGE"), cyan(c.Usage))
	if c.Details != "" {
		w("%s\n  %s\n\n", bold("DESCRIPTION"), wrap(c.Details, 76, "  "))
	}
	if len(c.Flags) > 0 {
		w("%s\n", bold("FLAGS"))
		for _, f := range c.Flags {
			w("%s\n", flagLine(f))
		}
		w("\n")
	}
	w("%s\n", bold("GLOBAL FLAGS"))
	for _, f := range globalFlags {
		w("%s\n", flagLine(f))
	}
	if len(c.Examples) > 0 {
		w("\n%s\n", bold("EXAMPLES"))
		for _, ex := range c.Examples {
			w("  %s %s\n", dim("$"), cyan(ex))
		}
	}
	if len(c.SeeAlso) > 0 {
		var refs []string
		for _, s := range c.SeeAlso {
			refs = append(refs, "mediagen "+s)
		}
		w("\n%s\n  %s\n", bold("SEE ALSO"), strings.Join(refs, " · "))
	}
	fmt.Print(b.String())
	return nil
}

// --- tool help -------------------------------------------------------------

type fieldDoc struct {
	Name        string     `json:"name"`
	Required    bool       `json:"required"`
	Constraints string     `json:"accepts"`
	Description string     `json:"description"`
	Fields      []fieldDoc `json:"fields,omitempty"`
}

// fieldsOf documents a schema's properties in their file order. raw is the
// same schema as written (for key order); order overrides it when given.
func fieldsOf(schema map[string]any, raw json.RawMessage, order []string) []fieldDoc {
	props, _ := schema["properties"].(map[string]any)
	req := map[string]bool{}
	if r, ok := schema["required"].([]any); ok {
		for _, x := range r {
			req[x.(string)] = true
		}
	}
	rawProps := rawField(raw, "properties")
	if order == nil {
		order = tool.ObjectKeys(rawProps)
	}
	var out []fieldDoc
	seen := map[string]bool{}
	for _, name := range append(order, sortedKeys(props)...) {
		if seen[name] {
			continue
		}
		seen[name] = true
		sub, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		subRaw := rawField(rawProps, name)
		fd := fieldDoc{Name: name, Required: req[name], Constraints: tool.Constraints(sub)}
		fd.Description, _ = sub["description"].(string)
		nested, nestedRaw := sub, subRaw
		if items, ok := sub["items"].(map[string]any); ok && sub["type"] == "array" {
			nested, nestedRaw = items, rawField(subRaw, "items")
			if d, ok := items["description"].(string); ok {
				if fd.Description == "" {
					fd.Description = "Each item: " + d
				} else {
					fd.Description += " Each item: " + d
				}
			}
		}
		if _, ok := nested["properties"].(map[string]any); ok {
			fd.Fields = fieldsOf(nested, nestedRaw, nil)
		}
		out = append(out, fd)
	}
	return out
}

// rawField returns obj[key] from a raw JSON object, or nil.
func rawField(raw json.RawMessage, key string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m[key]
}

func toolDoc(t *tool.Tool) map[string]any {
	schema := t.InputSchema(nil)
	var examples []map[string]string
	for _, ex := range t.Examples {
		examples = append(examples, map[string]string{"title": ex.Title, "arguments": ex.Args, "cli": exampleCLI(t, ex)})
	}
	doc := map[string]any{
		"name":        t.Name,
		"title":       t.Title,
		"aliases":     t.Aliases,
		"description": t.Description,
		"usage":       "mediagen " + t.Name + " [PAYLOAD] [-p JSON] [--set K=V]... [--model M] [--out DIR] [--dry-run] [--json]",
		"mcp":         "call tool \"" + t.Name + "\" with a JSON object of the fields",
		"fields":      fieldsOf(schema, t.Schema, t.PropertyOrder()),
		"output":      t.Output,
		"examples":    examples,
		"inputSchema": schema,
	}
	if t.Provider != "" {
		doc["provider"] = t.Provider
		doc["endpoint"] = t.Endpoint
	}
	if t.Model != nil {
		doc["model"] = map[string]any{
			"env":            t.Model.Env,
			"proxy":          "a simple-llm-proxy alias; default: $" + t.Model.Env + ", else the first alias on the key that suits this tool. " + t.Model.Hint,
			"direct_default": t.Model.DirectDefault,
			"direct_choices": t.Model.DirectChoices,
		}
	}
	return doc
}

func exampleCLI(t *tool.Tool, ex tool.Example) string {
	name := t.Name
	if len(t.Aliases) > 0 {
		name = t.Aliases[0]
	}
	return "mediagen " + name + " '" + strings.ReplaceAll(ex.Args, "'", `'\''`) + "'"
}

func showToolHelp(t *tool.Tool) error {
	if g.json {
		return printJSON(toolDoc(t))
	}
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("%s %s\n", bold(t.Name), dim("— "+t.Title))
	var facts []string
	if len(t.Aliases) > 0 {
		facts = append(facts, "aliases: "+strings.Join(t.Aliases, ", "))
	}
	if t.Provider != "" {
		facts = append(facts, "provider: "+string(t.Provider), t.Endpoint)
	}
	if len(facts) > 0 {
		w("%s\n", dim(strings.Join(facts, " · ")))
	}
	w("\n  %s\n\n", wrap(t.Description, 76, "  "))
	w("%s\n", bold("USAGE"))
	name := t.Name
	if len(t.Aliases) > 0 {
		name = t.Aliases[0]
	}
	w("  %s\n", cyan("mediagen "+name+" [PAYLOAD] [-p JSON] [--set K=V]... [--model M] [--out DIR] [--dry-run] [--json]"))
	w("  %s\n\n", dim("MCP: call tool \""+t.Name+"\" with a JSON object of the fields below. PAYLOAD/flags: `mediagen help payloads`."))

	w("%s %s\n", bold("FIELDS"), dim("(* required; defaults are the API's own and are only sent if you set them)"))
	writeFields(&b, fieldsOf(t.InputSchema(nil), t.Schema, t.PropertyOrder()), "  ")

	if t.Model != nil {
		w("\n%s\n", bold("MODEL"))
		if t.Model.DirectDefault != "" {
			w("  %s %s\n", dim("direct:"), wrap("the provider's model id; default "+t.Model.DirectDefault+". Known: "+strings.Join(t.Model.DirectChoices, ", ")+".", 68, "          "))
		}
		w("  %s %s\n", dim("proxy: "), wrap("a simple-llm-proxy alias. If \"model\" is not given: $"+t.Model.Env+", else the first alias on your key that suits this tool. "+t.Model.Hint+" `mediagen models` shows them and the default.", 68, "          "))
	}
	if t.Output != "" {
		w("\n%s\n  %s\n", bold("OUTPUT"), wrap(t.Output+" Files go to $MEDIAGEN_OUTPUT_DIR (or --out); see `mediagen help output`.", 76, "  "))
	}
	if len(t.Examples) > 0 {
		w("\n%s\n", bold("EXAMPLES"))
		for _, ex := range t.Examples {
			w("  %s\n  %s %s\n", dim("# "+ex.Title), dim("$"), cyan(exampleCLI(t, ex)))
		}
	}
	w("\n%s\n  %s\n", bold("SEE ALSO"), "mediagen schema "+t.Name+" · mediagen help payloads · mediagen help output · mediagen doctor")
	fmt.Print(styleText(b.String()))
	return nil
}

func writeFields(b *strings.Builder, fields []fieldDoc, indent string) {
	for _, f := range fields {
		name := f.Name
		if f.Required {
			name += "*"
		}
		label := indent + name
		const col = 24
		gap := col - len(label)
		if gap < 2 {
			fmt.Fprintf(b, "%s\n%s", indent+bold(name), strings.Repeat(" ", col))
		} else {
			fmt.Fprintf(b, "%s%s", indent+bold(name), strings.Repeat(" ", gap))
		}
		pad := strings.Repeat(" ", col)
		if f.Constraints != "" {
			fmt.Fprintf(b, "%s\n%s", magenta(wrap(f.Constraints, 54, pad)), pad)
		}
		fmt.Fprintf(b, "%s\n", wrap(f.Description, 54, pad))
		if len(f.Fields) > 0 {
			writeFields(b, f.Fields, indent+"  ")
		}
	}
}

// manual is the whole manual as data, for agents.
func manual() map[string]any {
	var tools []any
	for _, t := range tool.All() {
		tools = append(tools, toolDoc(t))
	}
	var tps []map[string]string
	for _, tp := range topics {
		tps = append(tps, map[string]string{"name": tp.Name, "summary": tp.Summary, "text": tp.Text})
	}
	var env []map[string]any
	for _, v := range config.Vars {
		env = append(env, map[string]any{"name": v.Name, "description": v.Description, "default": v.Default, "secret": v.Secret})
	}
	var codes []map[string]any
	for _, c := range errs.ExitCodes {
		codes = append(codes, map[string]any{"code": c.Code, "kind": c.Kind, "meaning": c.Desc})
	}
	return map[string]any{
		"name":         "mediagen",
		"version":      g.version,
		"summary":      "Generate images, music, sound effects and speech with OpenAI, Google and ElevenLabs (directly, or through a simple-llm-proxy), from the CLI or over MCP.",
		"usage":        []string{"mediagen TOOL [PAYLOAD] [flags]", "mediagen COMMAND [args] [flags]", "mediagen help [COMMAND|TOOL|TOPIC] [--json]"},
		"commands":     commands,
		"tools":        tools,
		"run_flags":    runFlags,
		"global_flags": globalFlags,
		"topics":       tps,
		"environment":  env,
		"exit_codes":   codes,
	}
}
