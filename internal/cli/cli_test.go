package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		"GEMINI_API_KEY", "GOOGLE_API_KEY", "MEDIAGEN_GOOGLE_API_KEY", "MEDIAGEN_GOOGLE_BASE_URL", "MEDIAGEN_GOOGLE_IMAGE_MODEL", "MEDIAGEN_GOOGLE_UPSCALE_MODEL",
		"MEDIAGEN_IMAGE_MODEL", "MEDIAGEN_SFX_MODEL", "MEDIAGEN_MUSIC_MODEL", "MEDIAGEN_SPEECH_MODEL", "ELEVENLABS_SFX_MODEL", "ELEVENLABS_MUSIC_MODEL"} {
		t.Setenv(k, "")
	}
	t.Setenv("MEDIAGEN_OUTPUT_DIR", t.TempDir())
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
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
	t.Setenv("MEDIAGEN_MODE", "proxy")
	t.Setenv("MEDIAGEN_PROXY_URL", "http://127.0.0.1:1")
	_, errOut, code := run(t, "sfx", "boom")
	if code != 4 || !strings.Contains(errOut, "MEDIAGEN_PROXY_KEY") {
		t.Errorf("code %d:\n%s", code, errOut)
	}
}

func TestMissingProxyURLExplains(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_MODE", "proxy")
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
	t.Setenv("MEDIAGEN_MODE", "proxy")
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
	t.Setenv("ELEVENLABS_API_KEY", "x")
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

func TestProxyModeIsNeverAutomatic(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_URL", "https://proxy.example.com")
	t.Setenv("MEDIAGEN_PROXY_KEY", "k")
	out, _, _ := run(t, "config", "--json")
	if !strings.Contains(out, `"mode":"direct"`) {
		t.Errorf("proxy settings alone must not switch to proxy: %s", out)
	}
}

func TestDoctorFailsWithNoKeys(t *testing.T) {
	cleanEnv(t)
	out, _, code := run(t, "doctor", "--json")
	if code != 4 || !strings.Contains(out, `"ok":false`) {
		t.Errorf("doctor with no keys: code %d %s", code, out)
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIAGEN_CONFIG", path)
	return path
}

func TestDirectIsDefault(t *testing.T) {
	cleanEnv(t)
	out, _, code := run(t, "config", "--json")
	if code != 0 || !strings.Contains(out, `"mode":"direct"`) {
		t.Errorf("code %d: %s", code, out)
	}
	_, errOut, code := run(t, "sfx", "boom")
	if code != 4 || !strings.Contains(errOut, "MEDIAGEN_ELEVENLABS_API_KEY") {
		t.Errorf("missing direct key: code %d:\n%s", code, errOut)
	}
}

func TestConfigFile(t *testing.T) {
	cleanEnv(t)
	writeConfig(t, "mode = \"proxy\"\ntimeout = \"42s\"\n[proxy]\nurl = \"https://proxy.example.com/v1\"\nkey = \"abcdefghijklmnopqrstuvwxyz\"\n[models]\nsfx = \"my-sfx\"\n")
	out, _, code := run(t, "config", "--json")
	var v struct {
		Mode       string `json:"mode"`
		ModeReason string `json:"mode_reason"`
		Timeout    string `json:"timeout"`
		Variables  []struct{ Name, Value, Source string }
		Routes     map[string]map[string]string
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("code %d: %s", code, out)
	}
	if v.Mode != "proxy" || v.ModeReason != "config file (mode)" || v.Timeout != "42s" {
		t.Errorf("mode/timeout from file: %+v", v)
	}
	if !strings.HasPrefix(v.Routes["sound_effect"]["url"], "https://proxy.example.com/v1/") {
		t.Errorf("route: %v", v.Routes["sound_effect"])
	}
	for _, e := range v.Variables {
		if e.Name == "MEDIAGEN_PROXY_KEY" && (strings.Contains(e.Value, "ghijklmnop") || e.Source != "config file (proxy.key)") {
			t.Errorf("key not masked or wrong source: %+v", e)
		}
	}
	out, _, _ = run(t, "sfx", "boom", "--dry-run", "--json")
	if !strings.Contains(out, "my-sfx") {
		t.Errorf("model from file not used: %s", out)
	}
	// environment beats the file, the flag beats both
	t.Setenv("MEDIAGEN_MODE", "direct")
	out, _, _ = run(t, "config", "--json")
	if !strings.Contains(out, `"mode":"direct"`) {
		t.Errorf("env should override file: %s", out)
	}
	out, _, _ = run(t, "config", "--json", "--mode", "proxy")
	if !strings.Contains(out, `"mode":"proxy"`) {
		t.Errorf("flag should override env: %s", out)
	}
}

func TestConfigFileErrors(t *testing.T) {
	cleanEnv(t)
	writeConfig(t, "[proxy]\nurll = \"x\"\n")
	_, errOut, code := run(t, "config")
	if code != 4 || !strings.Contains(errOut, "proxy.urll") || !strings.Contains(errOut, "proxy.url") {
		t.Errorf("unknown key: code %d:\n%s", code, errOut)
	}
	writeConfig(t, "mode = \n")
	_, errOut, code = run(t, "config")
	if code != 4 || !strings.Contains(errOut, "TOML") {
		t.Errorf("bad toml: code %d:\n%s", code, errOut)
	}
}

func TestConfigInitAndPath(t *testing.T) {
	cleanEnv(t)
	path := filepath.Join(t.TempDir(), "sub", "config.toml")
	t.Setenv("MEDIAGEN_CONFIG", path)
	out, _, code := run(t, "config", "path")
	if code != 0 || strings.TrimSpace(out) != path {
		t.Errorf("path: %d %q", code, out)
	}
	if _, _, code = run(t, "config", "init", "--mode", "proxy"); code != 0 {
		t.Fatalf("init: %d", code)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("init file: %v %v", err, st)
	}
	out, _, _ = run(t, "config", "--json")
	if !strings.Contains(out, `"mode":"proxy"`) {
		t.Errorf("template mode not applied: %s", out)
	}
	if _, errOut, code := run(t, "config", "init"); code == 0 || !strings.Contains(errOut, "--force") {
		t.Errorf("init should refuse to overwrite: %d %s", code, errOut)
	}
	if _, _, code := run(t, "config", "init", "--force"); code != 0 {
		t.Errorf("init --force: %d", code)
	}
}

func TestKeyFile(t *testing.T) {
	cleanEnv(t)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "proxy.key")
	if err := os.WriteFile(keyPath, []byte("from-file-key-1234567890\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, "mode = \"proxy\"\n[proxy]\nurl = \"https://proxy.example.com\"\nkey_file = \""+keyPath+"\"\n")
	out, _, code := run(t, "config", "--json")
	if code != 0 || !strings.Contains(out, "key file "+keyPath) || strings.Contains(out, "from-file-key-1234567890") {
		t.Errorf("key_file: code %d %s", code, out)
	}
	// a key set directly in the environment wins over the key file
	t.Setenv("MEDIAGEN_PROXY_KEY", "env-key")
	out, _, _ = run(t, "config", "--json")
	if !strings.Contains(out, `"source":"MEDIAGEN_PROXY_KEY"`) {
		t.Errorf("env key should win: %s", out)
	}
	// a missing key file is a config error naming the file
	t.Setenv("MEDIAGEN_PROXY_KEY", "")
	t.Setenv("MEDIAGEN_PROXY_KEY_FILE", filepath.Join(dir, "nope.key"))
	_, errOut, code := run(t, "sfx", "boom")
	if code != 4 || !strings.Contains(errOut, "nope.key") {
		t.Errorf("missing key file: code %d\n%s", code, errOut)
	}
}

func TestListVoices(t *testing.T) {
	var path, auth string
	var query map[string][]string
	body, contentType := "", "application/json"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.Query()
		auth = r.Header.Get("xi-api-key") + r.Header.Get("Authorization")
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	const page = `{"voices":[{"voice_id":"Voice123","name":"George","labels":{"accent":"british"},"samples":[{"sample_id":"s1"}]}],"has_more":true,"next_page_token":"tok","total_count":12}`
	direct := func(t *testing.T) {
		cleanEnv(t)
		t.Setenv("ELEVENLABS_API_KEY", "el-key")
		t.Setenv("MEDIAGEN_ELEVENLABS_BASE_URL", srv.URL+"/v1")
	}
	proxy := func(t *testing.T) {
		cleanEnv(t)
		t.Setenv("MEDIAGEN_MODE", "proxy")
		t.Setenv("MEDIAGEN_PROXY_URL", srv.URL)
		t.Setenv("MEDIAGEN_PROXY_KEY", "app-key")
	}

	t.Run("direct", func(t *testing.T) {
		direct(t)
		body = page
		out, errOut, code := run(t, "voices", "narrator", "--set", "accent=british", "--set", `language=["en","fr"]`, "--set", "page_size=5", "--model", "narrator", "--json")
		if code != 0 || path != "/v2/voices" || auth != "el-key" {
			t.Fatalf("code %d path %q auth %q: %s", code, path, auth, errOut)
		}
		if query["search"][0] != "narrator" || query["accent"][0] != "british" || len(query["language"]) != 2 || query["page_size"][0] != "5" || query["model"] != nil {
			t.Errorf("query %v", query)
		}
		for _, want := range []string{`"voice_id":"Voice123"`, `"accent":"british"`, `"next_page_token":"tok"`, "more voices match"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "sample") {
			t.Errorf("samples not dropped:\n%s", out)
		}
	})
	t.Run("proxy", func(t *testing.T) {
		proxy(t)
		body = page
		if _, errOut, code := run(t, "voices"); code != 0 || auth != "Bearer app-key" || len(query) != 0 {
			t.Errorf("code %d auth %q query %v: %s", code, auth, query, errOut)
		}
		t.Setenv("MEDIAGEN_SPEECH_MODEL", "narrator")
		run(t, "voices")
		if query["model"] == nil || query["model"][0] != "narrator" {
			t.Errorf("the configured speech model was not sent: %v", query)
		}
		run(t, "voices", "--model", "other")
		if query["model"] == nil || query["model"][0] != "other" {
			t.Errorf("--model was not sent: %v", query)
		}
	})
	t.Run("no match", func(t *testing.T) {
		direct(t)
		body = `{"voices":[],"has_more":false,"next_page_token":null,"total_count":0}`
		if out, _, code := run(t, "voices", "zzz", "--json"); code != 0 || !strings.Contains(out, "no voices matched") {
			t.Errorf("code %d: %s", code, out)
		}
	})
	t.Run("old proxy", func(t *testing.T) {
		proxy(t)
		body, contentType = "<!doctype html>", "text/html"
		if _, errOut, code := run(t, "voices"); code == 0 || !strings.Contains(errOut, "predates GET /v2/voices") {
			t.Errorf("code %d: %s", code, errOut)
		}
	})
}

func TestDoctorAndModelsWithGoogle(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" || r.URL.Query().Get("pageSize") == "" || r.Header.Get("x-goog-api-key") != "g-key" {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"code":400,"message":"API key not valid.","status":"INVALID_ARGUMENT"}}`)
			return
		}
		io.WriteString(w, `{"models":[{"name":"models/gemini-nano-banana-3"},{"name":"models/gemini-3-pro-image"},{"name":"models/gemini-4-argon"}]}`)
	}))
	defer srv.Close()
	t.Setenv("MEDIAGEN_GOOGLE_BASE_URL", srv.URL)
	t.Setenv("GOOGLE_API_KEY", "g-key") // alone it is enough
	out, _, code := run(t, "doctor", "--json")
	if code != 0 || !strings.Contains(out, "google accepted the key") || !strings.Contains(out, "google_image_generate → gemini-nano-banana-3") {
		t.Errorf("doctor: code %d %s", code, out)
	}
	out, _, _ = run(t, "models", "--json")
	if !strings.Contains(out, `"google/gemini-3-pro-image"`) || strings.Contains(out, "argon") {
		t.Errorf("models: %s", out)
	}
	t.Setenv("GEMINI_API_KEY", "wrong")
	if out, _, code = run(t, "doctor", "--json"); code != 5 {
		t.Errorf("doctor with a bad key: code %d %s", code, out)
	}
	if out, errOut, code := run(t, "gimage", "a fox", "--set", "image_size=512", "--dry-run", "--json"); code != 0 {
		t.Errorf("--set image_size=512: code %d %s %s", code, out, errOut)
	}
}
