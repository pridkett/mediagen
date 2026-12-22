// Package google adds Google's Gemini image models (Nano Banana), called
// through the Interactions API: POST /v1beta/interactions, on Google directly
// or on a simple-llm-proxy, which serves the same route.
//
// Interactions rather than generateContent, because the model goes in the
// body: proxy aliases such as "gemini/gemini-nano-banana-3" contain a slash
// and don't survive in generateContent's /models/{model} path. v1beta rather
// than v1, because transparent backgrounds, masks, PNG output, SVG and
// upscaling are only there.
package google

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	_ "image/gif" // register decoders for the mask size check
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

//go:embed schemas/google_image_generate.json
var generateSchema []byte

//go:embed schemas/google_image_edit.json
var editSchema []byte

//go:embed schemas/google_image_upscale.json
var upscaleSchema []byte

const (
	endpoint     = "/v1beta/interactions"
	defaultModel = "gemini-nano-banana-3"
)

var imageModel = &tool.ModelSpec{
	Env:           "MEDIAGEN_GOOGLE_IMAGE_MODEL",
	Hint:          "Use an alias for a Gemini image model, such as gemini/gemini-nano-banana-3; the proxy must reach it through its gemini provider, not OpenRouter.",
	DirectDefault: defaultModel,
	DirectChoices: []string{defaultModel, "gemini-nano-banana-2.1", "gemini-3-pro-image", "gemini-3.1-flash-image", "gemini-3.1-flash-lite-image", "gemini-2.5-flash-image"},
	Match:         isImageModel,
	Prefer:        []string{"nano-banana-3", "nano-banana", "3-pro-image", "3.1-flash-image", "3.1-flash-lite-image"},
}

var upscaleModel = &tool.ModelSpec{
	Env:           "MEDIAGEN_GOOGLE_UPSCALE_MODEL",
	Hint:          "Use an alias for gemini-nano-banana-3, the only Google model that upscales.",
	DirectDefault: defaultModel,
	DirectChoices: []string{defaultModel},
	Match: func(m string) bool {
		return isImageModel(m) && strings.Contains(strings.ToLower(m), "nano-banana-3")
	},
}

// isImageModel reports whether an alias looks like a Gemini image model the
// Interactions API can serve. OpenRouter aliases can't: the proxy only sends
// this route to its gemini provider.
func isImageModel(m string) bool {
	m = strings.ToLower(m)
	if strings.Contains(m, "openrouter") {
		return false
	}
	return strings.Contains(m, "nano-banana") || strings.Contains(m, "gemini") && strings.Contains(m, "image")
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "google_image_generate",
		Title: "Generate image (Google)",
		Description: "Generate one or more images from a text prompt with a Google Gemini image model (Nano Banana), " +
			"directly or through a simple-llm-proxy. Same idea as image_generate, which uses OpenAI and is the usual choice; use this one " +
			"to get a scene as separate full-canvas layers (Nano Banana 3), or when asked for Google. Files are written to " +
			"the output directory; the result gives each path, a JSON sidecar with the request, usage metadata, and a small " +
			"preview of each image. Tips: describe the scene in sentences rather than keywords, put text to render in quotes, " +
			"set the shape with aspect_ratio and the resolution with image_size (up to 8K), and use background " +
			"\"transparent\" for sprites and icons.",
		Aliases:  []string{"gimage", "google_image"},
		Provider: upstream.Google,
		Endpoint: "POST " + endpoint,
		Schema:   generateSchema,
		Output:   "One file per image (png or jpeg, or svg plus png with svg) and a .json sidecar each; over MCP also a 512px JPEG preview of each image.",
		Examples: []tool.Example{
			{Title: "A widescreen scene", Args: `{"prompt":"A rain-soaked cyberpunk alley at night, lit by a neon sign reading \"NOODLES\", in 90s anime cel style","aspect_ratio":"16:9","image_size":"2K"}`},
			{Title: "A transparent sprite", Args: `{"prompt":"A single glowing green potion bottle, pixel art, centered","background":"transparent","aspect_ratio":"1:1","output_subdir":"sprites","output_name":"potion"}`},
			{Title: "A scene in layers, for parallax", Args: `{"prompt":"A harbour tavern at dusk as 4 separate full-canvas layers: the sky and sea; the tavern; the pier with barrels; a fisherman in front. Keep every element at its exact position and scale. Don't re-center, enlarge or crop any layer.","aspect_ratio":"16:9","image_size":"2K","output_format":"png","thinking_level":"high","output_name":"harbour"}`},
			{Title: "An editable SVG poster", Args: `{"prompt":"A minimalist travel poster for a harbour town, titled \"PORT ELLERY\"","svg":true,"aspect_ratio":"3:4"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Check:       check,
		Run:         generate,
	})
	tool.Register(&tool.Tool{
		Name:  "google_image_edit",
		Title: "Edit image / generate from references (Google)",
		Description: "Edit an image, or make a new one guided by up to 14 reference images (characters, objects, style), with " +
			"a Google Gemini image model (Nano Banana), directly or through a simple-llm-proxy. Same idea as image_edit, which " +
			"uses OpenAI and is the usual choice; use this one to split a picture into layers, or to change one transparent layer " +
			"and keep its alpha (Nano Banana 3). image_guide shows how. Give local file paths. Use mask (white = repaint) to limit the edit to one area. Output is saved like " +
			"google_image_generate.",
		Aliases:  []string{"gedit"},
		Provider: upstream.Google,
		Endpoint: "POST " + endpoint,
		Schema:   editSchema,
		Output:   "Same as google_image_generate.",
		Examples: []tool.Example{
			{Title: "Change one thing", Args: `{"prompt":"Give the knight in image 1 a lantern and make it night. Keep the face and armour the same.","images":["~/art/knight.png"]}`},
			{Title: "Combine references", Args: `{"prompt":"The character from image 1 wearing the armour from image 2, full body, plain background","images":["hero.png","armour-sheet.png"],"aspect_ratio":"2:3"}`},
			{Title: "Split a picture into layers", Args: `{"prompt":"Decompose this picture into 3 full-canvas registered layers: the background with the figures removed and filled in, the keeper, and the counter.","images":["tavern.png"],"output_format":"png","thinking_level":"high"}`},
			{Title: "Change one layer", Args: `{"prompt":"Make the keeper's apron red. Keep the silhouette, position and transparency.","images":["tavern-layers-2.png"],"background":"transparent"}`},
			{Title: "Repaint a masked area", Args: `{"prompt":"Replace the sky with a stormy sunset","images":["street.png"],"mask":"street-sky-white.png"}`},
		},
		Model:       imageModel,
		WritesFiles: true,
		Check:       check,
		Run:         edit,
	})
	tool.Register(&tool.Tool{
		Name:  "google_image_upscale",
		Title: "Upscale image (Google)",
		Description: "Enlarge images to 2K, 4K or 8K without changing what's in them, with Google's Nano Banana 3, directly or " +
			"through a simple-llm-proxy. It takes no prompt; to change the picture use google_image_edit.",
		Aliases:  []string{"gupscale"},
		Provider: upstream.Google,
		Endpoint: "POST " + endpoint,
		Schema:   upscaleSchema,
		Output:   "One file per input image, in order, with a .json sidecar each; over MCP also a 512px JPEG preview of each image.",
		Examples: []tool.Example{
			{Title: "To 4K", Args: `{"images":["~/mediagen/tavern.png"],"image_size":"4K","output_format":"png"}`},
		},
		Model:       upscaleModel,
		WritesFiles: true,
		Run:         upscale,
	})
}

// check catches combinations the API answers with a bare 400.
func check(args tool.Args) error {
	svg, _ := args["svg"].(bool)
	switch {
	case args.String("background") == "transparent" && args.String("output_format") == "jpeg":
		return errs.New(errs.Validation, "a jpeg can't have a transparent background").
			Hint("leave output_format out or set it to png")
	case svg && args.Has("output_format"):
		return errs.New(errs.Validation, "svg can't be combined with output_format").
			Hint("leave output_format out: svg always gives an .svg and a .png")
	}
	if images, _ := args["images"].([]any); args.Has("mask") && len(images) > 13 {
		return errs.New(errs.Validation, "a mask counts towards the 14-image limit").Hint("pass at most 13 images with a mask")
	}
	return nil
}

func generate(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	body := request(args)
	body["input"] = []any{text(args.String("prompt"))}
	if svg, _ := args["svg"].(bool); svg {
		merge(body, map[string]any{"generation_config": map[string]any{"image_config": map[string]any{"task": "svg_layering"}}})
	}
	return run(ctx, env, "google_image_generate", args, body, args.String("prompt"))
}

func edit(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	input, err := readImages(args)
	if err != nil {
		return nil, err
	}
	if m := args.String("mask"); m != "" {
		mask, err := readMask(m, input[0])
		if err != nil {
			return nil, err
		}
		input[0].role = "base_image"
		// the mask goes right after the image it belongs to
		input = append(input[:1], append([]inputImage{mask}, input[1:]...)...)
	}
	body := request(args)
	body["input"] = append(parts(input), text(args.String("prompt")))
	return run(ctx, env, "google_image_edit", args, body, args.String("prompt"))
}

func upscale(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	input, err := readImages(args)
	if err != nil {
		return nil, err
	}
	body := request(args)
	body["input"] = parts(input) // no text: the API rejects a prompt here
	merge(body, map[string]any{"generation_config": map[string]any{"image_config": map[string]any{"task": "upscale"}}})
	hint := strings.TrimSuffix(filepath.Base(input[0].path), filepath.Ext(input[0].path)) + " upscaled"
	return run(ctx, env, "google_image_upscale", args, body, hint)
}

// request builds the fields the three tools share.
func request(args tool.Args) map[string]any {
	format := map[string]any{"type": "image"}
	for _, k := range []string{"aspect_ratio", "image_size", "background"} {
		if v := args.String(k); v != "" {
			format[k] = v
		}
	}
	if f := args.String("output_format"); f != "" {
		format["mime_type"] = "image/" + f
	}
	body := map[string]any{
		"model":           args.String("model"),
		"response_format": format,
		"store":           false, // otherwise Google keeps the prompt and images for weeks
	}
	if l := args.String("thinking_level"); l != "" {
		body["generation_config"] = map[string]any{"thinking_level": l}
	}
	return body
}

// merge copies src over dst, going into nested objects.
func merge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// --- input images -----------------------------------------------------------

type inputImage struct {
	path, mime string
	data       []byte
	role       string // "", base_image or mask
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func parts(images []inputImage) []any {
	var out []any
	for _, im := range images {
		p := map[string]any{"type": "image", "mime_type": im.mime, "data": base64.StdEncoding.EncodeToString(im.data)}
		if im.role != "" {
			p["annotations"] = []any{map[string]any{"type": "image_metadata", "reference_type": im.role}}
		}
		out = append(out, p)
	}
	return out
}

func readImages(args tool.Args) ([]inputImage, error) {
	list, _ := args["images"].([]any)
	var out []inputImage
	for _, p := range list {
		im, err := readImage(p.(string))
		if err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, nil
}

func readImage(path string) (inputImage, error) {
	path = config.ExpandHome(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return inputImage{}, errs.Wrap(errs.IO, err, "could not read an input image").With("path", path).
			Hint("paths are on the machine running mediagen; use an absolute path").
			Hint("~ is expanded; check the file exists and is readable")
	}
	mime := http.DetectContentType(data)
	switch strings.ToLower(filepath.Ext(path)) { // formats Go doesn't recognise
	case ".heic":
		mime = "image/heic"
	case ".heif":
		mime = "image/heif"
	}
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/heic", "image/heif":
	default:
		return inputImage{}, errs.New(errs.Validation, "%s is not an image Google accepts", filepath.Base(path)).
			With("path", path).With("detected", mime).Hint("use a png, jpeg, webp, heic or heif file")
	}
	return inputImage{path: path, mime: mime, data: data}, nil
}

// readMask loads a mask and checks what the API would otherwise reject.
func readMask(path string, base inputImage) (inputImage, error) {
	mask, err := readImage(path)
	if err != nil {
		return mask, err
	}
	if mask.mime != "image/png" {
		return mask, errs.New(errs.Validation, "the mask must be a PNG").With("path", mask.path).With("detected", mask.mime)
	}
	mc, _, err1 := image.DecodeConfig(bytes.NewReader(mask.data))
	bc, _, err2 := image.DecodeConfig(bytes.NewReader(base.data))
	// A camera JPEG can be rotated by its EXIF data, so its stored size may be
	// the other way round from the size the API sees.
	turned := base.mime == "image/jpeg" && mc.Width == bc.Height && mc.Height == bc.Width
	if err1 == nil && err2 == nil && !turned && (mc.Width != bc.Width || mc.Height != bc.Height) {
		return mask, errs.New(errs.Validation, "the mask must be the same size as the first image").
			With("mask", fmt.Sprintf("%dx%d", mc.Width, mc.Height)).
			With("image", fmt.Sprintf("%dx%d", bc.Width, bc.Height))
	}
	mask.role = "mask"
	return mask, nil
}

// --- the call and its answer --------------------------------------------------

type interaction struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	// Steps holds thoughts (whose draft images are not results) and output.
	Steps []struct {
		Type    string `json:"type"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MIMEType string `json:"mime_type"`
			Data     string `json:"data"`
		} `json:"content"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"steps"`
	Usage json.RawMessage `json:"usage"`
}

type picture struct {
	mime string
	data []byte
}

// run sends the request n times and saves every image as it arrives.
func run(ctx context.Context, env *tool.Env, op string, args tool.Args, body map[string]any, hint string) (*tool.Result, error) {
	if extra, ok := args["extra"].(map[string]any); ok {
		merge(body, extra)
	}
	n := 1
	if v, ok := args["n"].(float64); ok {
		n = int(v)
	}
	record := args.Without("output_name", "output_subdir")
	res := &tool.Result{Meta: map[string]any{"mode": env.Upstream.Mode(), "requested": args.String("model")}}
	var calls []map[string]any
	for i := 0; i < n; i++ {
		pics, said, meta, err := call(ctx, env, op, body)
		if err == nil {
			calls = append(calls, meta)
			err = save(env, op, args, record, hint, n > 1, pics, said, meta, res)
		}
		if err != nil {
			if len(res.Files) == 0 {
				return nil, err
			}
			// Earlier images are saved and paid for, so report them.
			res.Notes = append(res.Notes, fmt.Sprintf("image %d of %d failed, so the rest were not requested: %s", i+1, n, errs.As(err).Message))
			break
		}
		if said != "" {
			res.Notes = append(res.Notes, "the model said: "+said)
		}
	}
	if len(calls) == 1 {
		for k, v := range calls[0] {
			res.Meta[k] = v
		}
	} else {
		res.Meta["model"] = calls[0]["model"]
		res.Meta["calls"] = calls
	}
	return res, nil
}

func save(env *tool.Env, op string, args tool.Args, record map[string]any, hint string, many bool, pics []picture, said string, meta map[string]any, res *tool.Result) error {
	for _, p := range pics {
		idx := 0
		if many || len(pics) > 1 {
			idx = len(res.Files) + 1
		}
		response := map[string]any{"mode": env.Upstream.Mode(), "requested": args.String("model")}
		for k, v := range meta {
			response[k] = v
		}
		side := map[string]any{"tool": op, "request": record, "response": response}
		if said != "" {
			side["model_text"] = said
		}
		f, err := env.Save(args, hint, tool.ExtForMIME(p.mime), idx, p.data, p.mime, side)
		if err != nil {
			return err
		}
		res.Files = append(res.Files, f)
	}
	return nil
}

func call(ctx context.Context, env *tool.Env, op string, body map[string]any) (pics []picture, said string, meta map[string]any, err error) {
	resp, err := env.Upstream.PostJSON(ctx, upstream.Google, op, endpoint, nil, body)
	if err != nil {
		return nil, "", nil, err
	}
	var in interaction
	if err := json.Unmarshal(resp.Body, &in); err != nil {
		return nil, "", nil, errs.Wrap(errs.Upstream, err, "the response was not the JSON mediagen expected").
			With("content_type", resp.ContentType).
			With("body", truncate(string(resp.Body), 300)).
			Hint("check the base URL; in proxy mode, a simple-llm-proxy without the %s route needs updating", endpoint)
	}
	var texts, problems []string
	for _, e := range in.Errors {
		problems = append(problems, strings.TrimSpace(e.Message+" "+e.Code))
	}
	for _, s := range in.Steps {
		if s.Type != "model_output" {
			continue
		}
		if s.Error != nil && s.Error.Message != "" {
			problems = append(problems, s.Error.Message)
		}
		for _, c := range s.Content {
			switch {
			case c.Type == "text" && strings.TrimSpace(c.Text) != "":
				texts = append(texts, strings.TrimSpace(c.Text))
			case c.Type == "image" && c.Data != "":
				data, err := base64.StdEncoding.DecodeString(c.Data)
				if err != nil {
					return nil, "", nil, errs.Wrap(errs.Upstream, err, "could not decode image %d from the response", len(pics)+1)
				}
				mime := c.MIMEType
				if mime == "" {
					mime = http.DetectContentType(data)
				}
				pics = append(pics, picture{mime, data})
			}
		}
	}
	said = strings.Join(texts, "\n")
	if len(pics) == 0 {
		e := errs.New(errs.Upstream, "Google returned no image").With("status", in.Status).With("interaction", in.ID)
		if len(problems) > 0 {
			e.With("errors", strings.Join(problems, "; "))
		}
		if said != "" {
			e.With("model_said", truncate(said, 600))
		}
		return nil, "", nil, e.
			Hint("the prompt or the result may have been blocked by a safety filter; rephrase it").
			Hint("if the model answered with text, ask plainly for an image (\"Draw ...\")").
			Hint("check that the model makes images: `mediagen models`")
	}
	meta = map[string]any{"model": in.Model, "status": in.Status}
	if in.ID != "" {
		meta["interaction_id"] = in.ID
	}
	if len(in.Usage) > 0 {
		meta["usage"] = in.Usage
	}
	if id := resp.Header.Get("X-LLM-Accounting-ID"); id != "" {
		meta["accounting_id"] = id
	}
	if len(problems) > 0 {
		meta["errors"] = problems
	}
	return pics, said, meta, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
