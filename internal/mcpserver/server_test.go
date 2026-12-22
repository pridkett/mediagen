package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/mcpserver"
	_ "github.com/pridkett/mediagen/internal/providers/all"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

func pngBytes(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeProxy mimics the simple-llm-proxy routes mediagen uses and records requests.
type fakeProxy struct {
	t        *testing.T
	png      []byte
	requests map[string]map[string]any
	queries  map[string]string
}

func (f *fakeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-key" {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		io.WriteString(w, `{"object":"list","data":[{"id":"elevenlabs/music_v2_5"},{"id":"elevenlabs/eleven_text_to_sound_v3"},{"id":"gpt-image-2.6-flare"},{"id":"gpt-image-2.6-sunburst"},{"id":"claude-sonnet"}]}`)
		return
	}
	body := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			f.t.Fatal(err)
		}
		for k, v := range r.MultipartForm.Value {
			body[k] = v[0]
		}
		for k, v := range r.MultipartForm.File {
			body["file:"+k] = len(v)
		}
	} else {
		json.NewDecoder(r.Body).Decode(&body)
	}
	f.requests[r.URL.Path] = body
	f.queries[r.URL.Path] = r.URL.RawQuery
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/images/"):
		json.NewEncoder(w).Encode(map[string]any{
			"created": 1, "model": "gpt-image-2.6-sunburst", "output_format": "png", "size": "1024x1024",
			"data":  []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(f.png)}},
			"usage": map[string]any{"total_tokens": 42},
		})
	case r.URL.Path == "/v1/sound-generation", r.URL.Path == "/v1/music", strings.HasPrefix(r.URL.Path, "/v1/text-to-speech/"):
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("song-id", "song123")
		w.Write([]byte("ID3fake-mp3"))
	default:
		http.NotFound(w, r)
	}
}

func setup(t *testing.T) (*mcp.ClientSession, *fakeProxy, string) {
	fp := &fakeProxy{t: t, png: pngBytes(t, 1024, 768), requests: map[string]map[string]any{}, queries: map[string]string{}}
	srv := httptest.NewServer(fp)
	t.Cleanup(srv.Close)
	out := t.TempDir()
	t.Setenv("MEDIAGEN_MODE", "proxy")
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	t.Setenv("MEDIAGEN_PROXY_URL", srv.URL)
	t.Setenv("MEDIAGEN_PROXY_KEY", "test-key")
	t.Setenv("MEDIAGEN_OUTPUT_DIR", out)
	for _, v := range []string{"MEDIAGEN_IMAGE_MODEL", "MEDIAGEN_MUSIC_MODEL", "MEDIAGEN_SFX_MODEL", "ELEVENLABS_MUSIC_MODEL", "ELEVENLABS_SFX_MODEL"} {
		t.Setenv(v, "")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	env := &tool.Env{Config: cfg, Upstream: upstream.New(cfg)}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := mcpserver.New(env, "test").Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, fp, out
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestListToolsIsSelfDescribing(t *testing.T) {
	cs, _, _ := setup(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]map[string]any{}
	for _, tl := range res.Tools {
		names[tl.Name] = tl.InputSchema.(map[string]any)
	}
	for _, want := range []string{"image_generate", "image_edit", "music_compose", "sound_effect", "speech", "list_voices", "list_models"} {
		if _, ok := names[want]; !ok {
			t.Errorf("tool %s missing", want)
		}
	}
	props := names["image_generate"]["properties"].(map[string]any)
	q := props["quality"].(map[string]any)
	if q["enum"] == nil || q["default"] != "auto" || q["description"] == "" {
		t.Errorf("quality not documented: %v", q)
	}
	model := props["model"].(map[string]any)
	if !strings.Contains(model["description"].(string), "gpt-image-2.6-sunburst") {
		t.Errorf("model description should list live aliases: %v", model["description"])
	}
	if strings.Contains(model["description"].(string), "music") {
		t.Errorf("image model description lists unrelated aliases: %v", model["description"])
	}
	// every property of every tool has a description
	for name, s := range names {
		for k, v := range s["properties"].(map[string]any) {
			if d, _ := v.(map[string]any)["description"].(string); d == "" {
				t.Errorf("%s.%s has no description", name, k)
			}
		}
	}
}

func TestImageGenerate(t *testing.T) {
	cs, fp, out := setup(t)
	res := call(t, cs, "image_generate", map[string]any{"prompt": "a neon tavern sign", "size": "1536x1024", "output_subdir": "signs"})
	if res.IsError {
		t.Fatalf("error: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	req := fp.requests["/v1/images/generations"]
	if req["model"] != "gpt-image-2.6-sunburst" || req["size"] != "1536x1024" || req["output_subdir"] != nil {
		t.Errorf("unexpected upstream body: %v", req)
	}
	if len(res.Content) != 2 {
		t.Fatalf("want summary + preview, got %d items", len(res.Content))
	}
	prev := res.Content[1].(*mcp.ImageContent)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(prev.Data))
	if err != nil || cfg.Width != 512 || cfg.Height != 384 {
		t.Errorf("preview should be 512x384 jpeg: %v %v", cfg, err)
	}
	var sum struct {
		Files []tool.File `json:"files"`
	}
	json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &sum)
	if len(sum.Files) != 1 || !strings.HasPrefix(sum.Files[0].Path, out+"/signs/") || !strings.HasSuffix(sum.Files[0].Path, ".png") {
		t.Fatalf("unexpected files: %+v", sum.Files)
	}
	if b, _ := os.ReadFile(sum.Files[0].Path); !bytes.Equal(b, fp.png) {
		t.Error("saved image differs")
	}
	if _, err := os.Stat(sum.Files[0].Sidecar); err != nil {
		t.Error("sidecar missing")
	}
}

func TestImageEditMultipart(t *testing.T) {
	cs, fp, out := setup(t)
	ref := out + "/ref.png"
	os.WriteFile(ref, fp.png, 0o644)
	res := call(t, cs, "image_edit", map[string]any{"prompt": "add a hat", "images": []string{ref, ref}, "n": 1})
	if res.IsError {
		t.Fatalf("error: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	req := fp.requests["/v1/images/edits"]
	if req["file:image[]"] != 2 || req["prompt"] != "add a hat" || req["n"] != "1" || req["images"] != nil {
		t.Errorf("unexpected multipart: %v", req)
	}
}

func TestAudio(t *testing.T) {
	cs, fp, _ := setup(t)
	res := call(t, cs, "sound_effect", map[string]any{"text": "coin pickup", "duration_seconds": 0.6, "output_format": "opus_48000_64", "output_name": "coin"})
	if res.IsError {
		t.Fatalf("error: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	req := fp.requests["/v1/sound-generation"]
	if req["model"] != "elevenlabs/eleven_text_to_sound_v3" || req["output_format"] != nil || req["output_name"] != nil {
		t.Errorf("unexpected sfx body: %v", req)
	}
	if fp.queries["/v1/sound-generation"] != "output_format=opus_48000_64" {
		t.Errorf("query: %s", fp.queries["/v1/sound-generation"])
	}
	if txt := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, "coin.opus") {
		t.Errorf("want coin.opus in %s", txt)
	}

	res = call(t, cs, "music_compose", map[string]any{"prompt": "chiptune", "force_instrumental": true})
	if res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "song123") {
		t.Errorf("music: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	if fp.requests["/v1/music"]["model"] != "elevenlabs/music_v2_5" {
		t.Errorf("music model: %v", fp.requests["/v1/music"])
	}
	res = call(t, cs, "music_compose", map[string]any{"prompt": "x", "composition_plan": map[string]any{"chunks": []any{}}})
	if !res.IsError {
		t.Error("prompt + composition_plan should fail")
	}

	res = call(t, cs, "speech", map[string]any{"text": "hello", "voice_id": "abc", "model": "narrator"})
	if res.IsError {
		t.Fatalf("speech: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	if fp.requests["/v1/text-to-speech/abc"]["voice_id"] != nil {
		t.Error("voice_id leaked into body")
	}
}

func TestValidationErrorsAreToolErrors(t *testing.T) {
	cs, _, _ := setup(t)
	res := call(t, cs, "sound_effect", map[string]any{"text": "x", "duration_seconds": 99})
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "30") {
		t.Errorf("want a range error, got %+v", res.Content)
	}
}

func TestListModels(t *testing.T) {
	cs, _, _ := setup(t)
	res := call(t, cs, "list_models", map[string]any{})
	txt := res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(txt, `"model": "elevenlabs/music_v2_5"`) {
		t.Errorf("list_models: %s", txt)
	}
}

// Claude Code cuts server instructions and tool descriptions at 2 KB.
func TestAgentsSeeTheAdvice(t *testing.T) {
	cs, _, _ := setup(t)
	in := cs.InitializeResult().Instructions
	if len(in) > 2048 || !strings.Contains(in, "image_edit") || !strings.Contains(in, "image_guide") {
		t.Errorf("instructions: %d bytes\n%s", len(in), in)
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if len(tl.Description) > 2048 {
			t.Errorf("%s: description is %d bytes", tl.Name, len(tl.Description))
		}
	}
	text := call(t, cs, "image_guide", map[string]any{}).Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Sunburst", "layers", "white pixels are repainted"} {
		if !strings.Contains(text, want) {
			t.Errorf("guide lacks %q", want)
		}
	}
}
