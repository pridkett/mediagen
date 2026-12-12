# mediagen

One small Go binary that gives agents (Claude, Codex, ChatGPT, anything that
speaks MCP) and you at the shell the same media generation tools:

| Tool | CLI alias | Backend |
| --- | --- | --- |
| `image_generate` | `image` | OpenAI image models (`/v1/images/generations`) |
| `image_edit` | `edit` | OpenAI image edits / reference images (`/v1/images/edits`) |
| `music_compose` | `music` | ElevenLabs music (`/v1/music`) |
| `sound_effect` | `sfx` | ElevenLabs sound effects (`/v1/sound-generation`) |
| `speech` | `tts` | ElevenLabs text to speech (`/v1/text-to-speech/{voice_id}`) |
| `list_models` | `models` | the proxy's `GET /v1/models` |

Calls normally go through [simple-llm-proxy](https://github.com/pridkett/simple-llm-proxy),
so mediagen only holds a proxy app key and model names are proxy aliases.
Direct mode calls OpenAI and ElevenLabs with their own keys instead.

## Install

```sh
go install github.com/pridkett/mediagen@latest   # or: go build -o ~/bin/mediagen .
```

## Learn it from the binary

mediagen documents itself; nothing here is needed to use it.

```sh
mediagen                    # overview: tools, commands, topics, flags
mediagen help sfx           # every field of a tool: type, allowed values, default, examples
mediagen sfx --help         # the same
mediagen help testing       # how to test the connection, through the proxy and directly
mediagen help --json        # the whole manual as JSON (for agents)
mediagen schema image       # the JSON Schema the MCP server advertises
mediagen config             # every setting, its value and where it came from
mediagen doctor             # step-by-step connection test; --live sfx makes a real sound
```

Topics: `testing`, `config`, `modes`, `mcp`, `payloads`, `output`, `models`, `errors`.

Every command takes `--json`: compact on a pipe, indented and coloured on a
terminal. Errors are verbose: what failed, the request, the server's message,
and a "how to fix" list; with `--json` they are `{"error":{...}}` on stdout, and
each error kind has its own exit code (`mediagen help errors`).

## Configure

Everything is an environment variable (`mediagen help config` lists them all).
mediagen reads plain values only. To keep keys in a secret manager, have it
inject them, e.g. start mediagen under your secret manager's `run` command.

**Proxy mode (normal).** One app key; the proxy holds the provider keys.

```sh
export MEDIAGEN_PROXY_URL=https://proxy.example.com   # required, no default
export MEDIAGEN_PROXY_KEY=sk-...                   # your proxy app key
mediagen doctor --live sfx
```

**Direct mode.** Call OpenAI and ElevenLabs with their own keys.

```sh
export OPENAI_API_KEY=...        # image tools
export ELEVENLABS_API_KEY=...    # audio tools
mediagen doctor --mode direct --live sfx
```

Proxy mode is the default. Direct mode is only used when you ask for it
(`--mode direct` or `MEDIAGEN_MODE=direct`), because it bills your own
provider accounts.
Other settings: `MEDIAGEN_OUTPUT_DIR` (default `~/mediagen`),
`MEDIAGEN_{IMAGE,MUSIC,SFX,SPEECH}_MODEL`, `MEDIAGEN_TIMEOUT` (default `10m`).

## Use it from an agent (MCP)

```sh
claude mcp add mediagen -e MEDIAGEN_PROXY_URL=https://proxy.example.com -e MEDIAGEN_PROXY_KEY=sk-... -- mediagen mcp
```

or in any MCP client config:

```json
{
  "mcpServers": {
    "mediagen": {
      "command": "mediagen",
      "args": ["mcp"],
      "env": {
        "MEDIAGEN_PROXY_URL": "https://proxy.example.com",
        "MEDIAGEN_PROXY_KEY": "sk-...",
        "MEDIAGEN_OUTPUT_DIR": "~/mediagen"
      }
    }
  }
}
```

The tool schemas are the documentation: every field has a description, and
enums, ranges and defaults match the upstream API. When the key is set, the
`model` field also lists the aliases this key may use for that tool.

A tool result gives each file's absolute path, a JSON sidecar next to it that
records the request and provider metadata (usage, `song_id`, accounting id),
and for images a 512 px JPEG preview so the agent can see what it made.

## Use it from the shell

The CLI runs the exact same tools and takes the same JSON.

```sh
mediagen schema image                         # every field, enum and default
mediagen image "16-colour pixel-art tavern sign, transparent background" \
    --set background=transparent --set size=1536x1024 --out ~/art
mediagen sfx '{"text":"coin pickup, retro 8-bit","duration_seconds":0.6}'
mediagen music payload.json --json            # JSON result for scripts and agents
cat plan.json | mediagen music - --set output_subdir=realms/score
mediagen edit -p '{"prompt":"same knight, now holding a lantern","images":["knight.png"]}'
mediagen tts "Welcome back, traveller." --set voice_id=JBFqnCBsd6RMkjVDRZzb
mediagen models
```

A payload can be a file, `-` for stdin, inline JSON, or plain text (used as the
prompt). `-p` merges inline JSON on top, `--set key=value` sets one field (values
parse as JSON when they can; dotted keys nest), `--model` picks the model, and
`--dry-run` validates and shows the request without sending it
(`mediagen help payloads`).

## Adding a provider

See [docs/PROVIDERS.md](docs/PROVIDERS.md). In short: a provider is a package
that calls `tool.Register` with a JSON Schema and a `Run` function, imported
from `internal/providers/all`. The MCP server and CLI pick it up automatically.
