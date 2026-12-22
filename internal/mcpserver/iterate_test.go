package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

// painter stands in for both image APIs. Every answer is a different picture,
// and it keeps the pictures it was sent.
type painter struct {
	t        *testing.T
	received [][]byte // the image in each request, nil for a plain generation
	sent     [][]byte
}

func (p *painter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in []byte
	switch r.URL.Path {
	case "/v1/images/edits":
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			p.t.Error(err)
			return
		}
		f, err := r.MultipartForm.File["image"][0].Open()
		if err != nil {
			p.t.Error(err)
			return
		}
		in, _ = io.ReadAll(f)
	case "/v1beta/interactions":
		var body struct {
			Input []struct{ Data []byte }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			p.t.Error(err)
			return
		}
		in = body.Input[0].Data
	case "/v1/images/generations":
	case "/v1/models", "/v1beta/models":
		io.WriteString(w, `{"data":[]}`)
		return
	default:
		http.NotFound(w, r)
		return
	}
	out := pngBytes(p.t, 32+len(p.sent), 32)
	p.received, p.sent = append(p.received, in), append(p.sent, out)
	b64 := base64.StdEncoding.EncodeToString(out)
	if r.URL.Path == "/v1beta/interactions" {
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "steps": []any{map[string]any{"type": "model_output",
			"content": []any{map[string]any{"type": "image", "mime_type": "image/png", "data": b64}}}}})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"output_format": "png", "data": []any{map[string]any{"b64_json": b64}}})
}

// An agent makes an image, edits it, then edits the edit, each time passing on
// only the path the last call returned. Every step must send the picture as it
// stood, and leave the earlier versions alone.
func TestEditImageWhileWorkingOnIt(t *testing.T) {
	for _, tc := range []struct{ name, generate, edit string }{
		{"openai", "image_generate", "image_edit"},
		{"google", "google_image_generate", "google_image_edit"},
		{"google then openai", "google_image_generate", "image_edit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &painter{t: t}
			srv := httptest.NewServer(p)
			defer srv.Close()
			t.Setenv("MEDIAGEN_MODE", "direct")
			t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
			t.Setenv("MEDIAGEN_OUTPUT_DIR", t.TempDir())
			for _, k := range []string{"OPENAI", "GOOGLE"} {
				t.Setenv("MEDIAGEN_"+k+"_BASE_URL", srv.URL)
				t.Setenv("MEDIAGEN_"+k+"_API_KEY", "k")
			}
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			st, ct := mcp.NewInMemoryTransports()
			if _, err := mcpserver.New(&tool.Env{Config: cfg, Upstream: upstream.New(cfg)}, "test").Connect(ctx, st, nil); err != nil {
				t.Fatal(err)
			}
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()

			step := func(name string, args map[string]any) string {
				t.Helper()
				args["output_name"] = "door" // the same name every time, as an agent might
				res := call(t, cs, name, args)
				text := res.Content[0].(*mcp.TextContent).Text
				var sum struct{ Files []tool.File }
				if res.IsError || json.Unmarshal([]byte(text), &sum) != nil || len(sum.Files) != 1 {
					t.Fatalf("%s: %s", name, text)
				}
				if len(res.Content) != 2 {
					t.Errorf("%s: no preview for the agent to look at", name)
				}
				return sum.Files[0].Path
			}
			paths := []string{step(tc.generate, map[string]any{"prompt": "a tavern door"})}
			for _, change := range []string{"add a lantern", "make it night"} {
				paths = append(paths, step(tc.edit, map[string]any{"prompt": change, "images": []string{paths[len(paths)-1]}}))
			}

			if len(p.sent) != 3 || p.received[0] != nil {
				t.Fatalf("%d requests; the first carried %d image bytes", len(p.sent), len(p.received[0]))
			}
			for i := 1; i < 3; i++ {
				if !bytes.Equal(p.received[i], p.sent[i-1]) {
					t.Errorf("edit %d was not sent the result of the step before it", i)
				}
			}
			for i, path := range paths {
				if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, p.sent[i]) {
					t.Errorf("version %d (%s) is not as it was made: %v", i+1, filepath.Base(path), err)
				}
			}

			// doctor's live check does the same against the real API
			res := call(t, cs, "check_connection", map[string]any{"live": []string{tc.edit}})
			if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, tc.edit+" generated in") {
				t.Fatalf("live check: %s", text)
			}
			if len(p.sent) != 5 || !bytes.Equal(p.received[4], p.sent[3]) {
				t.Error("the live check did not edit the image it made")
			}
		})
	}
}
