// Package mcpserver exposes the tool registry over MCP.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// Instructions are sent to MCP clients when they connect.
const Instructions = `mediagen generates images (OpenAI, Google), music, sound effects and speech (ElevenLabs), calling the
providers directly or, in proxy mode, through a simple-llm-proxy.
Every tool's input schema documents every field, enum and default of the upstream API.
Outputs are written to files on the machine running this server; results give the absolute path,
a JSON sidecar recording the request, provider metadata, and (for images) a small preview you can look at.
Images can be edited, not only generated: pass the path a call returned to image_edit and change one thing at a time.
image_generate and image_edit (OpenAI) are the usual choice; the google_image tools add separate layers, edits to a
single layer, and upscaling. Read image_guide before image work that takes more than one picture.
Call list_models to see the models available and which each tool uses by default, and list_voices
to find a voice_id for speech. Use output_subdir and
output_name to organise files. Errors explain the cause and how to fix it; read the "how to fix" lines. If calls fail with config, auth or network errors, call check_connection.
Everything made earlier, for any game, is in a media library: before generating a sound, song or picture,
library_search may find one that already fits; library_get shows how it was made; library_update tags and rates it.
The same tools exist as a CLI: run "mediagen help" for the full manual.`

// New builds a server with every registered tool.
func New(env *tool.Env, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "mediagen", Title: "mediagen", Version: version},
		&mcp.ServerOptions{Instructions: Instructions})

	// Best effort: put the live alias list into each model description.
	var models []string
	if !env.Upstream.Direct() && config.Raw("MEDIAGEN_PROXY_KEY") != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		m, err := env.Upstream.Models(ctx)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "mediagen: could not list proxy models, so tool schemas won't list aliases:\n%s", errs.As(err).Render(errs.Plain))
		}
		models = m
	}

	for _, t := range tool.All() {
		t := t
		openWorld := t.Provider != "" // local tools (the library) touch only this machine
		destructive := false
		s.AddTool(&mcp.Tool{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
			InputSchema: t.InputSchema(models),
			Annotations: &mcp.ToolAnnotations{
				Title:           t.Title,
				ReadOnlyHint:    t.ReadOnly,
				DestructiveHint: &destructive,
				OpenWorldHint:   &openWorld,
			},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := t.Call(ctx, env, req.Params.Arguments)
			if err != nil {
				// The full explanation, with hints, is the tool result so the
				// agent can act on it; the JSON form rides along as structured content.
				e := errs.As(err)
				return &mcp.CallToolResult{
					IsError:           true,
					Content:           []mcp.Content{&mcp.TextContent{Text: e.Render(errs.Plain)}},
					StructuredContent: e.JSON(),
				}, nil
			}
			return render(res), nil
		})
	}
	return s
}

// render turns a Result into MCP content: a JSON summary, then a preview
// image for each image file.
func render(res *tool.Result) *mcp.CallToolResult {
	summary, _ := json.MarshalIndent(res, "", "  ")
	out := &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(summary)}},
	}
	var structured map[string]any
	if json.Unmarshal(summary, &structured) == nil {
		out.StructuredContent = structured
	}
	for _, f := range res.Files {
		if len(f.Preview) > 0 {
			out.Content = append(out.Content, &mcp.ImageContent{Data: f.Preview, MIMEType: "image/jpeg"})
		}
	}
	return out
}

// Serve runs over stdio until the client disconnects. When stdin closes,
// requests already received are answered before the server exits, so
// one-shot use (`printf ... | mediagen mcp`) works.
func Serve(ctx context.Context, env *tool.Env, version string) error {
	s := New(env, version)
	var inflight atomic.Int64
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			inflight.Add(1)
			defer inflight.Add(-1)
			return next(ctx, method, req)
		}
	})
	return s.Run(ctx, &mcp.IOTransport{
		Reader: &drainingReader{r: os.Stdin, inflight: &inflight},
		Writer: nopWriteCloser{os.Stdout},
	})
}

// drainingReader holds back EOF until no request has been in flight for a
// short settle period (messages read just before EOF may not have reached a
// handler yet).
type drainingReader struct {
	r        io.ReadCloser
	inflight *atomic.Int64
}

const settle = 300 * time.Millisecond

func (d *drainingReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err == io.EOF {
		idle := time.Duration(0)
		for idle < settle {
			time.Sleep(25 * time.Millisecond)
			if d.inflight.Load() > 0 {
				idle = 0
			} else {
				idle += 25 * time.Millisecond
			}
		}
	}
	return n, err
}

func (d *drainingReader) Close() error { return d.r.Close() }

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
