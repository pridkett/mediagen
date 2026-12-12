// Package elevenlabs adds ElevenLabs music, sound effects and speech, called
// through simple-llm-proxy or directly. The proxy takes ElevenLabs' own paths
// and bodies, with a proxy alias in "model" instead of "model_id".
package elevenlabs

import (
	"context"
	_ "embed"
	"net/url"
	"strings"

	"github.com/pridkett/mediagen/internal/api"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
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
		Description: "Generate a sound effect (0.5-30 s) from a text description with ElevenLabs through " +
			"simple-llm-proxy. Good for UI blips, foley, impacts, creatures and loopable ambiences (loop: true). " +
			"The audio file is written to the output directory with a JSON sidecar; the result gives the path.",
		Aliases: []string{"sfx"},
		Schema:  sfxSchema,
		Examples: []tool.Example{
			{Note: "a short UI sound (the cheapest test of a working setup)", Payload: `{"text":"coin pickup, retro 8-bit","duration_seconds":0.6}`},
			{Note: "a seamless background loop, as small Opus", Payload: `{"text":"rain on a tin roof, distant thunder","duration_seconds":20,"loop":true,"output_format":"opus_48000_96"}`},
			{Note: "a named file in a subdirectory, following the prompt closely", Payload: `{"text":"heavy wooden tavern door creaks open","prompt_influence":0.7,"output_subdir":"tavern","output_name":"door-open"}`},
		},
		Model:       &tool.ModelSpec{Provider: config.ElevenLabs, Direct: "eleven_text_to_sound_v3", Env: "MEDIAGEN_SFX_MODEL", Hint: "Use an ElevenLabs sound alias such as elevenlabs/eleven_text_to_sound_v3.", Match: contains("sound", "sfx")},
		WritesFiles: true,
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			return call(ctx, env, args, "sound_effect", "/v1/sound-generation", args.String("text"))
		},
	})
	tool.Register(&tool.Tool{
		Name:  "music_compose",
		Title: "Compose music (ElevenLabs)",
		Description: "Compose music (3 s to 10 min) with ElevenLabs through simple-llm-proxy, from a prompt or from " +
			"a section-by-section composition_plan (music_v2+). Use force_instrumental for game/background music. " +
			"Long pieces can take a few minutes. The file is written to the output directory; the result gives the " +
			"path and song_id.",
		Aliases: []string{"music"},
		Schema:  musicSchema,
		Check:   checkMusic,
		Examples: []tool.Example{
			{Note: "a 30 second instrumental", Payload: `{"prompt":"slow dark-fantasy tavern loop, lute and hurdy-gurdy, 80 BPM, warm and smoky","music_length_ms":30000,"force_instrumental":true}`},
			{Note: "section by section, with a composition plan", Payload: `{"composition_plan":{"chunks":[{"text":"[Intro]","duration_ms":8000,"positive_styles":["chiptune","120 BPM","square-wave arpeggio","bright","1980s arcade","clean mix"]},{"text":"[Main Theme]","duration_ms":16000,"positive_styles":["driving bass","heroic melody"],"negative_styles":["vocals"]}]}}`},
		},
		Model:       &tool.ModelSpec{Provider: config.ElevenLabs, Direct: "music_v2", Env: "MEDIAGEN_MUSIC_MODEL", Hint: "Use an ElevenLabs music alias such as elevenlabs/music_v2_5.", Match: contains("music")},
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
		Description: "Speak text in an ElevenLabs voice through simple-llm-proxy (narration, NPC barks, announcer " +
			"lines). Needs a voice_id. The file is written to the output directory; the result gives the path.",
		Aliases: []string{"tts", "say"},
		Schema:  speechSchema,
		Examples: []tool.Example{
			{Note: "one line in a given voice", Payload: `{"text":"Welcome back, traveller.","voice_id":"JBFqnCBsd6RMkjVDRZzb"}`},
			{Note: "slower and steadier, with the sound of a phone line", Payload: `{"text":"This is Sysop Control. Please hold.","voice_id":"JBFqnCBsd6RMkjVDRZzb","voice_settings":{"stability":0.8,"speed":0.9},"audio_effects":{"filter_preset_id":"phone"}}`},
		},
		Model:       &tool.ModelSpec{Provider: config.ElevenLabs, Direct: "eleven_v4", Env: "MEDIAGEN_SPEECH_MODEL", Hint: "Use an ElevenLabs text-to-speech alias (e.g. one for eleven_v3 or eleven_multilingual_v2).", Match: isSpeechModel},
		WritesFiles: true,
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			path := "/v1/text-to-speech/" + url.PathEscape(args.String("voice_id"))
			return call(ctx, env, args, "speech", path, args.String("text"))
		},
	})
}

func checkMusic(args tool.Args) error {
	p, c := args.Has("prompt"), args.Has("composition_plan")
	if p != c {
		return nil
	}
	got := "neither was given"
	if p {
		got = "both were given"
	}
	return &diag.Error{Code: "invalid_payload", Message: "music_compose needs exactly one of prompt or composition_plan; " + got + " (nothing was sent)",
		Details: map[string]any{"tool": "music_compose"},
		Fixes: []string{"Use prompt to describe a whole piece in words: mediagen music '{\"prompt\":\"lofi chiptune\",\"music_length_ms\":30000}'",
			"Use composition_plan to set each section's style, lyrics and length."},
		Help: "mediagen help music", Exit: diag.ExitUsage}
}

func call(ctx context.Context, env *tool.Env, args tool.Args, name, path, hint string) (*tool.Result, error) {
	body := args.Without("output_name", "output_subdir", "output_format", "extra", "voice_id")
	if extra, ok := args["extra"].(map[string]any); ok {
		for k, v := range extra {
			body[k] = v
		}
	}
	client := env.API(config.ElevenLabs)
	if client.Endpoint().Direct() {
		body["model_id"] = body["model"]
		delete(body, "model")
	}
	var q url.Values
	format := args.String("output_format")
	if format != "" && format != "auto" {
		q = url.Values{"output_format": {format}}
	}
	resp, err := client.PostJSON(ctx, path, q, body)
	if err != nil {
		return nil, err
	}
	meta := map[string]any{"via": client.Endpoint().Name, "proxy_model": args.String("model")}
	if client.Endpoint().Direct() {
		delete(meta, "proxy_model")
		meta["model"] = args.String("model")
	}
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
func audioMIME(resp *api.Response, format string) string {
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
