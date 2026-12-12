package cli

import (
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
)

const tagline = "Generate images, music, sound effects and speech from the shell or over MCP, through simple-llm-proxy."

// topic is a guide. Text uses "# " for headings, four spaces for commands,
// "- " for bullets, and one line per paragraph; printTopic wraps it.
type topic struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Text    string `json:"text"`
}

func topicNames() []string {
	// Not derived from topics(), whose text needs the command table.
	return []string{"quickstart", "connections", "payloads", "output", "errors", "environment", "mcp-setup"}
}

func topics() []topic {
	return []topic{
		{"quickstart", "From nothing to a first generated file", quickstart},
		{"connections", "Set up and test the proxy, or direct access to the providers", strings.NewReplacer(
			"{PROXY}", config.DefaultProxyURL, "{OPENAI}", config.DefaultOpenAIURL, "{ELEVEN}", config.DefaultElevenLabsURL).Replace(connections)},
		{"payloads", "How to give a tool its fields: JSON, files, stdin, text, --set", payloads},
		{"output", "Where files go, what is printed, and the JSON forms", output},
		{"errors", "How errors look, what the codes mean, and exit codes", errorsTopic},
		{"environment", "Every setting mediagen reads", environmentText()},
		{"mcp-setup", "Add mediagen to Claude Code and other MCP clients", mcpSetup},
	}
}

const quickstart = `
# 1. Give it a key
mediagen normally talks to simple-llm-proxy, which holds the real provider keys. You need an app key for the proxy. It can be a 1Password reference, so that no key is stored on disk:

    export MEDIAGEN_PROXY_KEY='op://vault/item/field'

# 2. Test the setup (free)
    mediagen doctor

Every line should say ok. A warn is something you may not need, such as no speech model for this key. A fail explains itself.

# 3. See what a tool takes
    mediagen help sfx  # every field, its limits and its default
    mediagen sfx '{"text":"coin pickup"}' --dry-run  # checks a payload, sends nothing

# 4. Generate something (costs a little)
    mediagen sfx '{"text":"coin pickup, retro 8-bit","duration_seconds":0.5}'
    mediagen image "a red pixel-art heart" --set size=1024x1024 --set quality=low

The result gives the path of each file. Files go to ~/mediagen unless you set MEDIAGEN_OUTPUT_DIR or pass --out.

# For agents
- Add --json to any command to get exactly one JSON document on stdout, errors included.
- Run ` + "`mediagen help all --json`" + ` once to learn every command, field and setting.
- Branch on the exit code and on error.code; see ` + "`mediagen help errors`" + `.
- Generation costs money. Use --dry-run while working out a payload, and don't repeat a call that succeeded.
`

const connections = `
mediagen has two modes. Proxy mode is the normal one: every request goes to simple-llm-proxy with one app key, and the proxy adds the provider keys, budgets and accounting. Direct mode calls OpenAI and ElevenLabs with your own keys. It is only used when you ask for it; mediagen never switches by itself, because direct calls are billed to your own accounts.

# Proxy mode: set up
    export MEDIAGEN_PROXY_KEY='op://vault/item/field'  # or the app key itself
    export MEDIAGEN_PROXY_URL='{PROXY}'  # this is the default

# Proxy mode: test, one step at a time
    mediagen config  # which URL and key are in use, and where they came from
    mediagen doctor  # reachable? key accepted? models? output directory? (free)
    mediagen models  # what this key may use (free)
    mediagen sfx '{"text":"coin pickup","duration_seconds":0.5}'  # a real generation (costs a little)

# Proxy mode: the same without mediagen
This tells a mediagen problem from a proxy problem. The first needs no key and should answer 200; the second should list models.

    curl -i {PROXY}/health
    curl -H "Authorization: Bearer $PROXY_KEY" {PROXY}/v1/models

# Direct mode: set up
Images need an OpenAI key. Music, sound and speech need an ElevenLabs key. Either one alone is fine.

    export MEDIAGEN_OPENAI_KEY='op://vault/openai/credential'  # or OPENAI_API_KEY
    export MEDIAGEN_ELEVENLABS_KEY='op://vault/elevenlabs/credential'  # or ELEVENLABS_API_KEY

Then choose the mode per command with --mode direct, or for the whole shell:

    export MEDIAGEN_MODE=direct

# Direct mode: test, one step at a time
    mediagen doctor --mode direct
    mediagen models --mode direct
    mediagen image "a red pixel-art heart" --set quality=low --set size=1024x1024 --mode direct
    mediagen sfx '{"text":"coin pickup","duration_seconds":0.5}' --mode direct

# Direct mode: the same without mediagen
    curl -H "Authorization: Bearer $OPENAI_API_KEY" {OPENAI}/v1/models
    curl -H "xi-api-key: $ELEVENLABS_API_KEY" {ELEVEN}/v1/models

# What differs between the modes
- Model names. The proxy uses its own aliases, such as elevenlabs/music_v2; the providers use music_v2. In direct mode mediagen drops an openai/ or elevenlabs/ prefix for you.
- Model lists. ElevenLabs itself lists only speech models, so in direct mode its music and sound models work without being listed.
- Permissions. A restricted ElevenLabs key needs models_read for the doctor, and the matching feature for each generation.
- Accounting. Only the proxy returns an accounting_id.

# Reading the doctor's result
- reachable fails: the address, DNS, network or certificate is the problem, not the key.
- key fails with op_not_authorized: 1Password is waiting for a person to approve the prompt. An agent cannot do that.
- key fails with missing_key: the variable isn't set in this process. MCP clients don't read your shell's startup files.
- key fails with invalid_api_key: the server was reached and refused the key. Check that the kind of key matches the mode.
- model for TOOL warns: the key works, but has no model for that tool.
`

const payloads = `
Every tool takes one JSON object. There are five ways to give it, and they combine.

    mediagen sfx '{"text":"coin pickup","duration_seconds":0.6}'  # inline JSON
    mediagen music payload.json  # a file
    generate-plan | mediagen music -  # stdin
    mediagen image "a tavern sign at dusk"  # plain text: the prompt or text field
    mediagen image -p '{"prompt":"a tavern sign"}' --set size=1536x1024  # flags

# What wins
PAYLOAD is read first, then -p is merged over it, then each --set. Later values replace earlier ones.

# --set values
The value is read as JSON when it can be, otherwise as text. Dots reach into nested objects.

    --set n=2  # a number
    --set loop=true  # a boolean
    --set 'prompt=a red fox'  # text; quote it when it has spaces
    --set seed='"42"'  # the text "42", not the number
    --set voice_settings.speed=1.1  # nested
    --set 'images=["a.png","b.png"]'  # a list

# Checking without sending
    mediagen music payload.json --dry-run

It prints the merged payload, or every problem found in it. It needs no key and sends nothing.

# Finding the fields
    mediagen help music  # to read
    mediagen help music --json  # as data, under payload_fields
    mediagen schema music  # the JSON Schema itself

A field the API has but mediagen doesn't know goes inside "extra", and is sent as it is. Defaults in the help are the API's own: a field you leave out is not sent.
`

const output = `
# Files
Files are written to $MEDIAGEN_OUTPUT_DIR (default ~/mediagen), or to --out DIR for one run. The payload fields output_subdir and output_name choose the subdirectory and the file name without extension. The default name is a timestamp plus a few words of the prompt. Nothing is ever overwritten: a number is added instead.

Next to each file is a sidecar with the same name and .json: the tool, the request as sent, and what the server said about it. Use it to repeat or vary a result.

# Text output
Results go to stdout, and progress and errors to stderr. Colour is used on a terminal only. NO_COLOR, FORCE_COLOR and --color auto|always|never change that.

# JSON output
--json works with every command. Stdout then holds exactly one JSON document, whether the command worked or not. It is one line when piped, and indented and coloured on a terminal.

A generation that worked:

    {"files":[{"path":"/abs/coin.mp3","mime_type":"audio/mpeg","bytes":17179,"sidecar":"/abs/coin.json"}],"meta":{"proxy_model":"..."}}

Anything that failed, with a non-zero exit code:

    {"error":{"code":"invalid_payload","message":"...","details":{},"likely_causes":[],"next_steps":[],"help":"...","exit_code":2}}

The file paths of a run, for a script:

    mediagen sfx payload.json --json | jq -r '.files[].path'
`

const errorsTopic = `
An error says what failed, the facts known at the time, the likely causes, what to try next, and which help to read. It goes to stderr as text, or to stdout as {"error": {...}} with --json. MCP clients get the same content.

# Exit codes
- 0: it worked.
- 1: something local failed, such as saving the file. Check whether the generation was made before repeating it.
- 2: the command, a flag or the payload is wrong. Nothing was sent.
- 3: a setting or credential is missing or unusable. No generation was sent.
- 4: the server answered with an error.
- 5: the server could not be reached, or took too long.
- 130: interrupted with Ctrl-C.

# Codes worth handling
- invalid_payload: details.problems lists every bad field with what is accepted.
- missing_key: no credential is set for this mode.
- op_not_authorized: 1Password needs a person to approve the prompt.
- invalid_api_key: the server refused the key (HTTP 401).
- model_not_found: details.models_for_this_tool lists names that would work.
- payment_required, budget_exceeded, quota_exceeded, insufficient_quota: out of money or credits. Retrying won't help.
- rate_limited, rate_limit_exceeded: wait for details.retry_after seconds if given, then retry.
- timeout: the generation may still have finished and been billed. Raise MEDIAGEN_TIMEOUT.
- dns_failed, connection_refused, tls_failed, network_error: the address or the network.
- cannot_write_output: the generation was made, but the file could not be saved.

When the server sends its own code, mediagen passes it on, so others are possible. details.response_body has the server's full answer, and details.request_id identifies the request in the server's logs.

# When in doubt
    mediagen doctor
`

const mcpSetup = `
mediagen serves every tool over MCP on stdin and stdout. Tools, fields, examples and errors are the same as on the command line.

# Claude Code
    claude mcp add mediagen -e MEDIAGEN_PROXY_KEY=op://vault/item/field -- mediagen mcp

# Any other client
    {
      "mcpServers": {
        "mediagen": {
          "command": "/full/path/to/mediagen",
          "args": ["mcp"],
          "env": {"MEDIAGEN_PROXY_KEY": "op://vault/item/field", "MEDIAGEN_OUTPUT_DIR": "~/mediagen"}
        }
      }
    }

MCP clients don't read your shell's startup files, so every setting must be in env. Use a full path for the command, and make sure op is on the client's PATH if you use 1Password references.

# Test it
From the client, call check_connection: it is free and says what to fix. From a shell:

    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | mediagen mcp

# Direct mode
    claude mcp add mediagen -e MEDIAGEN_MODE=direct -e MEDIAGEN_OPENAI_KEY=op://vault/openai/credential -e MEDIAGEN_ELEVENLABS_KEY=op://vault/elevenlabs/credential -- mediagen mcp
`

func environmentText() string {
	var b strings.Builder
	b.WriteString("\nEvery setting is an environment variable. Keys, and the proxy URL, may be 1Password references (op://vault/item/field); they are read with `op read` the first time they are needed. `mediagen config` shows the values in effect.\n")
	group := func(title, mode string) {
		fmt.Fprintf(&b, "\n# %s\n", title)
		for _, v := range config.Vars {
			if v.Mode != mode {
				continue
			}
			fmt.Fprintf(&b, "- `%s`: %s.", v.Name, v.Description)
			if v.Default != "" {
				fmt.Fprintf(&b, " Default: %s.", v.Default)
			}
			if f := config.Fallbacks(v.Name); len(f) > 0 {
				fmt.Fprintf(&b, " Also read from %s.", strings.Join(f, ", then "))
			}
			b.WriteByte('\n')
		}
	}
	group("Both modes", "")
	group("Proxy mode", config.ModeProxy)
	group("Direct mode", config.ModeDirect)
	b.WriteString("\n# Colour\n- `NO_COLOR`: any value turns colour off.\n- `FORCE_COLOR`: any value but 0 turns it on, even when piped.\n")
	return b.String()
}
