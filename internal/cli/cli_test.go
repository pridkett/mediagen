package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	_ "github.com/pridkett/mediagen/internal/providers/all"
	"github.com/pridkett/mediagen/internal/tool"
)

// run executes the CLI and captures stdout, stderr and the exit code.
func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	done := make(chan [2]string)
	go func() {
		a, _ := io.ReadAll(ro)
		b, _ := io.ReadAll(re)
		done <- [2]string{string(a), string(b)}
	}()
	code = Main(args, "test")
	wo.Close()
	we.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	out := <-done
	return out[0], out[1], code
}

func cleanEnv(t *testing.T) {
	for _, k := range []string{"MEDIAGEN_PROXY_KEY", "SIMPLE_LLM_PROXY_KEY", "ELEVENLABS_PROXY_KEY", "MEDIAGEN_PROXY_URL", "SIMPLE_LLM_PROXY_URL", "ELEVENLABS_PROXY_URL",
		"OPENAI_API_KEY", "MEDIAGEN_OPENAI_API_KEY", "ELEVENLABS_API_KEY", "MEDIAGEN_ELEVENLABS_API_KEY", "MEDIAGEN_MODE",
		"MEDIAGEN_OPENAI_BASE_URL", "OPENAI_BASE_URL", "MEDIAGEN_ELEVENLABS_BASE_URL",
		"MEDIAGEN_IMAGE_MODEL", "MEDIAGEN_SFX_MODEL", "MEDIAGEN_MUSIC_MODEL", "MEDIAGEN_SPEECH_MODEL", "ELEVENLABS_SFX_MODEL", "ELEVENLABS_MUSIC_MODEL"} {
		t.Setenv(k, "")
	}
	t.Setenv("MEDIAGEN_OUTPUT_DIR", t.TempDir())
}

func TestEveryHelpWorks(t *testing.T) {
	cleanEnv(t)
	names := []string{""}
	for _, c := range commands {
		names = append(names, c.Name)
	}
	names = append(names, tool.Names()...)
	names = append(names, topicNames()...)
	for _, n := range names {
		args := []string{"help"}
		if n != "" {
			args = append(args, n)
		}
		out, errOut, code := run(t, args...)
		if code != 0 || len(out) < 100 {
			t.Errorf("help %s: code %d, %d bytes, stderr %s", n, code, len(out), errOut)
		}
		out, _, code = run(t, append(args, "--json")...)
		var v any
		if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
			t.Errorf("help %s --json: code %d, not JSON: %.200s", n, code, out)
		}
	}
	// --help on each command and tool
	for _, n := range append(commandNames(), tool.Names()...) {
		if out, _, code := run(t, n, "--help"); code != 0 || !strings.Contains(out, "USAGE") {
			t.Errorf("%s --help: code %d: %.200s", n, code, out)
		}
	}
}

func TestToolHelpListsEveryField(t *testing.T) {
	cleanEnv(t)
	for _, tl := range tool.All() {
		out, _, _ := run(t, "help", tl.Name)
		for _, f := range tl.PropertyOrder() {
			if !strings.Contains(out, f) {
				t.Errorf("help %s is missing field %s", tl.Name, f)
			}
		}
	}
}

func TestValidationErrorIsVerboseAndJSON(t *testing.T) {
	cleanEnv(t)
	_, errOut, code := run(t, "sfx", `{"txt":"x","duration_seconds":99}`)
	if code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
	for _, want := range []string{`did you mean "text"`, "above the maximum 30", "how to fix", "mediagen help sound_effect"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr missing %q:\n%s", want, errOut)
		}
	}
	out, _, code := run(t, "sfx", `{"txt":"x"}`, "--json")
	var v struct {
		Error struct {
			Kind  string   `json:"kind"`
			Hints []string `json:"hints"`
		} `json:"error"`
	}
	if code != 3 || json.Unmarshal([]byte(out), &v) != nil || v.Error.Kind != "validation" || len(v.Error.Hints) == 0 {
		t.Errorf("json error: code %d %s", code, out)
	}
}

func TestMissingKeyExplains(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_URL", "http://127.0.0.1:1")
	_, errOut, code := run(t, "sfx", "boom")
	if code != 4 || !strings.Contains(errOut, "MEDIAGEN_PROXY_KEY") {
		t.Errorf("code %d:\n%s", code, errOut)
	}
}

func TestMissingProxyURLExplains(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_KEY", "k")
	_, errOut, code := run(t, "sfx", "boom")
	if code != 4 || !strings.Contains(errOut, "MEDIAGEN_PROXY_URL") {
		t.Errorf("code %d:\n%s", code, errOut)
	}
}

func TestNoPrivateDefaults(t *testing.T) {
	cleanEnv(t)
	out, _, _ := run(t, "help", "--json")
	for _, bad := range []string{"op://", "1Password"} {
		if strings.Contains(out, bad) {
			t.Errorf("help mentions %q", bad)
		}
	}
}

func TestUnknownCommandSuggests(t *testing.T) {
	cleanEnv(t)
	_, errOut, code := run(t, "imgae")
	if code != 2 || !strings.Contains(errOut, "mediagen image") {
		t.Errorf("code %d:\n%s", code, errOut)
	}
}

func TestDirectModeElevenLabs(t *testing.T) {
	cleanEnv(t)
	var got map[string]any
	var hdr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Get("xi-api-key")
		json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3"))
	}))
	defer srv.Close()
	t.Setenv("ELEVENLABS_API_KEY", "el-key")
	t.Setenv("MEDIAGEN_MODE", "direct")
	t.Setenv("MEDIAGEN_ELEVENLABS_BASE_URL", srv.URL+"/v1")
	out, errOut, code := run(t, "sfx", "boom", "--json")
	if code != 0 {
		t.Fatalf("code %d: %s %s", code, out, errOut)
	}
	if hdr != "el-key" || got["model_id"] != "eleven_text_to_sound_v3" || got["model"] != nil {
		t.Errorf("direct request wrong: header %q body %v", hdr, got)
	}
	// proxy-style names are accepted in direct mode
	run(t, "sfx", "boom", "--model", "elevenlabs/eleven_text_to_sound_v2")
	if got["model_id"] != "eleven_text_to_sound_v2" {
		t.Errorf("prefix not stripped: %v", got)
	}
}

func TestDoctorJSON(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Write([]byte(`{"ok":true}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(401)
				w.Write([]byte(`{"error":{"message":"bad key"}}`))
				return
			}
			w.Write([]byte(`{"data":[{"id":"elevenlabs/music_v2"}]}`))
		}
	}))
	defer srv.Close()
	t.Setenv("MEDIAGEN_PROXY_URL", srv.URL)
	t.Setenv("MEDIAGEN_PROXY_KEY", "good")
	out, _, code := run(t, "doctor", "--json")
	var rep struct {
		OK     bool `json:"ok"`
		Checks []struct{ Step, Status string }
	}
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || !rep.OK {
		t.Errorf("doctor: code %d %s", code, out)
	}
	t.Setenv("MEDIAGEN_PROXY_KEY", "bad")
	out, _, code = run(t, "doctor", "--json")
	if code != 5 || !strings.Contains(out, "bad key") {
		t.Errorf("doctor with bad key: code %d %s", code, out)
	}
}

func TestMissingPayloadFileIsNotAPrompt(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_KEY", "x")
	t.Setenv("MEDIAGEN_SFX_MODEL", "elevenlabs/eleven_text_to_sound_v3")
	_, errOut, code := run(t, "sfx", "coin.json")
	if code != 8 || !strings.Contains(errOut, "does not exist") || !strings.Contains(errOut, "--set text=") {
		t.Errorf("code %d:\n%s", code, errOut)
	}
	// a one-word prompt without an extension is still a prompt
	out, _, code := run(t, "sfx", "boom", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"text":"boom"`) {
		t.Errorf("one-word prompt: code %d %s", code, out)
	}
}

func TestDirectModeIsNeverAutomatic(t *testing.T) {
	cleanEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk")
	out, _, _ := run(t, "config", "--json")
	if !strings.Contains(out, `"mode":"proxy"`) {
		t.Errorf("provider key alone must not switch to direct: %s", out)
	}
}
