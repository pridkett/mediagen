# Adding a provider

A provider is a Go package under `internal/providers/` that registers tools in
`init()`, plus one import line in `internal/providers/all/all.go`. The MCP
server, the CLI commands, `mediagen schema` and `mediagen tools` all read the
same registry, so nothing else changes.

```go
package myprovider

//go:embed schemas/my_tool.json
var schema []byte

func init() {
	tool.Register(&tool.Tool{
		Name:        "my_tool",              // MCP name, snake_case
		Title:       "Do the thing",
		Description: "What it does and how to get good results.",
		Aliases:     []string{"thing"},      // extra CLI names
		Schema:      schema,                 // JSON Schema 2020-12, type object
		Model:       &tool.ModelSpec{...},   // optional: adds a "model" field, with the provider and default for direct mode
		Examples:    []tool.Example{...},    // working payloads, for the help and the MCP schema
		Check:       check,                  // optional: rules a schema can't express, run before sending
		WritesFiles: true,                   // adds output_name / output_subdir
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			// args are validated against the schema.
			// env.API(config.OpenAI) posts to the proxy, or to the provider in
			// direct mode; env.Save writes a file, a
			// JSON sidecar and (for images) a preview.
		},
	})
}
```

Rules that keep the tools self-documenting:

- Every property, nested ones too, gets a `description`; a test checks this. Use `enum`, `minimum`/`maximum` and
  `default` wherever the upstream API has them. `default` documents the
  upstream default; mediagen does not fill it in, so only what the caller set
  is sent.
- Keep the schema's top level a plain object with no `oneOf`/`anyOf`/`allOf`
  (some MCP clients reject those); check combinations in `Run` instead.
- Set `additionalProperties: false` so typos fail loudly, and offer an `extra`
  object for upstream parameters newer than the schema.

- Return `*diag.Error` for failures you can explain: a stable code, causes and
  next steps. The CLI, `--json` and MCP all show it. A test checks that any
  `mediagen help X` you mention exists.

## ComfyUI (planned)

The intended shape: a `comfyui` provider that reads a directory of workflow
files (`MEDIAGEN_COMFYUI_WORKFLOWS`), each an API-format workflow JSON plus a
small manifest naming its exposed inputs (node id, input name, type,
description, default, enum). Each manifest becomes one tool; its inputs become
the schema. `Run` patches the inputs into the workflow, posts it to
`/prompt`, waits on the websocket or polls `/history/{id}`, downloads outputs
from `/view`, and saves them with `env.Save`. Images, audio and video all fit
the existing `Result`/`File` types.
