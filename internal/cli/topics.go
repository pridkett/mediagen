package cli

import (
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/guide"
)

type topic struct {
	Name    string
	Summary string
	Text    string
}

var topics []topic

func findTopic(name string) *topic {
	for i := range topics {
		if topics[i].Name == name {
			return &topics[i]
		}
	}
	return nil
}

func topicNames() []string {
	var out []string
	for _, t := range topics {
		out = append(out, t.Name)
	}
	return out
}

func init() {
	topics = []topic{
		{"testing", "How to test the connection: direct (default) and through a proxy", testingText},
		{"config", "The config file, every setting, environment variables, precedence", configText()},
		{"modes", "Direct mode (default) vs proxy mode: what changes", modesText},
		{"mcp", "Using mediagen from Claude Code, Claude Desktop, Codex, ChatGPT", mcpText},
		{"payloads", "How to pass arguments: files, stdin, inline JSON, -p, --set", payloadsText},
		{"output", "Where files go, naming, sidecars, previews, the JSON result", outputText},
		{"images", "Which image tool to use, editing step by step, layers, masks", guide.Images},
		{"models", "How the model for each tool is chosen", modelsText},
		{"library", "The media library: finding, tagging and reusing media made earlier", libraryText},
		{"manifests", "Game manifests: import, export into a game, pools, raw-take zips", manifestsText},
		{"plans", "Plans: the media a game needs, filling the gaps, its own import step", plansText},
		{"comfyui", "Your own ComfyUI: the workflow folder, manifests, the missing-node/model check", comfyuiText},
		{"web", "mediagen serve: the library page, /api, MCP over HTTP, login, container", webText},
		{"errors", "Error kinds, exit codes and JSON errors", errorsText()},
	}
}

const testingText = `# Testing the connection

The quickest check is one command. It walks through every step, says which one
failed and how to fix it, and exits 0 only when everything passed:

  $ mediagen doctor                    # settings, keys, server, auth, models
  $ mediagen doctor --live sfx         # plus one real 0.5 s sound (costs a little)
  $ mediagen doctor --live image_edit  # make an image, then edit it (google_image_edit for Google)
  $ mediagen doctor --live all         # all of these: sfx, image, music, speech and the rest
  $ mediagen doctor --json             # the same, as data for scripts and agents

What doctor checks, in order:
  1. settings: mode, URLs, output directory, the config file (same as ` + "`mediagen config`" + `)
  2. keys: each needed key is set
  3. server: each provider's API (direct) or the proxy's /health (proxy) answers
  4. auth: listing the models with the key succeeds (401/403 means a bad key)
  5. models: which model every tool would use, and why
  6. live (optional): tiny real generations, saved to a temp dir (or --out)

# Directly against OpenAI, Google and ElevenLabs (the default)

  $ mediagen config init                  # then add api_key under [openai] / [google] / [elevenlabs]
  $ # or, without a file:
  $ export OPENAI_API_KEY=sk-...          # or MEDIAGEN_OPENAI_API_KEY
  $ export GEMINI_API_KEY=...             # or MEDIAGEN_GOOGLE_API_KEY
  $ export ELEVENLABS_API_KEY=...         # or MEDIAGEN_ELEVENLABS_API_KEY
  $ mediagen doctor --live sfx
  $ mediagen image "a red fox" --set quality=low
  $ mediagen gimage "A red fox asleep in the snow"

You only need the key for the provider you use: image_generate and
image_edit need OpenAI, the google_image tools need a Gemini API key
(https://aistudio.google.com/apikey; Nano Banana 3 needs billing turned on),
audio tools need ElevenLabs. Calls bill those accounts.

By hand with curl:

  $ curl -sS -H "Authorization: Bearer $OPENAI_API_KEY" https://api.openai.com/v1/models
  $ curl -sS -H "x-goog-api-key: $GEMINI_API_KEY" https://generativelanguage.googleapis.com/v1beta/models
  $ curl -sS -H "x-goog-api-key: $GEMINI_API_KEY" -H 'Content-Type: application/json' \
      -d '{"model":"gemini-nano-banana-3","input":"Draw a red fox","store":false,"response_format":{"type":"image"}}' \
      https://generativelanguage.googleapis.com/v1beta/interactions      # the image is base64 in "steps"
  $ curl -sS -H "xi-api-key: $ELEVENLABS_API_KEY" https://api.elevenlabs.io/v1/models
  $ curl -sS -H "xi-api-key: $ELEVENLABS_API_KEY" -H 'Content-Type: application/json' \
      -d '{"text":"coin pickup","duration_seconds":1,"model_id":"eleven_text_to_sound_v3"}' \
      -o /tmp/coin.mp3 https://api.elevenlabs.io/v1/sound-generation

In direct mode "model" is the provider's own id (gpt-image-2.6-sunburst,
eleven_text_to_sound_v3); proxy-style names like openai/gpt-image-2.6-sunburst
are accepted and the prefix is dropped.

# Through a simple-llm-proxy

In the config file:

  mode = "proxy"
  [proxy]
  url = "https://proxy.example.com"
  key = "sk-..."

or for one run, without touching the file:

  $ export MEDIAGEN_PROXY_URL=https://proxy.example.com
  $ export MEDIAGEN_PROXY_KEY=sk-...
  $ mediagen doctor --mode proxy --live sfx
  $ mediagen --mode proxy models          # aliases this key may use, default per tool

The same checks by hand with curl, if you want to rule mediagen out:

  $ KEY=$MEDIAGEN_PROXY_KEY; URL=$MEDIAGEN_PROXY_URL
  $ curl -sS "$URL/health"
  $ curl -sS -H "Authorization: Bearer $KEY" "$URL/v1/models"
  $ curl -sS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
      -d '{"model":"elevenlabs/eleven_text_to_sound_v3","text":"coin pickup","duration_seconds":1}' \
      -o /tmp/coin.mp3 "$URL/v1/sound-generation"

In proxy mode "model" is the proxy alias (its model_name). A 404 model_not_found
means the alias doesn't exist; a 403 means this app key isn't allowed to use it
(add it to the key's allowed_models in the proxy).

The google_image tools use the proxy's /v1beta/interactions route. They need an
alias in the proxy's model_list that points at a Gemini image model through the
gemini provider (model: gemini/gemini-nano-banana-3), and that alias in the
key's allowed_models. An OpenRouter alias for the same model won't work:

  $ curl -sS -H "Authorization: Bearer $KEY" "$URL/v1beta/models"     # the Gemini aliases this key may use
  $ curl -sS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
      -d '{"model":"gemini/gemini-nano-banana-3","input":"Draw a red fox","store":false,"response_format":{"type":"image"}}' \
      "$URL/v1beta/interactions"

# Testing the MCP server

  $ printf '%s\n' \
      '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}' \
      '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
      '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | mediagen mcp

Add a tools/call line to run a tool, e.g.
  {"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_models","arguments":{}}}

# Dry runs

` + "`--dry-run`" + ` validates the arguments and shows the model, URL and key that would
be used, without sending anything:

  $ mediagen image "a red fox" --set size=1536x1024 --dry-run

# When something fails

Errors name the failing step, the request, the server's message and what to do
next (see ` + "`mediagen help errors`" + `). Common ones:
  ! no key ... is not set        export the key (and MEDIAGEN_PROXY_URL in proxy mode)
  ! HTTP 401                     wrong or revoked key
  ! HTTP 403 / 404 model         alias not allowed / not found; see ` + "`mediagen models`" + `
  ! could not reach / timed out  URL, network or VPN; raise MEDIAGEN_TIMEOUT for music`

func configText() string {
	var b strings.Builder
	b.WriteString(`# Configuration

Settings come from four places; the first one that sets a value wins:

  1. command-line flags (--mode, --out)
  2. environment variables (MEDIAGEN_*, plus the fallback names below)
  3. the config file
  4. built-in defaults

Values are plain strings. There is no secret-manager integration: if you keep
keys in one, let it inject them as environment variables (most have a
` + "`run -- command`" + ` mode). There is no default proxy URL.

` + "`mediagen config`" + ` shows the value in effect for each setting and where it came from.

# The config file

TOML, at the first of:

  $MEDIAGEN_CONFIG
  $XDG_CONFIG_HOME/mediagen/config.toml
  ~/.config/mediagen/config.toml        (on macOS too)

It is optional. ` + "`mediagen config path`" + ` prints where it is looked for;
` + "`mediagen config init`" + ` writes a commented template there (0600, since it can
hold keys; ` + "`--mode proxy`" + ` starts it in proxy mode). Unknown keys are an
error, so typos don't go unnoticed. A full file:

  mode = "direct"                   # or "proxy"
  output_dir = "~/mediagen"
  timeout = "10m"

  [openai]
  api_key = "sk-..."
  base_url = "https://api.openai.com"

  [google]
  api_key = "..."
  base_url = "https://generativelanguage.googleapis.com"

  [elevenlabs]
  api_key = "..."
  base_url = "https://api.elevenlabs.io"

  [proxy]
  url = "https://proxy.example.com"
  key = "..."

  [models]
  image = "gpt-image-2.6-sunburst"
  google_image = "gemini-nano-banana-3"
  music = "music_v2"
  sfx = "eleven_text_to_sound_v3"
  speech = "eleven_multilingual_v2"

# Settings

`)
	for _, v := range config.Vars {
		def := ""
		if v.Default != "" {
			def = " (default " + v.Default + ")"
		}
		fmt.Fprintf(&b, "  %s / %s%s\n      %s\n", v.Key, v.Name, def, wrap(v.Description, 70, "      "))
	}
	b.WriteString(`
# Keeping keys out of the config file

Each key can live in a file of its own instead: set openai.api_key_file,
google.api_key_file, elevenlabs.api_key_file or proxy.key_file in the config file (or
MEDIAGEN_OPENAI_API_KEY_FILE, MEDIAGEN_GOOGLE_API_KEY_FILE,
MEDIAGEN_ELEVENLABS_API_KEY_FILE,
MEDIAGEN_PROXY_KEY_FILE). The file holds just the key; surrounding
whitespace is ignored. Rotating the key means replacing that file only.

  [proxy]
  url = "https://proxy.example.com"
  key_file = "~/.config/mediagen/proxy.key"

  $ printf '%s' 'THE-KEY' > ~/.config/mediagen/proxy.key
  $ chmod 600 ~/.config/mediagen/proxy.key

A key set directly wins over a key file at the same level, and environment
variables win over the config file.

# Fallback environment names

  MEDIAGEN_OPENAI_API_KEY       OPENAI_API_KEY
  MEDIAGEN_OPENAI_BASE_URL      OPENAI_BASE_URL
  MEDIAGEN_GOOGLE_API_KEY       GEMINI_API_KEY, GOOGLE_API_KEY
  MEDIAGEN_ELEVENLABS_API_KEY   ELEVENLABS_API_KEY
  MEDIAGEN_PROXY_URL            SIMPLE_LLM_PROXY_URL, ELEVENLABS_PROXY_URL
  MEDIAGEN_PROXY_KEY            SIMPLE_LLM_PROXY_KEY, ELEVENLABS_PROXY_KEY
  MEDIAGEN_MUSIC_MODEL          ELEVENLABS_MUSIC_MODEL
  MEDIAGEN_SFX_MODEL            ELEVENLABS_SFX_MODEL
  MEDIAGEN_SPEECH_MODEL         ELEVENLABS_SPEECH_MODEL

The MEDIAGEN_ name wins when both are set.

# Base URLs

Give the base only (https://host); "/v1/..." is added per request. A trailing
/v1 (or /v1beta) is tolerated and removed.`)
	return b.String()
}

const modesText = `# Modes

mediagen can send requests two ways. The tools, arguments and outputs are the
same; only where requests go and how models are named differ.

# direct (the default)

  OpenAI tools go to https://api.openai.com (openai.base_url) with your OpenAI
  key as a Bearer token; google_image tools go to
  https://generativelanguage.googleapis.com (google.base_url) with your Gemini
  API key in the x-goog-api-key header; ElevenLabs tools go to https://api.elevenlabs.io
  (elevenlabs.base_url) with your ElevenLabs key in the xi-api-key header.
  Keys come from api_key under [openai], [google] and [elevenlabs] in the
  config file, or OPENAI_API_KEY / GEMINI_API_KEY / ELEVENLABS_API_KEY. "model" is the provider's id
  (gpt-image-2.6-sunburst, gemini-nano-banana-3, music_v2); each tool has a
  default. mediagen sends ElevenLabs' model as model_id, as that API expects.

# proxy

  Everything goes to a simple-llm-proxy ([proxy] url / MEDIAGEN_PROXY_URL;
  required, no default) with one app key ([proxy] key / MEDIAGEN_PROXY_KEY,
  sent as "Authorization: Bearer"). The proxy holds the providers'
  keys, enforces the key's allowed models and budget, and records usage.
  "model" is a proxy alias (model_name), e.g. openai/gpt-image-2.6-sunburst or
  elevenlabs/music_v2. Without "model", each tool picks an alias on the
  key that suits it (see ` + "`mediagen models`" + `).

# Choosing

  Direct is the default. Turn on proxy mode with mode = "proxy" in the config
  file, MEDIAGEN_MODE=proxy, or --mode proxy on any command (the flag beats the
  variable, which beats the file). ` + "`mediagen config`" + ` prints the mode and where it
  was set.`

const mcpText = `# MCP

` + "`mediagen mcp`" + ` serves every tool over the Model Context Protocol on stdin/stdout.
Clients see each tool's full JSON Schema (every field, enum, range, default),
and, in proxy mode, the model aliases the key may use.

The server reads the same config file as the CLI, so if
~/.config/mediagen/config.toml holds your keys, the client needs no env block.

# Claude Code

  $ claude mcp add mediagen -- mediagen mcp            # settings from the config file

  $ claude mcp add mediagen \
      -e OPENAI_API_KEY=sk-... -e ELEVENLABS_API_KEY=... \
      -- mediagen mcp                                  # or pass them in the environment

# Any client with a JSON config (Claude Desktop, Codex, Cursor, ...)

  {
    "mcpServers": {
      "mediagen": {
        "command": "/absolute/path/to/mediagen",
        "args": ["mcp"]
      }
    }
  }

Use an absolute path for "command": GUI apps don't get your shell's PATH.
Without a config file, add an "env" object with OPENAI_API_KEY,
GEMINI_API_KEY and ELEVENLABS_API_KEY (direct), or MEDIAGEN_MODE=proxy, MEDIAGEN_PROXY_URL and
MEDIAGEN_PROXY_KEY (proxy). Set MEDIAGEN_CONFIG there to use another file.

# What a tool call returns

  - text: a JSON summary {files:[{path, mime_type, bytes, sidecar}], meta}
  - structuredContent: the same summary as an object
  - for images: a 512px JPEG preview per image, so the agent can see it
  - on failure: isError with the full explanation and "how to fix" lines,
    plus {"error":{kind, message, details, hints}} as structuredContent

Files are written on the machine running mediagen, under MEDIAGEN_OUTPUT_DIR.

# Testing by hand

  $ printf '%s\n' \
      '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}' \
      '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
      '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | mediagen mcp

Startup warnings (e.g. the proxy could not be reached) go to stderr; run
` + "`mediagen doctor`" + ` with the same environment to diagnose them.`

const payloadsText = `# Passing arguments

A tool takes one JSON object of arguments, the same object an MCP client sends.
` + "`mediagen help TOOL`" + ` lists its fields. On the command line you can build that
object several ways; later sources override earlier ones:

  1. PAYLOAD, the one positional argument:
       a file             mediagen music plan.json
       stdin              cat plan.json | mediagen music -
       inline JSON        mediagen sfx '{"text":"door creak","duration_seconds":2}'
       plain text         mediagen image "a red fox"      (becomes prompt / text)
  2. -p JSON             merged over PAYLOAD
  3. --set KEY=VALUE     one field at a time, repeatable
  4. --model MODEL       same as --set model=MODEL

--set parses VALUE as JSON when it can, so numbers, booleans, arrays and
objects work; anything else is a string. Dotted keys build nested objects:

  $ mediagen image "a red fox" --set n=2 --set size=1536x1024
  $ mediagen edit "add a hat" --set images='["fox.png"]'
  $ mediagen voices narrator --set accent=british
  $ mediagen tts "Hello" --set voice_id=JBFqnCBsd6RMkjVDRZzb --set voice_settings.speed=1.1

Arguments are validated against the tool's JSON Schema before anything is
sent. Every problem is reported at once, with what the field accepts and a
"did you mean" for misspelled names or values. ` + "`--dry-run`" + ` stops after
validation and shows the request that would be made.

Fields you leave out are not sent, so the provider's own defaults apply (the
defaults shown in help are those).`

const outputText = `# Output

Files are written to MEDIAGEN_OUTPUT_DIR (default ~/mediagen), or --out DIR for
one run, plus output_subdir if given:

  ~/mediagen/realms/sfx/20261211-224312-retro-8-bit-coin-pickup.mp3
  ~/mediagen/realms/sfx/20261211-224312-retro-8-bit-coin-pickup.json

Naming: output_name if given, else a timestamp plus a slug of the prompt.
Several images from one call get -1, -2, ... Existing files are never
overwritten; _1, _2 ... is added instead.

The .json sidecar next to each file records the tool, the request (minus
nothing secret), the model actually used and provider metadata (usage,
song_id, accounting id), so you can see later how an asset was made.

# Result

Text mode prints each path with its type and size, then the metadata. With
--json the result is:

  {"files":[{"path":"...","mime_type":"audio/mpeg","bytes":17203,"sidecar":"..."}],
   "meta":{"mode":"proxy","model":"elevenlabs/eleven_text_to_sound_v3",...}}

Over MCP the same summary is returned, plus a 512px preview of each image.

Audio formats follow output_format: mp3 (.mp3), opus (.opus, Ogg container),
wav (.wav), pcm (raw 16-bit little-endian mono, .pcm), ulaw/alaw (.ulaw/.alaw).`

const libraryText = `# The media library

Everything mediagen makes lands in the output folder with a .json sidecar
next to it. The library is that folder: every media file with a sidecar is an
item you can search, tag and reuse, whichever game it was made for.

  $ mediagen lib search door creak --kind sfx     # find it
  $ mediagen lib show 5a67bf40cc96                # prompt, model, tags, where used
  $ mediagen lib tag 5a67 door region:tavern      # tag it
  $ mediagen lib set 5a67 status=keep rating=4    # judge it
  $ mediagen lib add ~/Downloads/keeper.png --source chatgpt --prompt "..."

The same operations are MCP tools: library_search, library_get,
library_update, library_add, library_scan, library_loop, library_variant,
library_replace, and for games library_import_manifest, library_export and
library_pack (see ` + "`mediagen help manifests`" + `). Each is also a command
(` + "`mediagen library_search '{\"query\":\"door\"}'`" + `), like the generation tools.

# Where it is

library.root in the config file, or MEDIAGEN_LIBRARY_ROOT. The default is
output_dir (~/mediagen), so everything generated so far is already in it.
` + "`mediagen lib --root DIR`" + ` uses another folder for one run.

# Items

An item's id is the first 12 hex digits of the file's SHA-256, so it stays
the same when the file is moved or renamed. Commands take the id, a unique
prefix of 4 or more characters, the file name, or its path.

kind     image, music, sfx, speech or other; taken from the tool that made it
status   candidate (new), keep, reject, replaced; search hides reject and
         replaced unless --status is given (--status any shows everything)
rating   1 to 5
tags     free text; use key:value for facets (region:forest, scene:tavern)

What you add is stored in a "library" block inside the item's sidecar. The
rest of the sidecar and the media file itself are never changed, so the
folder stays plain files that can be copied, synced or backed up.

A file with no sidecar is not an item; ` + "`mediagen lib scan`" + ` lists them and
` + "`mediagen lib add FILE`" + ` brings one in. A file from outside the library is
copied under imported/ (or --subdir) first.

# More takes

  $ mediagen lib variant 5a67 --n 2                        # two more, for variety
  $ mediagen lib variant c3d4 --role replacement --prompt-add "darker, slower"
  $ mediagen lib variant 03ae --reference --prompt "the same keeper, holding a lantern"
  $ mediagen lib replace 5a67 9e1f --export                # use the new take everywhere

variant runs the request stored in the sidecar again through the same tool,
with --prompt, --prompt-add or --set changes. Each take is a paid provider
call; --dry-run shows the request. New takes are saved next to the original,
join its group with its tags, and start as candidates. role complement (the
default) means "use beside it", for example in a pool; role replacement means
"one of these may replace it". --reference (images) sends the original to
image_edit (google_image_edit for an image a Google tool made) so the character or style stays the same.

replace marks the old item replaced and the new one keep. With --export it
also puts the new take into every game manifest that ships the old one,
under the same file name.

Generation tools take an optional "library" object ({"title", "tags",
"group"}) that files the output as it is made. It is not sent to the provider.

# The index

<root>/.mediagen/index.json caches what was read, so only new or changed
files are hashed again. Every library command refreshes it first. It is safe
to delete; the next command rebuilds it from the sidecars.`

const manifestsText = `# Game manifests

A game ships finished, compressed media (Opus sound, WebP pictures) in its
own repository, with a manifest.json in each media folder that says what each
file is and how it was made. The raw takes behind them (WAVs, PNGs, the
original MP3s) live in a zip attached to a GitHub release, not in git.

  {
    "source": {"repo": "OWNER/NAME", "release": "exultimate-ambience-r1",
               "file": "exultimate-ambience-r1.zip", "sha256": "..."},
    "model": "...", "tool": "...",            defaults for every clip
    "clips": [
      {"file": "forest-thrush.opus", "sha256": "...", "id": "a896766ee1cc",
       "prompt": "...", "raw": "raw/forest-thrush.wav", "raw_sha256": "...",
       "region": "forest", "time": "day"}
    ],
    "pools": {"tavern": ["tavern-1.opus", "tavern-2.opus"]}
  }

Only "file" is required in a clip. "id" is the library item id and
"raw_sha256" the raw take's hash; either lets mediagen find the item again.
Other fields (region, time, scene...) are the game's own and are kept. A pool
is a named set the game rotates through, for music per scene or several
takes of one sound. Fields mediagen doesn't know are never removed.

# Bringing a game's media into the library

  $ mediagen lib import ~/Documents/workspace/exultimate/assets/ambience/manifest.json

Each clip is matched to a library item by id, raw_sha256, sha256, then the
shipped file's contents. Matched items record that the game uses them. A clip
with no match is copied in under imported/<game>/, with the manifest's prompt
and model, and its extra fields as tags (region:forest, time:day). The game
folder is not changed. --dry-run only reports.

The game's name is its git checkout's folder name, or --game NAME.

# Putting library items into a game

  $ mediagen lib export 5a67 c3d4 --to ~/Documents/workspace/realms/assets/sfx
  $ mediagen lib export a1b2 c3d4 e5f6 --to .../assets/music --pool tavern

Audio becomes Opus (library.export.opus_bitrate, default 48k) and pictures
WebP (library.export.webp_quality, default 90), using ffmpeg; files already
in that format are copied, and --format keep copies everything as it is. The
folder's manifest.json is created or updated with each file's prompt, model,
id, length or size, and raw take hash. Files are named after the item's
title, else its original name without the timestamp; --name sets it for one
item. An item already in the manifest keeps its name, and is not re-encoded
when the shipped file is still the one made from the same take.

# Zipping the raw takes

  $ mediagen lib pack .../assets/sfx/manifest.json --release realms-sfx-r1

writes releases/realms-sfx-r1.zip in the library with every clip's raw take
(at its "raw" path) and the manifest, and records the zip in the manifest's
"source". It uploads nothing; it prints the gh command that does. The repo
comes from --repo or library.release.repo.`

const plansText = `# Plans

A plan is a JSON file in a game's repository that lists the music, sound
effects and pictures the game needs, with the request that makes each one. It
shows what is still missing, fills the gaps, and runs the game's own import
step when you keep a take.

  $ mediagen serve                          # then open /plans
  $ mediagen plan show                      # entries and how their takes stand
  $ mediagen plan generate --dry-run        # check every missing request, free
  $ mediagen plan generate --takes 2        # until each entry has 2 usable takes
  $ mediagen plan generate hub town         # only these
  $ mediagen plan loops                     # find where music takes can loop
  $ mediagen plan sync                      # run the import step for every entry

"--takes N" counts takes that are kept or waiting for review. Rejected ones
don't count, so running it again only fills gaps.

Tell mediagen about a plan in the config file, or pass --plan PATH:

  [library]
  plans = ["~/src/mygame/assets/audio/plan.json"]

# The file

  {
    "game": "mygame",                       names the takes' folder and group
    "title": "My Game · audio",
    "on_change": ["./import.py", "sync"],   optional; see below
    "groups": [{
      "kind": "music",                      music, sfx, speech, image or other
      "title": "Music",
      "tool": "music_compose",              the mediagen tool that makes it
      "start": true,                        takes loop; mediagen finds where
      "playing": ["music/{id}.opus"],       the files the game has now
      "defaults": {"output_format": "opus_48000_128"},   for every request
      "entries": [{
        "id": "hub",
        "detail": "Town menu. Loops.", "category": "places", "note": "...",
        "request": {"prompt": "...", "music_length_ms": 150000}
      }]
    }]
  }

A request is exactly what the tool takes (` + "`mediagen help music`" + `). Fields
mediagen doesn't know are left alone, so a game can keep its own there.

# Takes

Takes are ordinary library items in the folder and group GAME/KIND/ID, so
search, tags, ratings and ` + "`mediagen lib pack`" + ` work on them. Any other item
joins an entry when its group is set:

  $ mediagen lib set 5a67 group=mygame/sfx/door-creak

# Loops

In a group with "start": true, each new take is searched for two moments that
sound alike, at least 20 seconds apart, so the music can jump from the second
to the first unnoticed. On the page, "Hear the loop" plays across that jump, and
"Start loop at ..." moves the beginning to where the player is and finds the end
again. ` + "`mediagen library_loop`" + ` does the same for any music in the library.

# The import step (on_change)

Without it, put takes in the game with ` + "`mediagen lib export`" + `. With it,
mediagen runs the command whenever a take's status, rating, loop or group
changes, whether from the page, the command line or an agent. It runs in the
plan's folder, one at a time. {id} and {kind} are filled in, and stdin is:

  {"game", "kind", "id", "entry": {the entry as written},
   "takes": [{"id", "path", "sha256", "status", "rating", "start", "end", "seconds",
              "prompt", "model", "tool", "created"}]}

It prints one JSON object: {"summary": "...", "used": {"TAKE ID": "FILE"}}.
"start" and "end" are where the loop begins and where it jumps back to the
beginning; an end of 0 means none is set. "used" says which takes the game now plays. If it fails, or prints
{"error": "...", "hint": "..."}, the review is undone, so the library and
the game never disagree.

Only plans you list are used: an agent can't make mediagen run a command by
naming a file.`

const webText = `# The web page

  $ mediagen serve                     # http://127.0.0.1:8370, this machine only
  $ mediagen serve --listen :8370      # every interface (set up a login first)

The page browses the library (grid of pictures and players, filters, search),
shows an item's prompt, request and provider metadata, edits its title, tags,
status, rating and notes, makes more takes, exports it into a game folder,
and swaps in a better take. /plans shows what each game still needs, makes the
missing takes and puts the ones you keep into the game (` + "`mediagen help plans`" + `). On the grid: j/k move, space plays, y keeps,
x rejects, enter opens.

The same server answers:

  POST /api/call/TOOL   run any tool with its JSON arguments; the answer is
                        what ` + "`mediagen TOOL --json`" + ` prints, or {"error": {...}}
  GET  /api/tools       every tool with its schema
  /mcp                  MCP over Streamable HTTP:
                        claude mcp add --transport http mediagen http://HOST:8370/mcp

  $ curl -s localhost:8370/api/call/library_search -d '{"query":"door","kind":"sfx"}'

# Login (web.auth)

none     no login (the default). Keep the default listen address, or put the
         server somewhere only you can reach.
header   a login proxy in front (oauth2-proxy, Authelia, Caddy forward_auth...)
         signs people in and sets a header with the user; web.user_header
         names it (default X-Forwarded-Email). Don't expose mediagen itself.
oidc     mediagen does the login: [web.oidc] issuer, client_id, client_secret
         and redirect_url (this server's address + /auth/callback, registered
         with the provider). The user is the email from the userinfo
         endpoint, or the subject. web.session_secret keeps people signed in
         across restarts.

web.allowed_users (a list, or comma-separated) limits who gets in with header
or oidc. web.mcp_token admits any request that sends
"Authorization: Bearer TOKEN", for agents that can't log in.

# Container

The Dockerfile builds a static binary. The default image is distroless (no
shell, about 20 MB); the ffmpeg target adds ffmpeg on Alpine for exports:

  $ docker build -t mediagen .
  $ docker build --target ffmpeg -t mediagen:ffmpeg .
  $ docker run -p 8370:8370 -v ~/mediagen:/library \
        -e ELEVENLABS_API_KEY -e OPENAI_API_KEY -e GEMINI_API_KEY mediagen

In the image the library is /library, and the server listens on :8370.
Settings come from environment variables, or mount a config file and point
MEDIAGEN_CONFIG at it.`

const modelsText = `# Models

Each generation tool has a "model" argument. When it is omitted:

  direct mode: 1. $MEDIAGEN_<KIND>_MODEL (IMAGE, GOOGLE_IMAGE,
                  GOOGLE_UPSCALE, MUSIC, SFX, SPEECH),
                  or [models] <kind> in the config file
               2. the tool's default (gpt-image-2.6-sunburst,
                  gemini-nano-banana-3, music_v2,
                  eleven_text_to_sound_v3, eleven_multilingual_v2)
  proxy mode:  1. $MEDIAGEN_<KIND>_MODEL or [models] <kind>
               2. an alias the key may use that suits the tool:
                    image_generate, image_edit
                                  names containing gpt-image, dall-e, chatgpt-image;
                                  the newest Sunburst first
                    google_image tools
                                  names containing nano-banana, or gemini and image
                                  (not openrouter); Nano Banana 3 first
                    music         names containing music
                    sound_effect  names containing sound or sfx
                    speech        ElevenLabs TTS ids (eleven_v3/v4, multilingual,
                                  flash, turbo) or names containing tts / narrat

  $ mediagen models            # every alias, which suit each tool, the defaults
  $ mediagen models --json

In proxy mode, if a tool finds no suitable alias, the error lists the aliases
on the key; add a model to the proxy's model_list and the key's allowed_models,
or pass one.`

func errorsText() string {
	var b strings.Builder
	b.WriteString(`# Errors

Every error says what failed, the facts around it (operation, request, mode,
HTTP status, the server's message, ids for looking it up in the proxy logs),
and a "how to fix" list. Nothing is hidden behind a generic message.

With --json, errors are printed to stdout as:

  {"error":{"kind":"upstream","message":"...","exit_code":6,
            "details":{"operation":"sound_effect","status":404,...},
            "hints":["...","..."]}}

Over MCP, a failed call returns isError with the same text and the JSON form as
structuredContent.

# Kinds and exit codes

`)
	for _, c := range errs.ExitCodes {
		k := string(c.Kind)
		if k == "" {
			k = "ok"
		}
		fmt.Fprintf(&b, "  %d  %-11s %s\n", c.Code, k, c.Desc)
	}
	b.WriteString("\nRun `mediagen doctor` to find which step of the setup is failing.")
	return b.String()
}
