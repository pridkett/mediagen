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
		Model:       &tool.ModelSpec{...},   // optional: adds a "model" field resolved from proxy aliases
		WritesFiles: true,                   // adds output_name / output_subdir
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			// args are validated against the schema.
			// env.Upstream posts to the proxy (or the provider in direct mode); env.Save writes a file, a
			// JSON sidecar and (for images) a preview.
		},
	})
}
```

Rules that keep the tools self-documenting:

- Every property gets a `description`. Use `enum`, `minimum`/`maximum` and
  `default` wherever the upstream API has them. `default` documents the
  upstream default; mediagen does not fill it in, so only what the caller set
  is sent.
- Keep the schema's top level a plain object with no `oneOf`/`anyOf`/`allOf`
  (some MCP clients reject those); check combinations in `Run` instead.
- Set `additionalProperties: false` so typos fail loudly, and offer an `extra`
  object for upstream parameters newer than the schema.

A provider with its own API key also needs: a constant, an `Endpoint` case and
an entry in `DirectProviders` in `internal/upstream`; its key, key file and
base URL in `internal/config` (`Vars`, `fallbacks`, `Load`, the template). The
doctor and `list_models` pick it up from there.

## Google

`internal/providers/google` calls Google's Interactions API
(`POST /v1beta/interactions`), in proxy mode through simple-llm-proxy's route
of the same name. It doesn't use `generateContent`, because that puts the model
in the URL and the proxy doesn't match aliases with a slash there. `v1beta` is
needed for transparent backgrounds, masks, PNG output, SVG and upscaling.
Requests set `store: false`, so Google doesn't keep them for later turns.

## ComfyUI

`internal/providers/comfyui` is the one provider that doesn't call a cloud
API. It registers two fixed tools, `comfyui_workflows` and `comfyui_run`,
rather than one tool per workflow, so the tool list stays the same whatever
is in the workflow folder and agents discover workflows by calling
`comfyui_workflows`. Each workflow is an API-format export (`NAME.json`) with
an optional manifest (`NAME.meta.json`, see `mediagen help comfyui`).

It talks to ComfyUI's own HTTP API: `GET /object_info` for the pre-flight
check, `POST /upload/image` for file inputs, `POST /prompt`, polling
`GET /history/{id}`, and `GET /view` for the outputs, which are saved with
`env.Save` like every other tool's. Tests run against a fake server in
`comfyui_test.go`.
