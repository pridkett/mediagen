package cli

import (
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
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
		{"testing", "How to test the connection: proxy (normal) and direct", testingText},
		{"config", "Every environment variable, 1Password references, precedence", configText()},
		{"modes", "Proxy mode vs direct mode: what changes", modesText},
		{"mcp", "Using mediagen from Claude Code, Claude Desktop, Codex, ChatGPT", mcpText},
		{"payloads", "How to pass arguments: files, stdin, inline JSON, -p, --set", payloadsText},
		{"output", "Where files go, naming, sidecars, previews, the JSON result", outputText},
		{"models", "How the model for each tool is chosen", modelsText},
		{"errors", "Error kinds, exit codes and JSON errors", errorsText()},
	}
}

const testingText = `# Testing the connection

The quickest check is one command. It walks through every step, says which one
failed and how to fix it, and exits 0 only when everything passed:

  $ mediagen doctor                    # settings, keys, server, auth, models
  $ mediagen doctor --live sfx         # plus one real 0.5 s sound (costs a little)
  $ mediagen doctor --live all         # sfx, image (low quality), music (3 s), speech
  $ mediagen doctor --json             # the same, as data for scripts and agents

What doctor checks, in order:
  1. settings: mode, URLs, output directory (same as ` + "`mediagen config`" + `)
  2. keys: each needed key is set, and op:// references resolve via ` + "`op read`" + `
  3. server: the proxy's /health (proxy) or each provider's API (direct) answers
  4. auth: GET /v1/models with the key succeeds (401/403 means a bad key)
  5. models: which model every tool would use, and why
  6. live (optional): tiny real generations, saved to a temp dir (or --out)

# Through the proxy (the normal case)

  $ export MEDIAGEN_PROXY_KEY='op://Private/Simple LLM Proxy/Agentic Sounds'
  $ export MEDIAGEN_PROXY_URL=https://simple-llm-proxy.wagstrom.net   # the default
  $ mediagen doctor --live sfx
  $ mediagen models                    # aliases this key may use, default per tool
  $ mediagen sfx "short retro coin pickup" --set duration_seconds=0.6
  $ mediagen image "a red fox, watercolour" --set quality=low

The same checks by hand with curl, if you want to rule mediagen out:

  $ KEY=$(op read 'op://Private/Simple LLM Proxy/Agentic Sounds')
  $ curl -sS https://simple-llm-proxy.wagstrom.net/health
  $ curl -sS -H "Authorization: Bearer $KEY" https://simple-llm-proxy.wagstrom.net/v1/models
  $ curl -sS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
      -d '{"model":"elevenlabs/eleven_text_to_sound_v3","text":"coin pickup","duration_seconds":1}' \
      -o /tmp/coin.mp3 https://simple-llm-proxy.wagstrom.net/v1/sound-generation

In proxy mode "model" is the proxy alias (its model_name). A 404 model_not_found
means the alias doesn't exist; a 403 means this app key isn't allowed to use it
(add it to the key's allowed_models in the proxy).

# Directly against OpenAI and ElevenLabs (no proxy)

  $ export OPENAI_API_KEY=sk-...          # or MEDIAGEN_OPENAI_API_KEY, or op://
  $ export ELEVENLABS_API_KEY=...         # or MEDIAGEN_ELEVENLABS_API_KEY, or op://
  $ mediagen doctor --mode direct --live sfx
  $ mediagen --mode direct image "a red fox" --set quality=low

You only need the key for the provider you use. Direct mode is never chosen
automatically: pass --mode direct or set MEDIAGEN_MODE=direct. Those calls bill
your own OpenAI / ElevenLabs accounts, not the proxy's.

By hand with curl:

  $ curl -sS -H "Authorization: Bearer $OPENAI_API_KEY" https://api.openai.com/v1/models
  $ curl -sS -H "xi-api-key: $ELEVENLABS_API_KEY" https://api.elevenlabs.io/v1/models
  $ curl -sS -H "xi-api-key: $ELEVENLABS_API_KEY" -H 'Content-Type: application/json' \
      -d '{"text":"coin pickup","duration_seconds":1,"model_id":"eleven_text_to_sound_v3"}' \
      -o /tmp/coin.mp3 https://api.elevenlabs.io/v1/sound-generation

In direct mode "model" is the provider's own id (gpt-image-2.6-sunburst,
eleven_text_to_sound_v3); proxy-style names like openai/gpt-image-2.6-sunburst
are accepted and the prefix is dropped.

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
  ! no key ... is not set        export the key, or an op:// reference
  ! could not read ... 1Password unlock 1Password and approve the prompt, or ` + "`op signin`" + `
  ! HTTP 401                     wrong or revoked key
  ! HTTP 403 / 404 model         alias not allowed / not found; see ` + "`mediagen models`" + `
  ! could not reach / timed out  URL, network or VPN; raise MEDIAGEN_TIMEOUT for music`

func configText() string {
	var b strings.Builder
	b.WriteString(`# Configuration

Everything is an environment variable; there is no config file. Any value can
be a 1Password secret reference (op://Vault/Item/field). mediagen resolves it
with ` + "`op read`" + ` the first time it is needed, so commands that don't call the
network (help, schema, config) never prompt 1Password.

` + "`mediagen config`" + ` shows the value in effect for each and where it came from.

# Variables

`)
	for _, v := range config.Vars {
		def := ""
		if v.Default != "" {
			def = " (default " + v.Default + ")"
		}
		fmt.Fprintf(&b, "  %s%s\n      %s\n", v.Name, def, wrap(v.Description, 70, "      "))
	}
	b.WriteString(`
# Fallback names

  MEDIAGEN_PROXY_URL            SIMPLE_LLM_PROXY_URL, ELEVENLABS_PROXY_URL
  MEDIAGEN_PROXY_KEY            SIMPLE_LLM_PROXY_KEY, ELEVENLABS_PROXY_KEY
  MEDIAGEN_OPENAI_API_KEY       OPENAI_API_KEY
  MEDIAGEN_OPENAI_BASE_URL      OPENAI_BASE_URL
  MEDIAGEN_ELEVENLABS_API_KEY   ELEVENLABS_API_KEY
  MEDIAGEN_MUSIC_MODEL          ELEVENLABS_MUSIC_MODEL
  MEDIAGEN_SFX_MODEL            ELEVENLABS_SFX_MODEL
  MEDIAGEN_SPEECH_MODEL         ELEVENLABS_SPEECH_MODEL

The MEDIAGEN_ name wins when both are set.

# 1Password

  $ export MEDIAGEN_PROXY_KEY='op://Private/Simple LLM Proxy/Agentic Sounds'

Needs the 1Password CLI (` + "`brew install 1password-cli`" + `) and either the desktop
app's CLI integration (Settings > Developer > Integrate with 1Password CLI,
then approve the Touch ID prompt) or an ` + "`op signin`" + ` session. MCP servers run
without a terminal, so the desktop-app integration is the one that works there.
Set MEDIAGEN_OP_ACCOUNT if you have more than one 1Password account.

# Base URLs

Give the base only (https://host); "/v1/..." is added per request. A trailing
/v1 is tolerated and removed.`)
	return b.String()
}

const modesText = `# Modes

mediagen can send requests two ways. The tools, arguments and outputs are the
same; only where requests go and how models are named differ.

# proxy (normal)

  Everything goes to simple-llm-proxy (MEDIAGEN_PROXY_URL) with one app key
  (MEDIAGEN_PROXY_KEY, sent as "Authorization: Bearer"). The proxy holds the
  OpenAI and ElevenLabs keys, enforces the key's allowed models and budget, and
  records usage. "model" is a proxy alias (model_name), e.g.
  openai/gpt-image-2.6-sunburst or elevenlabs/music_v2. Without "model", each
  tool picks the first alias on the key that suits it (see ` + "`mediagen models`" + `).

# direct

  OpenAI tools go to MEDIAGEN_OPENAI_BASE_URL (https://api.openai.com) with
  OPENAI_API_KEY as a Bearer token; ElevenLabs tools go to
  MEDIAGEN_ELEVENLABS_BASE_URL (https://api.elevenlabs.io) with
  ELEVENLABS_API_KEY in the xi-api-key header. "model" is the provider's id
  (gpt-image-2.6-sunburst, eleven_text_to_sound_v3, music_v2); each tool has a
  default. mediagen sends ElevenLabs' model as model_id, as that API expects.

# Choosing

  Proxy is the default. Direct mode is used only when you ask for it, with
  --mode direct on any command or MEDIAGEN_MODE=direct, because its calls bill
  your own OpenAI and ElevenLabs accounts. ` + "`mediagen config`" + ` prints the mode and the reason it was chosen.`

const mcpText = `# MCP

` + "`mediagen mcp`" + ` serves every tool over the Model Context Protocol on stdin/stdout.
Clients see each tool's full JSON Schema (every field, enum, range, default),
and, when a proxy key is set, the model aliases the key may use.

# Claude Code

  $ claude mcp add mediagen \
      -e MEDIAGEN_PROXY_KEY='op://Private/Simple LLM Proxy/Agentic Sounds' \
      -e MEDIAGEN_OUTPUT_DIR="$HOME/mediagen" \
      -- mediagen mcp

# Any client with a JSON config (Claude Desktop, Codex, Cursor, ...)

  {
    "mcpServers": {
      "mediagen": {
        "command": "/absolute/path/to/mediagen",
        "args": ["mcp"],
        "env": {
          "MEDIAGEN_PROXY_KEY": "op://Private/Simple LLM Proxy/Agentic Sounds",
          "MEDIAGEN_OUTPUT_DIR": "/Users/you/mediagen"
        }
      }
    }
  }

Use an absolute path for "command": GUI apps don't get your shell's PATH.
For direct mode, put OPENAI_API_KEY / ELEVENLABS_API_KEY in "env" instead.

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

const modelsText = `# Models

Each generation tool has a "model" argument. When it is omitted:

  proxy mode:  1. $MEDIAGEN_<KIND>_MODEL (IMAGE, MUSIC, SFX, SPEECH)
               2. the first alias the key may use that suits the tool:
                    image tools   names containing gpt-image, dall-e, chatgpt-image
                    music         names containing music
                    sound_effect  names containing sound or sfx
                    speech        ElevenLabs TTS ids (eleven_v3/v4, multilingual,
                                  flash, turbo) or names containing tts / narrat
  direct mode: 1. $MEDIAGEN_<KIND>_MODEL
               2. the tool's default (gpt-image-2.6-sunburst, music_v2,
                  eleven_text_to_sound_v3, eleven_multilingual_v2)

  $ mediagen models            # every alias, which suit each tool, the defaults
  $ mediagen models --json

If a tool finds no suitable alias, the error lists the aliases on the key; add
a model to the proxy's model_list and the key's allowed_models, or pass one.`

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
