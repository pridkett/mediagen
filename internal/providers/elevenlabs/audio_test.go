package elevenlabs

import "testing"

func TestIsSpeechModel(t *testing.T) {
	yes := []string{"elevenlabs/eleven_v3", "elevenlabs/eleven_multilingual_v2", "elevenlabs/eleven_flash_v2_5", "elevenlabs/eleven_turbo_v2_5", "narrator", "my-tts"}
	no := []string{"minimax/MiniMax-M3.1-Flash", "openrouter/google/gemini-3.8-flash", "elevenlabs/eleven_text_to_sound_v3", "elevenlabs/music_v2", "elevenlabs/eleven_voice_changer_v2", "elevenlabs/eleven_ttv_v3", "openai/gpt-6-luna"}
	for _, m := range yes {
		if !isSpeechModel(m) {
			t.Errorf("%s should be a speech model", m)
		}
	}
	for _, m := range no {
		if isSpeechModel(m) {
			t.Errorf("%s should not be a speech model", m)
		}
	}
}
