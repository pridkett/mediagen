// Package openai adds OpenAI image generation and editing, called through
// simple-llm-proxy's /v1/images routes or OpenAI's own, which are the same.
package openai

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/pridkett/mediagen/internal/api"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

//go:embed schemas/image_generate.json
var generateSchema []byte

//go:embed schemas/image_edit.json
var editSchema []byte

var imageModel = &tool.ModelSpec{
	Provider: config.OpenAI, Direct: "gpt-image-2.6-flare",
	Env:  "MEDIAGEN_IMAGE_MODEL",
	Hint: "Use an OpenAI image alias such as gpt-image-2.6-sunburst.",
	Match: func(m string) bool {
		m = strings.ToLower(m)
		return strings.Contains(m, "gpt-image") || strings.Contains(m, "dall-e") || strings.Contains(m, "chatgpt-image")
	},
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "image_generate",
		Title: "Generate image (OpenAI)",
		Description: "Generate one or more images from a text prompt with an OpenAI image model (gpt-image family) " +
			"through simple-llm-proxy. Files are written to the output directory; the result gives each path, " +
			"a JSON sidecar with the request, usage metadata, and a small preview of each image. " +
			"Tips: state the medium and style explicitly, put any text to render in quotes, use background " +
			"\"transparent\" with png/webp for sprites and icons, and use size to set the aspect ratio.",
		Aliases: []string{"image", "img"},
		Schema:  generateSchema,
		Examples: []tool.Example{
			{Note: "small and cheap, for a first test", Payload: `{"prompt":"a red pixel-art heart icon, black background","size":"1024x1024","quality":"low"}`},
			{Note: "a wide image at high quality", Payload: `{"prompt":"a neon harbour city at night, 1990s adventure-game painting","size":"1536x1024","quality":"high"}`},
			{Note: "four sprites with transparent backgrounds", Payload: `{"prompt":"16-colour pixel-art healing potion, centred, no shadow","background":"transparent","n":4,"output_subdir":"sprites","output_name":"potion"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Run:         generate,
	})
	tool.Register(&tool.Tool{
		Name:  "image_edit",
		Title: "Edit image / generate from references (OpenAI)",
		Description: "Edit an image, or make a new one guided by up to 16 reference images (character sheets, style " +
			"references, products), with an OpenAI image model through simple-llm-proxy. Give local file paths. " +
			"Use mask (transparent = repaint) for inpainting, or markup for hand-drawn guidance. Output is saved " +
			"like image_generate.",
		Aliases: []string{"edit"},
		Schema:  editSchema,
		Check:   checkFiles,
		Examples: []tool.Example{
			{Note: "change one image", Payload: `{"prompt":"the same knight, now holding a lantern","images":["knight.png"]}`},
			{Note: "combine references", Payload: `{"prompt":"the character in image 1 wearing the armor from image 2","images":["hero.png","armor.png"],"input_fidelity":"high"}`},
			{Note: "repaint only where the mask is transparent", Payload: `{"prompt":"an open window with moonlight","images":["room.png"],"mask":"window-mask.png"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Run:         edit,
	})
}

// checkFiles reports every input file that can't be read, before uploading.
func checkFiles(args tool.Args) error {
	if args.Has("mask") && args.Has("markup") {
		return &diag.Error{Code: "invalid_payload", Message: "mask and markup cannot be combined (nothing was sent)",
			Fixes: []string{"Use mask to repaint an exact area, or markup for drawn guidance, not both."},
			Help:  "mediagen help edit", Exit: diag.ExitUsage}
	}
	var paths []string
	images, _ := args["images"].([]any)
	for _, p := range images {
		paths = append(paths, p.(string))
	}
	for _, k := range []string{"mask", "markup"} {
		if p := args.String(k); p != "" {
			paths = append(paths, p)
		}
	}
	var bad []string
	for _, p := range paths {
		if st, err := os.Stat(config.ExpandHome(p)); err != nil {
			bad = append(bad, err.Error())
		} else if st.IsDir() {
			bad = append(bad, p+" is a directory")
		}
	}
	if len(bad) == 0 {
		return nil
	}
	wd, _ := os.Getwd()
	return &diag.Error{Code: "input_file_unreadable", Message: "cannot read input files (nothing was sent): " + strings.Join(bad, "; "),
		Details: map[string]any{"files": bad, "working_directory": wd},
		Causes:  []string{"Relative paths start from mediagen's working directory. For an MCP server that is wherever its client started it."},
		Fixes:   []string{"Use absolute paths. URLs are not accepted; download the image first."},
		Help:    "mediagen help edit", Exit: diag.ExitUsage}
}

// local-only fields that are never sent upstream
var localFields = []string{"output_name", "output_subdir", "extra"}

func generate(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	body := args.Without(localFields...)
	mergeExtra(body, args)
	if isDallE(args.String("model")) {
		body["response_format"] = "b64_json"
	}
	resp, err := env.API(config.OpenAI).PostJSON(ctx, "/v1/images/generations", nil, body)
	if err != nil {
		return nil, err
	}
	return saveImages(ctx, env, args, body, resp)
}

func edit(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	fields := map[string]string{}
	body := args.Without(append(localFields, "images", "mask", "markup")...)
	mergeExtra(body, args)
	for k, v := range body {
		switch x := v.(type) {
		case string:
			fields[k] = x
		default:
			b, _ := json.Marshal(x)
			fields[k] = string(b)
		}
	}
	var files []api.FilePart
	images, _ := args["images"].([]any)
	field := "image"
	if len(images) > 1 {
		field = "image[]"
	}
	for _, p := range images {
		files = append(files, api.FilePart{Field: field, Path: config.ExpandHome(p.(string))})
	}
	if m := args.String("mask"); m != "" {
		files = append(files, api.FilePart{Field: "mask", Path: config.ExpandHome(m)})
	}
	if m := args.String("markup"); m != "" {
		files = append(files, api.FilePart{Field: "markup", Path: config.ExpandHome(m)})
	}
	resp, err := env.API(config.OpenAI).PostMultipart(ctx, "/v1/images/edits", fields, files)
	if err != nil {
		return nil, err
	}
	record := args.Without("output_name", "output_subdir")
	return saveImages(ctx, env, args, record, resp)
}

func mergeExtra(body map[string]any, args tool.Args) {
	if extra, ok := args["extra"].(map[string]any); ok {
		for k, v := range extra {
			body[k] = v
		}
	}
}

func isDallE(model string) bool { return strings.Contains(strings.ToLower(model), "dall-e") }

type imagesResponse struct {
	Created int64 `json:"created"`
	Data    []struct {
		B64JSON       string `json:"b64_json"`
		URL           string `json:"url"`
		RevisedPrompt string `json:"revised_prompt"`
	} `json:"data"`
	Model        string          `json:"model"`
	OutputFormat string          `json:"output_format"`
	Background   string          `json:"background"`
	Quality      string          `json:"quality"`
	Size         string          `json:"size"`
	Usage        json.RawMessage `json:"usage"`
}

var formatMIME = map[string]string{
	"png": "image/png", "webp": "image/webp", "jpeg": "image/jpeg", "gif": "image/gif", "svg": "image/svg+xml",
}

func saveImages(ctx context.Context, env *tool.Env, args tool.Args, request map[string]any, resp *api.Response) (*tool.Result, error) {
	var ir imagesResponse
	if err := json.Unmarshal(resp.Body, &ir); err != nil {
		return nil, fmt.Errorf("parsing image response: %w", err)
	}
	if len(ir.Data) == 0 {
		return nil, fmt.Errorf("the image response had no images: %s", truncate(string(resp.Body), 300))
	}
	format := ir.OutputFormat
	if format == "" {
		format = args.String("output_format")
	}
	meta := map[string]any{
		"via":         env.API(config.OpenAI).Endpoint().Name,
		"proxy_model": args.String("model"),
		"model":       ir.Model,
		"size":        ir.Size,
		"quality":     ir.Quality,
		"background":  ir.Background,
		"format":      format,
	}
	if env.Config.Mode == config.ModeDirect {
		delete(meta, "proxy_model")
		if ir.Model == "" {
			meta["model"] = args.String("model")
		}
	}
	if len(ir.Usage) > 0 {
		meta["usage"] = ir.Usage
	}
	if id := resp.Header.Get("X-LLM-Accounting-ID"); id != "" {
		meta["accounting_id"] = id
	}
	res := &tool.Result{Meta: meta}
	for i, d := range ir.Data {
		var data []byte
		var err error
		switch {
		case d.B64JSON != "":
			data, err = base64.StdEncoding.DecodeString(d.B64JSON)
		case d.URL != "":
			data, err = download(ctx, d.URL)
		default:
			err = fmt.Errorf("image %d has neither b64_json nor url", i+1)
		}
		if err != nil {
			return nil, err
		}
		mime := formatMIME[format]
		if mime == "" {
			mime = http.DetectContentType(data)
			if bytes.Contains(data[:min(len(data), 512)], []byte("<svg")) {
				mime = "image/svg+xml"
			}
		}
		idx := 0
		if len(ir.Data) > 1 {
			idx = i + 1
		}
		side := map[string]any{"tool": "image_edit", "request": request, "response": meta}
		if _, ok := args["images"]; !ok {
			side["tool"] = "image_generate"
		}
		if d.RevisedPrompt != "" {
			side["revised_prompt"] = d.RevisedPrompt
		}
		f, err := env.Save(args, args.String("prompt"), tool.ExtForMIME(mime), idx, data, mime, side)
		if err != nil {
			return nil, err
		}
		res.Files = append(res.Files, f)
	}
	return res, nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("downloading image: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
