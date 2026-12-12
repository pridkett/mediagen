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
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

// Instructions are sent to MCP clients when they connect.
const Instructions = `mediagen generates images, music, sound effects and speech, normally through simple-llm-proxy.
Every tool's input schema documents every field, enum, limit and default, and has example payloads.
If anything about the connection or credentials is in doubt, call check_connection first: it is free and says what to fix.
Call list_models to see the models available; leaving "model" out picks a sensible default.
Outputs are written to files on the machine running this server. Results give the absolute path, a JSON sidecar
recording the request, provider metadata, and (for images) a small preview you can look at.
Use output_subdir and output_name to organise files. Generation costs money, so don't repeat a call that succeeded.
Errors say what failed, the likely causes and what to try next, as text and as structured content.
The same program is a command line tool: if you have a shell, ` + "`mediagen help`" + ` documents it and ` + "`mediagen help all`" + ` prints everything.`

// New builds a server with every registered tool.
func New(env *tool.Env, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "mediagen", Title: "mediagen", Version: version},
		&mcp.ServerOptions{Instructions: Instructions})

	// Best effort: put the live alias list into each model description.
	var models []string
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	for _, c := range env.Clients() {
		if config.Raw(c.Endpoint().KeyVar) == "" {
			fmt.Fprintf(os.Stderr, "mediagen: %s is not set; calls to %s will fail until it is (see `mediagen help connections`)\n", c.Endpoint().KeyVar, c.Endpoint().Name)
			continue
		}
		m, err := c.Models(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mediagen: could not list models, so the schemas won't name them.\n%s", diag.From(err).Text())
		}
		models = append(models, m...)
	}
	cancel()

	for _, t := range tool.All() {
		t := t
		openWorld := true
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
				return renderError(err), nil
			}
			return render(res), nil
		})
	}
	return s
}

// renderError gives the whole explanation, not just the message.
func renderError(err error) *mcp.CallToolResult {
	d := diag.From(err)
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: d.Text()}},
		StructuredContent: map[string]any{"error": d},
	}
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
