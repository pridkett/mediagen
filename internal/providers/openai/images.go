// Package openai adds OpenAI image generation and editing, called through
// simple-llm-proxy's /v1/images routes.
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
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

//go:embed schemas/image_generate.json
var generateSchema []byte

//go:embed schemas/image_edit.json
var editSchema []byte

var imageModel = &tool.ModelSpec{
	Env:           "MEDIAGEN_IMAGE_MODEL",
	Hint:          "Use an OpenAI image alias such as openai/gpt-image-2.6-sunburst.",
	DirectDefault: "gpt-image-2.6-sunburst",
	DirectChoices: []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2.5-sunburst", "gpt-image-2", "gpt-image-1.5", "gpt-image-1-mini", "dall-e-3"},
	Prefer:        []string{"gpt-image-2.6-sunburst", "sunburst"},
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
			"(directly, or through a simple-llm-proxy). Files are written to the output directory; the result gives each path, " +
			"a JSON sidecar with the request, usage metadata, and a small preview of each image. " +
			"Tips: state the medium and style explicitly, put any text to render in quotes, use background " +
			"\"transparent\" with png/webp for sprites and icons, and use size to set the aspect ratio. " +
			"To change the result, pass its path to image_edit instead of generating again. For a scene in separate layers use " +
			"google_image_generate; image_guide has more.",
		Aliases:  []string{"image", "img"},
		Provider: upstream.OpenAI,
		Endpoint: "POST /v1/images/generations",
		Schema:   generateSchema,
		Output:   "One file per image (png by default) plus a .json sidecar; over MCP also a 512px JPEG preview of each image.",
		Examples: []tool.Example{
			{Title: "A quick, cheap draft", Args: `{"prompt":"16-colour pixel-art tavern sign reading \"The Prancing Pony\", dark wood, warm lantern light","quality":"low"}`},
			{Title: "A transparent sprite", Args: `{"prompt":"a single glowing green potion bottle, pixel art, centered, no background","background":"transparent","output_format":"png","size":"1024x1024","output_subdir":"sprites","output_name":"potion"}`},
			{Title: "Four widescreen variations", Args: `{"prompt":"rain-soaked cyberpunk alley, neon kanji signs, 90s anime cel style","size":"1536x1024","n":4,"quality":"medium"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Run:         generate,
	})
	tool.Register(&tool.Tool{
		Name:  "image_edit",
		Title: "Edit image / generate from references (OpenAI)",
		Description: "Edit an image (one you just made, or any file), or make a new one guided by up to 16 reference images (character sheets, style " +
			"references, products), with an OpenAI image model (directly, or through a simple-llm-proxy). Give local file paths, such as the path the last call returned: edit step by step, one change per call, and " +
			"say what must stay the same. Each result is a new file. " +
			"Use mask (transparent = repaint) for inpainting, or markup for hand-drawn guidance. Output is saved " +
			"like image_generate.",
		Aliases:  []string{"edit"},
		Provider: upstream.OpenAI,
		Endpoint: "POST /v1/images/edits (multipart)",
		Schema:   editSchema,
		Output:   "Same as image_generate.",
		Examples: []tool.Example{
			{Title: "Restyle one image", Args: `{"prompt":"same knight, now holding a lantern, night scene","images":["~/art/knight.png"]}`},
			{Title: "Combine references", Args: `{"prompt":"the character from image 1 wearing the armour from image 2, full body, white background","images":["hero.png","armour-sheet.png"]}`},
			{Title: "Inpaint with a mask", Args: `{"prompt":"replace the sky with a stormy sunset","images":["street.png"],"mask":"street-sky-mask.png"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Run:         edit,
	})
}

// local-only fields that are never sent upstream
var localFields = []string{"output_name", "output_subdir", "extra"}

func generate(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	body := args.Without(localFields...)
	mergeExtra(body, args)
	if isDallE(args.String("model")) {
		body["response_format"] = "b64_json"
	}
	resp, err := env.Upstream.PostJSON(ctx, upstream.OpenAI, "image_generate", "/v1/images/generations", nil, body)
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
	var files []upstream.FilePart
	images, _ := args["images"].([]any)
	field := "image"
	if len(images) > 1 {
		field = "image[]"
	}
	for _, p := range images {
		files = append(files, upstream.FilePart{Field: field, Path: config.ExpandHome(p.(string))})
	}
	if m := args.String("mask"); m != "" {
		files = append(files, upstream.FilePart{Field: "mask", Path: config.ExpandHome(m)})
	}
	if m := args.String("markup"); m != "" {
		files = append(files, upstream.FilePart{Field: "markup", Path: config.ExpandHome(m)})
	}
	resp, err := env.Upstream.PostMultipart(ctx, upstream.OpenAI, "image_edit", "/v1/images/edits", fields, files)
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

func saveImages(ctx context.Context, env *tool.Env, args tool.Args, request map[string]any, resp *upstream.Response) (*tool.Result, error) {
	var ir imagesResponse
	if err := json.Unmarshal(resp.Body, &ir); err != nil {
		return nil, errs.Wrap(errs.Upstream, err, "the image response was not the JSON mediagen expected").
			With("content_type", resp.ContentType).
			With("body", truncate(string(resp.Body), 300)).
			Hint("the endpoint may not be an OpenAI-compatible images API; check the base URL and model")
	}
	if len(ir.Data) == 0 {
		return nil, errs.New(errs.Upstream, "the image response contained no images").
			With("body", truncate(string(resp.Body), 300)).
			Hint("the request may have been filtered by moderation; rephrase the prompt or try moderation \"low\"")
	}
	format := ir.OutputFormat
	if format == "" {
		format = args.String("output_format")
	}
	meta := map[string]any{
		"mode":       env.Upstream.Mode(),
		"requested":  args.String("model"),
		"model":      ir.Model,
		"size":       ir.Size,
		"quality":    ir.Quality,
		"background": ir.Background,
		"format":     format,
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
			err = errs.New(errs.Upstream, "image %d in the response has neither b64_json nor url", i+1)
		}
		if err != nil {
			return nil, errs.Wrap(errs.Upstream, err, "could not decode image %d from the response", i+1)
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
