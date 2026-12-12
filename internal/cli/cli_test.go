package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pridkett/mediagen/internal/config"
	_ "github.com/pridkett/mediagen/internal/providers/all"
	"github.com/pridkett/mediagen/internal/tool"
)

// cleanEnv keeps the developer's own settings out of the tests.
func cleanEnv(t *testing.T) {
	for _, v := range config.Vars {
		t.Setenv(v.Name, "")
		for _, f := range config.Fallbacks(v.Name) {
			t.Setenv(f, "")
		}
	}
	for _, v := range []string{"NO_COLOR", "FORCE_COLOR"} {
		t.Setenv(v, "")
	}
	t.Setenv("MEDIAGEN_OUTPUT_DIR", t.TempDir())
}

func exec(stdin string, tty bool, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	a := &app{out: &stream{w: &out, tty: tty, color: tty, width: 80}, err: &stream{w: &errb, width: 80},
		stdin: strings.NewReader(stdin), version: "test"}
	code := a.main(context.Background(), args)
	return code, out.String(), errb.String()
}

func errorOf(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var v struct{ Error map[string]any }
	if err := json.Unmarshal([]byte(stdout), &v); err != nil || v.Error == nil {
		t.Fatalf("stdout is not one JSON error document: %v\n%s", err, stdout)
	}
	return v.Error
}

// Every command and topic has complete help, as text and as one JSON document.
func TestHelpIsComplete(t *testing.T) {
	cleanEnv(t)
	var names []string
	for _, c := range commands() {
		names = append(names, c.Name)
		if c.Summary == "" || c.Description == "" || c.Output == "" || c.Network == "" || len(c.Usage) == 0 || len(c.Examples) == 0 {
			t.Errorf("%s: incomplete help", c.Name)
		}
		code, out, _ := exec("", false, c.Name, "--help")
		if code != 0 || !strings.Contains(out, "Examples") {
			t.Errorf("%s --help: code %d", c.Name, code)
		}
	}
	for i, tp := range topics() {
		if topicNames()[i] != tp.Name {
			t.Errorf("topicNames()[%d] = %s, want %s", i, topicNames()[i], tp.Name)
		}
		names = append(names, tp.Name)
	}
	for _, n := range append(names, "all") {
		code, out, _ := exec("", false, "help", n, "--json")
		if code != 0 || !json.Valid([]byte(out)) || strings.Count(out, "\n") != 1 {
			t.Errorf("help %s --json: code %d, want one line of JSON", n, code)
		}
	}
}

func TestEveryFieldIsDescribedAndEveryExampleWorks(t *testing.T) {
	for _, tl := range tool.All() {
		for _, f := range tl.Fields() {
			if f.Description == "" || f.Type == "" {
				t.Errorf("%s: field %s has no description or type", tl.Name, f.Name)
			}
		}
		if tl.WritesFiles && len(tl.Examples) == 0 {
			t.Errorf("%s has no examples", tl.Name)
		}
		for _, e := range tl.Examples {
			_, err := tl.Prepare([]byte(e.Payload))
			if err != nil && tl.Name != "image_edit" { // its example files don't exist
				t.Errorf("%s example %q: %v", tl.Name, e.Note, err)
			}
		}
	}
}

// Help, errors and the README may only point at help that exists.
func TestHelpReferencesExist(t *testing.T) {
	ref := regexp.MustCompile(`mediagen help ([a-z][a-z-]*)`)
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || !strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".md") {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range ref.FindAllStringSubmatch(string(b), -1) {
			if _, ok := findCommand(m[1]); !ok && m[1] != "all" && !slices.Contains(topicNames(), m[1]) {
				t.Errorf("%s mentions `mediagen help %s`, which does not exist", p, m[1])
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commands() {
		for _, n := range c.SeeAlso {
			if _, ok := findCommand(n); !ok && !slices.Contains(topicNames(), n) {
				t.Errorf("%s: see also %q does not exist", c.Name, n)
			}
		}
	}
}

func TestUsageErrors(t *testing.T) {
	cleanEnv(t)
	for _, tc := range []struct {
		args []string
		exit int
		code string
		want string
	}{
		{[]string{"imgae", "x"}, 2, "unknown_command", "mediagen image"},
		{[]string{"a red fox"}, 2, "unknown_command", "mediagen image 'a red fox'"},
		{[]string{"help", "conections"}, 2, "unknown_help_topic", "connections"},
		{[]string{"image", "a", "red", "fox"}, 2, "too_many_arguments", "'a red fox'"},
		{[]string{"image", "fox", "--size=1024x1024"}, 2, "unknown_flag", "--set size=1024x1024"},
		{[]string{"image", "fox", "--out"}, 2, "invalid_flag", "--out DIR"},
		{[]string{"doctor", "--mode", "proxxy"}, 2, "invalid_flag", "proxy, direct"},
		{[]string{"sfx", "coin.json"}, 2, "payload_file_unreadable", "--set text=coin.json"},
		{[]string{"sfx", "{text:1}"}, 2, "invalid_json", "double quotes"},
		{[]string{"sfx", "-"}, 2, "invalid_json", "empty"},
		{[]string{"music"}, 2, "invalid_payload", "neither was given"},
		{[]string{"edit", "x", "--set", `images=["nope.png"]`}, 2, "input_file_unreadable", "nope.png"},
		{[]string{"sfx", "hi"}, 3, "missing_key", "MEDIAGEN_PROXY_KEY"},
		{[]string{"sfx", "hi", "--mode", "direct"}, 3, "missing_key", "MEDIAGEN_ELEVENLABS_KEY"},
	} {
		code, out, errOut := exec("", false, append(tc.args, "--json")...)
		if code != tc.exit || errOut != "" {
			t.Errorf("%v: exit %d, stderr %q", tc.args, code, errOut)
		}
		if e := errorOf(t, out); e["code"] != tc.code || !strings.Contains(out, tc.want) || e["next_steps"] == nil {
			t.Errorf("%v: want %s mentioning %q, got %s", tc.args, tc.code, tc.want, out)
		}
		code, out, errOut = exec("", false, tc.args...)
		if code != tc.exit || out != "" || !strings.Contains(errOut, tc.code) {
			t.Errorf("%v as text: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
}

func TestInvalidPayloadListsEveryProblem(t *testing.T) {
	cleanEnv(t)
	_, out, _ := exec("", false, "sfx", `{"txt":"x","duration_seconds":99,"loop":"yes"}`, "--json")
	ps := errorOf(t, out)["details"].(map[string]any)["problems"].([]any)
	if len(ps) != 4 || !strings.Contains(out, `did you mean \"text\"`) || !strings.Contains(out, "0.5 to 30") {
		t.Errorf("want 4 explained problems, got %s", out)
	}
}

func TestDryRunMergesPayload(t *testing.T) {
	cleanEnv(t)
	code, out, _ := exec(`{"text":"a","loop":false}`, false, "--json", "sfx", "-", "-p", `{"text":"b"}`, "--set", "loop=true", "--set", "output_name=c", "--dry-run")
	if code != 0 || out != `{"loop":true,"output_name":"c","text":"b"}`+"\n" {
		t.Errorf("code %d: %s", code, out)
	}
}

// On a terminal, JSON is indented and coloured, and still the same JSON.
func TestJSONOnATerminal(t *testing.T) {
	cleanEnv(t)
	_, plain, _ := exec("", false, "help", "all", "--json")
	_, tty, _ := exec("", true, "help", "all", "--json")
	if !strings.Contains(tty, "\n  \x1b[36m\"commands\"\x1b[0m: [") {
		t.Errorf("not indented and coloured: %.200q", tty)
	}
	stripped := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(tty, "")
	var a, b bytes.Buffer
	if err := json.Compact(&a, []byte(stripped)); err != nil {
		t.Fatal(err)
	}
	b.WriteString(strings.TrimSpace(plain))
	if a.String() != b.String() {
		t.Error("terminal JSON differs from piped JSON")
	}
	if strings.Contains(plain, "\x1b") {
		t.Error("piped JSON has colour codes")
	}
	_, forced, _ := exec("", false, "version", "--json", "--color", "always")
	if !strings.Contains(forced, "\x1b[36m") {
		t.Errorf("--color always ignored: %q", forced)
	}
}

func server(t *testing.T, h http.HandlerFunc) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func TestDoctorProxy(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_URL", server(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health":
			if r.Header.Get("Authorization") != "" {
				t.Error("the reachability check sent the key")
			}
		case r.Header.Get("Authorization") != "Bearer good-key":
			w.Header().Set("X-Request-Id", "req-1")
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"invalid API key good-key-not","type":"authentication_error","code":"invalid_api_key"}}`)
		default:
			io.WriteString(w, `{"data":[{"id":"elevenlabs/music_v2"},{"id":"elevenlabs/eleven_text_to_sound_v3"},{"id":"openai/gpt-image-2.6-flare"}]}`)
		}
	}))
	t.Setenv("MEDIAGEN_PROXY_KEY", "good-key")
	code, out, _ := exec("", false, "doctor", "--json")
	if code != 0 || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"name":"model for speech","status":"warn"`) {
		t.Errorf("code %d: %s", code, out)
	}
	t.Setenv("MEDIAGEN_PROXY_KEY", "wrong-key")
	code, out, _ = exec("", false, "doctor", "--json")
	if code != 4 || !strings.Contains(out, `"code":"invalid_api_key"`) || !strings.Contains(out, "req-1") {
		t.Errorf("bad key: code %d: %s", code, out)
	}
	if strings.Contains(out, "wrong-key") {
		t.Error("the key leaked into the report")
	}
	t.Setenv("MEDIAGEN_PROXY_URL", "http://127.0.0.1:1")
	code, out, errOut := exec("", false, "doctor")
	if code != 5 || !strings.Contains(out, "skip") || !strings.Contains(errOut, "connection_refused") {
		t.Errorf("unreachable: code %d: %s%s", code, out, errOut)
	}
}

// Direct mode uses each provider's own auth, model names and field names.
func TestDirectMode(t *testing.T) {
	cleanEnv(t)
	var body map[string]any
	t.Setenv("MEDIAGEN_ELEVENLABS_URL", server(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "":
			t.Error("ElevenLabs got a bearer token")
		case r.Header.Get("xi-api-key") != "eleven-key":
			w.WriteHeader(401)
		case r.URL.Path == "/v1/models":
			w.WriteHeader(401)
			io.WriteString(w, `{"detail":{"status":"missing_permissions","message":"The API key is missing the permission models_read"}}`)
		default:
			json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "audio/mpeg")
			io.WriteString(w, "ID3")
		}
	}))
	t.Setenv("ELEVENLABS_API_KEY", "eleven-key")
	t.Setenv("MEDIAGEN_PROXY_KEY", "proxy-key")

	code, out, _ := exec("", false, "doctor", "--mode", "direct", "--json")
	if code != 0 || !strings.Contains(out, "no permission to list models") || !strings.Contains(out, "MEDIAGEN_OPENAI_KEY is not set") {
		t.Errorf("doctor: code %d: %s", code, out)
	}
	code, out, errOut := exec("", false, "sfx", "hi", "--mode", "direct", "--set", "model=elevenlabs/eleven_text_to_sound_v3", "--json")
	if code != 0 || body["model_id"] != "eleven_text_to_sound_v3" || body["model"] != nil {
		t.Errorf("code %d, body %v: %s%s", code, body, out, errOut)
	}
	if !strings.Contains(out, `"via":"ElevenLabs"`) {
		t.Errorf("result doesn't say where it went: %s", out)
	}
}

func TestAPIErrorsAreExplained(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MEDIAGEN_PROXY_KEY", "k-123456")
	var status int
	var reply string
	t.Setenv("MEDIAGEN_PROXY_URL", server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"game-sfx"},{"id":"other"}]}`)
			return
		}
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	for _, tc := range []struct {
		status      int
		reply, code string
		want        string
	}{
		{404, `{"error":{"message":"no such model","code":"model_not_found"}}`, "model_not_found", `"models_for_this_tool":["game-sfx"]`},
		{429, `{"error":{"message":"slow down","code":"rate_limit_exceeded"}}`, "rate_limit_exceeded", "retry"},
		{402, `{"detail":{"message":"no credits"}}`, "payment_required", "budget"},
		{422, `{"detail":[{"loc":["body","text"],"msg":"too long"}]}`, "validation_error", "too long"},
		{502, `<html>bad gateway</html>`, "server_error", "bad gateway"},
	} {
		status, reply = tc.status, tc.reply
		code, out, _ := exec("", false, "sfx", "hi", "--set", "model=nope", "--json")
		if e := errorOf(t, out); code != 4 || e["code"] != tc.code || !strings.Contains(out, tc.want) || e["likely_causes"] == nil {
			t.Errorf("HTTP %d: exit %d, want %s mentioning %q: %s", tc.status, code, tc.code, tc.want, out)
		}
	}
}

func TestConfigMasksKeys(t *testing.T) {
	cleanEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-abcdefghijklmnopqrstuvwxyz")
	t.Setenv("MEDIAGEN_PROXY_KEY", "shortkey")
	for _, args := range [][]string{{"config"}, {"config", "--json"}} {
		_, out, _ := exec("", false, args...)
		if strings.Contains(out, "cdefghij") || strings.Contains(out, "shortkey") || !strings.Contains(out, "OPENAI_API_KEY") {
			t.Errorf("%v: %s", args, out)
		}
	}
}
