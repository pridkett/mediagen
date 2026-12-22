package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

func pngOf(w, h int) []byte {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
	return b.Bytes()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// answer is an interaction with a draft image among the thoughts, which must
// not be saved, and the given output blocks.
func answer(content string) string {
	return fmt.Sprintf(`{"id":"int1","model":"gemini-nano-banana-3","status":"completed","usage":{"total_tokens":9},"steps":[
		{"type":"thought","summary":[{"type":"image","mime_type":"image/png","data":%q}]},
		{"type":"model_output","content":[%s]}]}`, b64([]byte("draft")), content)
}

func img(mime string, data []byte) string {
	return fmt.Sprintf(`{"type":"image","mime_type":%q,"data":%q}`, mime, b64(data))
}

type fake struct {
	requests []map[string]any
	header   http.Header
	reply    func(n int) (int, string)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/models":
		io.WriteString(w, `{"data":[{"id":"gemini/gemini-3-pro-image"},{"id":"gemini/gemini-4-argon"},{"id":"gemini/gemini-nano-banana-2.1"},{"id":"gemini/gemini-nano-banana-3"},{"id":"openrouter/google/gemini-nano-banana-3"},{"id":"openai/gpt-image-2.6-flare"}]}`)
		return
	case "/v1beta/interactions":
	default:
		http.NotFound(w, r)
		return
	}
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.requests, f.header = append(f.requests, body), r.Header
	code, out := f.reply(len(f.requests))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	io.WriteString(w, out)
}

func setup(t *testing.T, mode string, reply func(int) (int, string)) (*fake, *tool.Env) {
	t.Helper()
	f := &fake{reply: reply}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	for _, k := range []string{"MEDIAGEN_GOOGLE_IMAGE_MODEL", "MEDIAGEN_GOOGLE_UPSCALE_MODEL", "MEDIAGEN_GOOGLE_API_KEY", "GOOGLE_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	t.Setenv("MEDIAGEN_OUTPUT_DIR", t.TempDir())
	t.Setenv("MEDIAGEN_MODE", mode)
	t.Setenv("MEDIAGEN_GOOGLE_BASE_URL", srv.URL+"/v1beta")
	t.Setenv("GEMINI_API_KEY", "g-key")
	t.Setenv("MEDIAGEN_PROXY_URL", srv.URL)
	t.Setenv("MEDIAGEN_PROXY_KEY", "app-key")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return f, &tool.Env{Config: cfg, Upstream: upstream.New(cfg)}
}

func callTool(t *testing.T, env *tool.Env, name string, args map[string]any) (*tool.Result, error) {
	t.Helper()
	tl, ok := tool.Get(name)
	if !ok {
		t.Fatal("no tool", name)
	}
	raw, _ := json.Marshal(args)
	return tl.Call(context.Background(), env, raw)
}

func ok(s string) func(int) (int, string) { return func(int) (int, string) { return 200, s } }

func compact(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestGenerate(t *testing.T) {
	pic := pngOf(8, 6)
	for mode, want := range map[string]struct{ model, header, key string }{
		"direct": {"gemini-nano-banana-3", "x-goog-api-key", "g-key"},
		"proxy":  {"gemini/gemini-nano-banana-3", "Authorization", "Bearer app-key"},
	} {
		t.Run(mode, func(t *testing.T) {
			f, env := setup(t, mode, ok(answer(img("image/png", pic))))
			res, err := callTool(t, env, "gimage", map[string]any{"prompt": "a fox", "aspect_ratio": "16:9", "image_size": "2K",
				"background": "transparent", "output_format": "png", "thinking_level": "high", "output_name": "fox",
				"extra": map[string]any{"generation_config": map[string]any{"seed": 7}}})
			if err != nil {
				t.Fatal(err)
			}
			if got := f.header.Get(want.header); got != want.key {
				t.Errorf("%s = %q", want.header, got)
			}
			wantBody := `{"generation_config":{"seed":7,"thinking_level":"high"},"input":[{"text":"a fox","type":"text"}],"model":"` + want.model +
				`","response_format":{"aspect_ratio":"16:9","background":"transparent","image_size":"2K","mime_type":"image/png","type":"image"},"store":false}`
			if got := compact(f.requests[0]); got != wantBody {
				t.Errorf("body\n got %s\nwant %s", got, wantBody)
			}
			if len(res.Files) != 1 || filepath.Base(res.Files[0].Path) != "fox.png" {
				t.Fatalf("files %+v", res.Files)
			}
			if b, _ := os.ReadFile(res.Files[0].Path); !bytes.Equal(b, pic) {
				t.Error("saved image differs")
			}
			side, _ := os.ReadFile(res.Files[0].Sidecar)
			for _, s := range []string{`"tool": "google_image_generate"`, `"prompt": "a fox"`, `"interaction_id": "int1"`, `"total_tokens": 9`} {
				if !strings.Contains(string(side), s) {
					t.Errorf("sidecar lacks %s:\n%s", s, side)
				}
			}
		})
	}
}

func TestSVGSavesBothFiles(t *testing.T) {
	f, env := setup(t, "direct", ok(answer(img("image/svg+xml", []byte("<svg/>"))+","+img("image/png", pngOf(4, 4)))))
	res, err := callTool(t, env, "gimage", map[string]any{"prompt": "poster", "svg": true, "output_name": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if got := compact(f.requests[0]["generation_config"]); got != `{"image_config":{"task":"svg_layering"}}` {
		t.Error(got)
	}
	if len(res.Files) != 2 || filepath.Base(res.Files[0].Path) != "p-1.svg" || filepath.Base(res.Files[1].Path) != "p-2.png" {
		t.Errorf("files %+v", res.Files)
	}
}

func TestEditWithMask(t *testing.T) {
	f, env := setup(t, "direct", ok(answer(img("image/png", pngOf(4, 4)))))
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	base, ref := write("base.png", pngOf(20, 10)), write("ref.png", pngOf(5, 5))
	if _, err := callTool(t, env, "gedit", map[string]any{"prompt": "new sky", "images": []string{base, ref}, "mask": write("mask.png", pngOf(20, 10))}); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range f.requests[0]["input"].([]any) {
		m := p.(map[string]any)
		order = append(order, m["type"].(string)+compact(m["annotations"]))
	}
	want := `image[{"reference_type":"base_image","type":"image_metadata"}] image[{"reference_type":"mask","type":"image_metadata"}] imagenull textnull`
	if got := strings.Join(order, " "); got != want {
		t.Errorf("input\n got %s\nwant %s", got, want)
	}
	for name, args := range map[string]map[string]any{
		"same size":    {"prompt": "x", "images": []string{base}, "mask": ref},
		"not an image": {"prompt": "x", "images": []string{write("notes.txt", []byte("hello"))}},
	} {
		if _, err := callTool(t, env, "gedit", args); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.requests) != 1 {
		t.Error("a bad input was sent")
	}
}

func TestUpscale(t *testing.T) {
	f, env := setup(t, "proxy", ok(answer(img("image/jpeg", []byte("a"))+","+img("image/jpeg", []byte("b")))))
	p := filepath.Join(t.TempDir(), "door.png")
	os.WriteFile(p, pngOf(4, 4), 0o644)
	res, err := callTool(t, env, "gupscale", map[string]any{"images": []string{p, p}, "image_size": "4K"})
	if err != nil {
		t.Fatal(err)
	}
	if s := compact(f.requests[0]); strings.Contains(s, `"text"`) || strings.Contains(s, "aspect_ratio") || !strings.Contains(s, `"task":"upscale"`) {
		t.Error("body", s)
	}
	if len(res.Files) != 2 || !strings.HasSuffix(res.Files[1].Path, "-door-upscaled-2.jpg") {
		t.Errorf("files %+v", res.Files)
	}
}

func TestSeveralKeepsEarlierImages(t *testing.T) {
	f, env := setup(t, "direct", func(n int) (int, string) {
		if n == 3 {
			return 429, `[{"error":{"code":429,"message":"slow down","status":"RESOURCE_EXHAUSTED"}}]`
		}
		return 200, answer(img("image/png", pngOf(4, 4)))
	})
	res, err := callTool(t, env, "gimage", map[string]any{"prompt": "x", "n": 4, "output_name": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 3 || len(res.Files) != 2 || filepath.Base(res.Files[1].Path) != "x-2.png" || !strings.Contains(strings.Join(res.Notes, ""), "slow down") {
		t.Errorf("%d requests, files %+v, notes %v", len(f.requests), res.Files, res.Notes)
	}
}

func TestFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
		kind       errs.Kind
		want       string
	}{
		{"blocked", `{"id":"i","status":"failed","errors":[{"message":"IMAGE_SAFETY"}],"steps":[]}`, 200, errs.Upstream, "IMAGE_SAFETY"},
		{"text only", answer(`{"type":"text","text":"I can't draw that."}`), 200, errs.Upstream, "I can't draw that."},
		{"bad key", `[{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}]`, 400, errs.Auth, "MEDIAGEN_GOOGLE_API_KEY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, env := setup(t, "direct", func(int) (int, string) { return tc.code, tc.body })
			_, err := callTool(t, env, "gimage", map[string]any{"prompt": "x"})
			if err == nil || errs.As(err).Kind != tc.kind || !strings.Contains(errs.As(err).Render(errs.Plain), tc.want) {
				t.Errorf("%v", err)
			}
		})
	}
	_, env := setup(t, "direct", ok(""))
	if _, err := callTool(t, env, "gimage", map[string]any{"prompt": "x", "background": "transparent", "output_format": "jpeg"}); err == nil {
		t.Error("transparent jpeg was accepted")
	}
}

func TestProxyModelChoice(t *testing.T) {
	aliases := []string{"gemini/gemini-3.1-flash-image", "gemini/gemini-4-argon", "gemini/gemini-nano-banana-2.1", "openrouter/google/gemini-nano-banana-3", "openai/gpt-image-2.6-flare"}
	gen, _ := tool.Get("gimage")
	if got := strings.Join(gen.MatchingModels(aliases), " "); got != "gemini/gemini-3.1-flash-image gemini/gemini-nano-banana-2.1" {
		t.Errorf("generate matches %s", got)
	}
	up, _ := tool.Get("gupscale")
	if got := up.MatchingModels(aliases); len(got) != 0 {
		t.Errorf("upscale matches %v", got)
	}
}
