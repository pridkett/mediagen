// Package elevenlabs adds ElevenLabs music, sound effects and speech, called
// (directly, or through a simple-llm-proxy). The proxy takes ElevenLabs' own paths and bodies,
// with a proxy alias in "model" instead of "model_id".
package elevenlabs

import (
	"context"
	_ "embed"
	"net/url"
	"strings"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

//go:embed schemas/sound_effect.json
var sfxSchema []byte

//go:embed schemas/music_compose.json
var musicSchema []byte

//go:embed schemas/speech.json
var speechSchema []byte

func contains(subs ...string) func(string) bool {
	return func(m string) bool {
		m = strings.ToLower(m)
		for _, s := range subs {
			if strings.Contains(m, s) {
				return true
			}
		}
		return false
	}
}

// isSpeechModel accepts ElevenLabs TTS model ids (eleven_v3, eleven_v4,
// eleven_multilingual_v2, eleven_flash_v2_5, eleven_turbo_v2_5) and aliases
// that say what they are ("tts", "narrator"). Words like "flash" alone also
// name chat models, so they only count after an "eleven" prefix.
func isSpeechModel(m string) bool {
	m = strings.ToLower(m)
	if strings.Contains(m, "tts") || strings.Contains(m, "narrat") {
		return true
	}
	i := strings.Index(m, "eleven_")
	if i < 0 {
		return false
	}
	rest := m[i+len("eleven_"):]
	for _, p := range []string{"v3", "v4", "multilingual", "flash", "turbo"} {
		if strings.HasPrefix(rest, p) {
			return true
		}
	}
	return false
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "sound_effect",
		Title: "Generate sound effect (ElevenLabs)",
		Description: "Generate a sound effect (0.5-30 s) from a text description with ElevenLabs " +
			"(directly, or through a simple-llm-proxy). Good for UI blips, foley, impacts, creatures and loopable ambiences (loop: true). " +
			"The audio file is written to the output directory with a JSON sidecar; the result gives the path.",
		Aliases:  []string{"sfx"},
		Provider: upstream.ElevenLabs,
		Endpoint: "POST /v1/sound-generation",
		Schema:   sfxSchema,
		Output:   "One audio file (mp3 unless output_format says otherwise) plus a .json sidecar.",
		Examples: []tool.Example{
			{Title: "A short UI sound", Args: `{"text":"retro 8-bit coin pickup, bright","duration_seconds":0.6}`},
			{Title: "A seamless ambience loop", Args: `{"text":"rain on a tavern roof, distant thunder, crackling fireplace","duration_seconds":20,"loop":true,"output_format":"opus_48000_64","output_subdir":"ambience"}`},
		},
		Model: &tool.ModelSpec{Env: "MEDIAGEN_SFX_MODEL", Hint: "Use an ElevenLabs sound alias such as elevenlabs/eleven_text_to_sound_v3.", Match: contains("sound", "sfx"),
			DirectDefault: "eleven_text_to_sound_v3", DirectChoices: []string{"eleven_text_to_sound_v3", "eleven_text_to_sound_v2"}},
		WritesFiles: true,
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			return call(ctx, env, args, "sound_effect", "/v1/sound-generation", args.String("text"))
		},
	})
	tool.Register(&tool.Tool{
		Name:  "music_compose",
		Title: "Compose music (ElevenLabs)",
		Description: "Compose music (3 s to 10 min) with ElevenLabs (directly, or through a simple-llm-proxy), from a prompt or from " +
			"a section-by-section composition_plan (music_v2+). Use force_instrumental for game/background music. " +
			"Long pieces can take a few minutes. The file is written to the output directory; the result gives the " +
			"path and song_id.",
		Aliases:  []string{"music"},
		Provider: upstream.ElevenLabs,
		Endpoint: "POST /v1/music",
		Schema:   musicSchema,
		Output:   "One audio file plus a .json sidecar; meta.song_id identifies the song for later conditioning.",
		Examples: []tool.Example{
			{Title: "Instrumental loop from a prompt", Args: `{"prompt":"slow dark-fantasy tavern loop, lute and hurdy-gurdy, 80 BPM, warm and smoky","music_length_ms":60000,"force_instrumental":true,"output_format":"opus_48000_64"}`},
			{Title: "Two-section composition plan", Args: `{"composition_plan":{"chunks":[{"text":"[Intro]","duration_ms":8000,"positive_styles":["chiptune","8-bit","heroic","fast","major key","NES"]},{"text":"[Main theme] {full band}","duration_ms":20000,"positive_styles":["triumphant","driving bass"]}]}}`},
		},
		Check: func(args tool.Args) error {
			_, p := args["prompt"]
			_, c := args["composition_plan"]
			switch {
			case p && c:
				return errs.New(errs.Validation, "give prompt OR composition_plan, not both").
					Hint("use prompt (with music_length_ms, force_instrumental) for a described piece").
					Hint("use composition_plan (chunks with durations and styles) for section-by-section control")
			case !p && !c:
				return errs.New(errs.Validation, "music_compose needs a prompt or a composition_plan")
			case c && (args.Has("music_length_ms") || args.Has("force_instrumental")):
				return errs.New(errs.Validation, "music_length_ms and force_instrumental only work with prompt").
					Hint("with composition_plan, set each chunk's duration_ms and put \"instrumental\" in positive_styles")
			case p && args.Has("seed"):
				return errs.New(errs.Validation, "seed only works with composition_plan, not with prompt")
			}
			return nil
		},
		Model: &tool.ModelSpec{Env: "MEDIAGEN_MUSIC_MODEL", Hint: "Use an ElevenLabs music alias such as elevenlabs/music_v2_5.", Match: contains("music"),
			DirectDefault: "music_v2", DirectChoices: []string{"music_v2_5", "music_v2", "music_v1"}},
		WritesFiles: true,
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			hint := args.String("prompt")
			if hint == "" {
				hint = "composition"
			}
			return call(ctx, env, args, "music_compose", "/v1/music", hint)
		},
	})
	tool.Register(&tool.Tool{
		Name:  "speech",
		Title: "Text to speech (ElevenLabs)",
		Description: "Speak text in an ElevenLabs voice (directly, or through a simple-llm-proxy) (narration, NPC barks, announcer " +
			"lines). Needs a voice_id; call list_voices to find one. The file is written to the output directory; the result gives the path.",
		Aliases:  []string{"tts", "say"},
		Provider: upstream.ElevenLabs,
		Endpoint: "POST /v1/text-to-speech/{voice_id}",
		Schema:   speechSchema,
		Output:   "One audio file plus a .json sidecar.",
		Examples: []tool.Example{
			{Title: "A narrator line", Args: `{"text":"Welcome back, traveller. The realm has missed you.","voice_id":"JBFqnCBsd6RMkjVDRZzb"}`},
			{Title: "Slower, steadier delivery", Args: `{"text":"[whispers] Do not trust the keeper.","voice_id":"JBFqnCBsd6RMkjVDRZzb","voice_settings":{"stability":0.7,"speed":0.9}}`},
		},
		Model: &tool.ModelSpec{Env: "MEDIAGEN_SPEECH_MODEL", Hint: "Use an ElevenLabs text-to-speech alias (e.g. one for eleven_v3 or eleven_multilingual_v2).", Match: isSpeechModel,
			DirectDefault: "eleven_multilingual_v2", DirectChoices: []string{"eleven_v3", "eleven_multilingual_v2", "eleven_flash_v2_5", "eleven_turbo_v2_5"}},
		WritesFiles: true,
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			path := "/v1/text-to-speech/" + url.PathEscape(args.String("voice_id"))
			return call(ctx, env, args, "speech", path, args.String("text"))
		},
	})
}

func call(ctx context.Context, env *tool.Env, args tool.Args, name, path, hint string) (*tool.Result, error) {
	body := args.Without("output_name", "output_subdir", "output_format", "extra", "voice_id")
	if env.Upstream.Direct() {
		// ElevenLabs itself names the model model_id; the proxy takes "model".
		body["model_id"] = body["model"]
		delete(body, "model")
	}
	if extra, ok := args["extra"].(map[string]any); ok {
		for k, v := range extra {
			body[k] = v
		}
	}
	var q url.Values
	format := args.String("output_format")
	if format != "" && format != "auto" {
		q = url.Values{"output_format": {format}}
	}
	resp, err := env.Upstream.PostJSON(ctx, upstream.ElevenLabs, name, path, q, body)
	if err != nil {
		return nil, err
	}
	meta := map[string]any{"mode": env.Upstream.Mode(), "model": args.String("model")}
	if format != "" {
		meta["output_format"] = format
	}
	for key, h := range map[string]string{
		"accounting_id":  "X-LLM-Accounting-ID",
		"character_cost": "Character-Cost",
		"song_id":        "Song-Id",
		"request_id":     "Request-Id",
	} {
		if v := resp.Header.Get(h); v != "" {
			meta[key] = v
		}
	}
	mime := audioMIME(resp, format)
	side := map[string]any{"tool": name, "request": args.Without("output_name", "output_subdir"), "response": meta}
	f, err := env.Save(args, hint, extFor(mime, format), 0, resp.Body, mime, side)
	if err != nil {
		return nil, err
	}
	return &tool.Result{Files: []tool.File{f}, Meta: meta}, nil
}

// audioMIME trusts the response, falling back to the requested format.
func audioMIME(resp *upstream.Response, format string) string {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.ContentType, ";", 2)[0]))
	if strings.HasPrefix(ct, "audio/") {
		return ct
	}
	switch {
	case strings.HasPrefix(format, "opus"):
		return "audio/ogg"
	case strings.HasPrefix(format, "wav"):
		return "audio/wav"
	case strings.HasPrefix(format, "pcm"):
		return "audio/pcm"
	case strings.HasPrefix(format, "ulaw"), strings.HasPrefix(format, "alaw"):
		return "audio/basic"
	}
	return "audio/mpeg"
}

// extFor prefers the requested format (pcm/ulaw/alaw responses are often
// served as a generic type).
func extFor(mime, format string) string {
	switch {
	case strings.HasPrefix(format, "pcm"):
		return ".pcm"
	case strings.HasPrefix(format, "ulaw"):
		return ".ulaw"
	case strings.HasPrefix(format, "alaw"):
		return ".alaw"
	case strings.HasPrefix(format, "wav"):
		return ".wav"
	case strings.HasPrefix(format, "opus"):
		return ".opus"
	case strings.HasPrefix(format, "mp3"):
		return ".mp3"
	}
	return tool.ExtForMIME(mime)
}
