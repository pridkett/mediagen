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

Every call goes through [simple-llm-proxy](https://github.com/pridkett/simple-llm-proxy),
so mediagen only ever holds a proxy app key. Model names are proxy aliases.

## Install

```sh
go install github.com/pridkett/mediagen@latest   # or: go build -o ~/bin/mediagen .
```

## Configure

Everything is an environment variable. Any value can be a 1Password reference
(`op://vault/item/field`); mediagen resolves it with `op read` the first time it
needs it, so nothing secret sits on disk.

| Variable | Meaning | Default |
| --- | --- | --- |
| `MEDIAGEN_PROXY_URL` | proxy base URL | `https://simple-llm-proxy.wagstrom.net` |
| `MEDIAGEN_PROXY_KEY` | proxy app key, or `op://…` | — |
| `MEDIAGEN_OUTPUT_DIR` | where files go | `~/mediagen` |
| `MEDIAGEN_IMAGE_MODEL` / `_MUSIC_MODEL` / `_SFX_MODEL` / `_SPEECH_MODEL` | default alias per tool | first matching alias the key may use |
| `MEDIAGEN_TIMEOUT` | per-request timeout | `10m` |
| `MEDIAGEN_OP_ACCOUNT` | `op read --account` | — |

`ELEVENLABS_PROXY_URL`, `ELEVENLABS_PROXY_KEY`, `ELEVENLABS_MUSIC_MODEL` and
`ELEVENLABS_SFX_MODEL` (used by the Realms `elevenlabs.py` script) also work.
`mediagen config` shows what was picked up and from where.

## Use it from an agent (MCP)

```sh
claude mcp add mediagen -e MEDIAGEN_PROXY_KEY=op://Private/simple-llm-proxy/credential -- mediagen mcp
```

or in any MCP client config:

```json
{
  "mcpServers": {
    "mediagen": {
      "command": "mediagen",
      "args": ["mcp"],
      "env": {
        "MEDIAGEN_PROXY_KEY": "op://Private/simple-llm-proxy/credential",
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
parse as JSON when they can; dotted keys nest), and `--dry-run` validates without
calling the proxy. `--json` prints JSON (compact when piped, indented and
coloured on a terminal).

## Adding a provider

See [docs/PROVIDERS.md](docs/PROVIDERS.md). In short: a provider is a package
that calls `tool.Register` with a JSON Schema and a `Run` function, imported
from `internal/providers/all`. The MCP server and CLI pick it up automatically.
