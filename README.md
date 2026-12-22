# mediagen

Project page: <https://pridkett.github.io/mediagen/>

One small Go binary that gives agents (Claude, Codex, ChatGPT, anything that
speaks MCP) and you at the shell the same media generation tools:

| Tool | CLI alias | Backend |
| --- | --- | --- |
| `image_generate` | `image` | OpenAI image models (`/v1/images/generations`) |
| `image_edit` | `edit` | OpenAI image edits / reference images (`/v1/images/edits`) |
| `google_image_generate` | `gimage` | Google Gemini image models, Nano Banana (`/v1beta/interactions`) |
| `google_image_edit` | `gedit` | Google image edits / reference images / masks (same route) |
| `google_image_upscale` | `gupscale` | enlarge images to 2K, 4K or 8K with Nano Banana 3 (same route) |
| `image_guide` | | advice for agents: which image tool to use, step-by-step edits, layers, masks (`mediagen help images`) |
| `music_compose` | `music` | ElevenLabs music (`/v1/music`) |
| `sound_effect` | `sfx` | ElevenLabs sound effects (`/v1/sound-generation`) |
| `speech` | `tts` | ElevenLabs text to speech (`/v1/text-to-speech/{voice_id}`) |
| `list_voices` | `voices` | search your ElevenLabs voices for a `voice_id` (`/v2/voices`) |
| `list_models` | `models` | models available to you, and each tool's default |
| `comfyui_workflows` | `workflows` | the ComfyUI workflows in your folder, and whether your ComfyUI can run each one |
| `comfyui_run` | `comfy` | run one of them on your own ComfyUI ([below](#local-models-with-comfyui)) |
| `check_connection` | `check` | the same step-by-step test as `mediagen doctor` |
| `library_search`, `library_get`, `library_update`, `library_add`, `library_scan` | `lib` | the media library: everything made earlier, local ([below](#the-media-library)) |

By default mediagen calls OpenAI, Google and ElevenLabs directly with your own keys.
Proxy mode sends everything through a
[simple-llm-proxy](https://github.com/pridkett/simple-llm-proxy) instead, so
mediagen holds only one app key and model names are proxy aliases.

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
mediagen help testing       # how to test the connection, directly and through a proxy
mediagen help --json        # the whole manual as JSON (for agents)
mediagen schema image       # the JSON Schema the MCP server advertises
mediagen config             # every setting, its value and where it came from
mediagen doctor             # step-by-step connection test; --live sfx makes a real sound
```

Topics: `testing`, `config`, `modes`, `mcp`, `payloads`, `output`, `images`, `models`, `errors`.

Every command takes `--json`: compact on a pipe, indented and coloured on a
terminal. Errors are verbose: what failed, the request, the server's message,
and a "how to fix" list; with `--json` they are `{"error":{...}}` on stdout, and
each error kind has its own exit code (`mediagen help errors`).

## Configure

Settings live in `~/.config/mediagen/config.toml` (or `$XDG_CONFIG_HOME/mediagen/`,
or wherever `MEDIAGEN_CONFIG` points). Environment variables override the file,
and flags override both. `mediagen help config` documents every key.

```sh
mediagen config init      # writes a commented template (0600)
$EDITOR "$(mediagen config path)"
mediagen config           # what's in effect, and where each value came from
mediagen doctor --live sfx
```

**Direct mode (the default).** OpenAI and Google for images, ElevenLabs
for audio. You only need the keys for what you use:

```toml
[openai]
api_key = "sk-..."

[google]            # a Gemini API key, for the google_image tools
api_key = "..."

[elevenlabs]
api_key = "..."
```

`OPENAI_API_KEY`, `GEMINI_API_KEY` (or `GOOGLE_API_KEY`) and `ELEVENLABS_API_KEY`
work too, without a file.

**Proxy mode.** One app key; the proxy holds the provider keys:

```toml
mode = "proxy"

[proxy]
url = "https://proxy.example.com"   # required, no default
key = "..."
```

or `--mode proxy` / `MEDIAGEN_MODE=proxy` with `MEDIAGEN_PROXY_URL` and
`MEDIAGEN_PROXY_KEY`. For the Google tools the proxy needs an alias for a Gemini
image model on its `gemini` provider (for example `gemini/gemini-nano-banana-3`),
allowed on your app key; `mediagen help testing` shows how to check it.

Any key can live in a file of its own instead (`api_key_file` /
`key_file`, e.g. `key_file = "~/.config/mediagen/proxy.key"`), so rotating
it never touches the config.

Other settings: `output_dir` (default `~/mediagen`), `timeout` (default `10m`),
and a default model per tool under `[models]`. mediagen reads plain values
only; to keep keys in a secret manager, have it inject them as environment
variables.

## Use it from an agent (MCP)

The MCP server reads the same config file, so with your keys there:

```sh
claude mcp add mediagen -- mediagen mcp
```

or in any MCP client config (use an absolute path; GUI apps don't get your PATH):

```json
{
  "mcpServers": {
    "mediagen": {
      "command": "/usr/local/bin/mediagen",
      "args": ["mcp"]
    }
  }
}
```

Without a config file, pass the settings in the client's `env` block instead.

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
mediagen voices narrator --set accent=british # find a voice_id
mediagen tts "Welcome back, traveller." --set voice_id=JBFqnCBsd6RMkjVDRZzb
mediagen models
```

A payload can be a file, `-` for stdin, inline JSON, or plain text (used as the
prompt). `-p` merges inline JSON on top, `--set key=value` sets one field (values
parse as JSON when they can; dotted keys nest), `--model` picks the model, and
`--dry-run` validates and shows the request without sending it
(`mediagen help payloads`).

## Local models with ComfyUI

If you run [ComfyUI](https://github.com/Comfy-Org/ComfyUI), mediagen can
run your workflows on it. Build a workflow in ComfyUI's editor until it does
what you want, export it with Workflow > Export (API), and save it in the
workflow folder (`~/.config/mediagen/comfyui-workflows` by default) as
`NAME.json`. Next to it, an optional `NAME.meta.json` names the inputs a caller
may set (prompt, size, an input image) with types, defaults and limits.

```sh
mediagen workflows                     # each workflow: ready, or what's missing
mediagen comfy --set workflow=sdxl-txt2img --set inputs.prompt="misty harbour at dawn"
```

Before anything is queued, mediagen compares the workflow with what the
server has loaded (`/object_info`) and stops with the custom nodes and model
files it lacks, by name, with where to put them and any similar file the
server does have. Seeds are randomized unless you set them, long renders can
be collected later by `prompt_id`, and outputs land in the library like
everything else, with the exact graph in the sidecar.
[docs/examples/comfyui](docs/examples/comfyui) has a working pair to copy;
`mediagen help comfyui` has the details.

## The media library

Everything mediagen makes is kept in the output folder with a JSON sidecar
that records how it was made. `mediagen lib` searches that folder, so a sound
or song made for one game can be found and reused in another:

```sh
mediagen lib search door creak --kind sfx --max-seconds 3
mediagen lib show 5a67bf40cc96                 # prompt, model, tags, where it's used
mediagen lib tag 5a67 door scene:tavern        # tags; -tag removes one
mediagen lib set 5a67 status=keep rating=4     # candidate, keep, reject, replaced
mediagen lib add ~/Downloads/keeper.png --source chatgpt --prompt "lighthouse keeper"
mediagen lib scan                              # what changed; files without a sidecar
mediagen lib variant 5a67 --n 2                # two more takes for variety (paid calls)
mediagen lib replace 5a67 9e1f --export        # use a better take in every game
```

Games ship Opus and WebP files with a `manifest.json` per media folder that
records each file's prompt, model and raw take. The library reads and writes
those manifests:

```sh
mediagen lib import ~/Documents/workspace/exultimate/assets/ambience/manifest.json
mediagen lib export 5a67 c3d4 --to ~/Documents/workspace/realms/assets/sfx --pool door
mediagen lib pack ~/Documents/workspace/realms/assets/sfx/manifest.json --release realms-sfx-r1
```

`import` links a game's clips to library items (and copies in any it doesn't
have), `export` encodes items with ffmpeg into a game folder and adds them to
its manifest (optionally to a pool the game rotates through), and `pack` zips
the raw takes for a GitHub release and prints the `gh` command to upload it.
`mediagen help manifests` describes the format.

Agents get the same operations as MCP tools: `library_search`, `library_get`,
`library_update`, `library_add`, `library_scan`, `library_loop`, `library_variant`,
`library_replace`, `library_import_manifest`, `library_export` and
`library_pack`. Generation tools also take an optional `library` object
(title, tags, group) that files the output as it is made. Tags, ratings and notes
are written into a `library` block in the item's sidecar; media files are never
changed. The folder is `library.root` in the config (default `output_dir`).
`mediagen help library` has the details.

### What a game still needs (plans)

A plan is a JSON file in a game's repository that lists the music, sounds and
pictures it needs, with the request for each. List it under `library.plans` in
the config file, and the page's Plans tab shows the gaps, generates them, and
lets you keep or reject each take. Keeping one runs the game's own import step.

```sh
mediagen serve                    # then open Plans
mediagen plan show                # entries and how their takes stand
mediagen plan generate --dry-run  # what filling the gaps would take, for free
mediagen plan loops               # find where the music can loop
mediagen plan sync                # run the import step again
```

`mediagen help plans` has the file format and the import step's contract.

### The web page

```sh
mediagen serve                    # http://127.0.0.1:8370
```

One server gives the library a page (browse, search, play, tag, rate, make
more takes, export into a game), a JSON API (`POST /api/call/TOOL` runs any
tool with its JSON arguments) and the MCP server over HTTP at `/mcp`, so an
agent on another machine can use it too:

```sh
claude mcp add --transport http mediagen http://localhost:8370/mcp
curl -s localhost:8370/api/call/library_search -d '{"query":"door"}'
```

There is no login by default, and it listens on this machine only. `web.auth`
can be `header` (trust a login proxy such as oauth2-proxy in front) or `oidc`
(mediagen does the OAuth login itself), with `web.allowed_users`;
`web.mcp_token` lets agents in with a bearer token. The `Dockerfile` builds a
small distroless image, or one with ffmpeg (`--target ffmpeg`) for exports.
`mediagen help web` covers the settings.

## Adding a provider

See [docs/PROVIDERS.md](docs/PROVIDERS.md). In short: a provider is a package
that calls `tool.Register` with a JSON Schema and a `Run` function, imported
from `internal/providers/all`. The MCP server and CLI pick it up automatically.
