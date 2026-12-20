package comfyui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// DefaultURL is where ComfyUI listens out of the box.
const DefaultURL = "http://127.0.0.1:8188"

// Client talks to one ComfyUI server over its own HTTP API.
type Client struct {
	Base    string // no trailing slash
	Token   string // optional bearer token, for a ComfyUI behind a login proxy
	Timeout time.Duration
	HTTP    *http.Client
}

// NewClient reads MEDIAGEN_COMFYUI_URL and MEDIAGEN_COMFYUI_TOKEN.
func NewClient(timeout time.Duration) (*Client, error) {
	base := config.Raw("MEDIAGEN_COMFYUI_URL")
	if base == "" {
		base = DefaultURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errs.New(errs.Config, "MEDIAGEN_COMFYUI_URL is not an http(s) URL").
			With("value", base).With("set by", config.Source("MEDIAGEN_COMFYUI_URL")).
			Hint("use the address ComfyUI prints at start-up, e.g. %s", DefaultURL)
	}
	token, err := config.Value("MEDIAGEN_COMFYUI_TOKEN")
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, Timeout: timeout, HTTP: &http.Client{}}, nil
}

// do sends one request and returns the body of a 2xx response. what names
// the step for errors ("queue the workflow").
func (c *Client) do(ctx context.Context, what, method, path, ctype string, body io.Reader) ([]byte, http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return nil, nil, errs.Wrap(errs.Internal, err, "could not build the request to %s", what)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		e := errs.Wrap(errs.Network, err, "could not reach ComfyUI to %s", what).
			With("url", c.Base+path)
		if errors.Is(err, context.DeadlineExceeded) {
			e.Hint("ComfyUI did not answer within %s; it may be busy loading a model", c.Timeout)
		}
		return nil, nil, e.
			Hint("check ComfyUI is running and listening on %s (it prints its address at start-up)", c.Base).
			Hint("set MEDIAGEN_COMFYUI_URL, or url under [comfyui] in %s, if it runs elsewhere", config.Path()).
			Hint("ComfyUI only listens on 127.0.0.1 unless started with --listen")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<30))
	if err != nil {
		return nil, nil, errs.Wrap(errs.Network, err, "the connection to ComfyUI broke while reading the answer to %s", what).
			With("url", c.Base+path)
	}
	if resp.StatusCode/100 != 2 {
		kind := errs.Upstream
		e := errs.New(kind, "ComfyUI refused to %s: HTTP %d", what, resp.StatusCode).
			With("url", c.Base+path).With("body", truncate(string(b), 600))
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			e.Kind = errs.Auth
			e.Hint("something in front of ComfyUI wants a login; set MEDIAGEN_COMFYUI_TOKEN (sent as a Bearer token)")
		}
		return b, resp.Header, e
	}
	return b, resp.Header, nil
}

// ObjectInfo is GET /object_info: every node class ComfyUI has loaded and
// its inputs, including the files each model loader can see.
func (c *Client) ObjectInfo(ctx context.Context) (map[string]NodeInfo, error) {
	b, _, err := c.do(ctx, "list its nodes (GET /object_info)", http.MethodGet, "/object_info", "", nil)
	if err != nil {
		return nil, err
	}
	var info map[string]NodeInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return nil, errs.Wrap(errs.Upstream, err, "GET /object_info did not return the JSON ComfyUI normally sends").
			With("url", c.Base).With("body", truncate(string(b), 300)).
			Hint("check MEDIAGEN_COMFYUI_URL points at ComfyUI itself, not another web app")
	}
	return info, nil
}

// NodeInfo is one node class from /object_info.
type NodeInfo struct {
	Input struct {
		Required map[string]json.RawMessage `json:"required"`
		Optional map[string]json.RawMessage `json:"optional"`
	} `json:"input"`
	Category    string `json:"category"`
	DisplayName string `json:"display_name"`
	OutputNode  bool   `json:"output_node"`
}

// Choices returns the allowed values of a combo input, and whether the
// input is a combo at all. Both the old form ([["a","b"], {...}]) and the
// newer one (["COMBO", {"options": [...]}]) are understood.
func (n NodeInfo) Choices(input string) ([]string, bool) {
	raw, ok := n.Input.Required[input]
	if !ok {
		raw, ok = n.Input.Optional[input]
	}
	if !ok {
		return nil, false
	}
	var spec []json.RawMessage
	if json.Unmarshal(raw, &spec) != nil || len(spec) == 0 {
		return nil, false
	}
	var list []any
	if json.Unmarshal(spec[0], &list) == nil {
		return stringsOf(list), true
	}
	var name string
	if json.Unmarshal(spec[0], &name) == nil && name == "COMBO" && len(spec) > 1 {
		var opts struct {
			Options []any `json:"options"`
		}
		if json.Unmarshal(spec[1], &opts) == nil {
			return stringsOf(opts.Options), true
		}
	}
	return nil, false
}

func stringsOf(list []any) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		} else {
			out = append(out, fmt.Sprint(v))
		}
	}
	return out
}

// queueResponse is the answer to POST /prompt.
type queueResponse struct {
	PromptID   string                     `json:"prompt_id"`
	Number     int                        `json:"number"`
	NodeErrors map[string]json.RawMessage `json:"node_errors"`
	Error      json.RawMessage            `json:"error"`
}

// Queue posts an API-format graph to /prompt and returns its prompt id.
func (c *Client) Queue(ctx context.Context, graph Graph, clientID string) (string, error) {
	body, _ := json.Marshal(map[string]any{"prompt": graph, "client_id": clientID})
	b, _, err := c.do(ctx, "queue the workflow (POST /prompt)", http.MethodPost, "/prompt", "application/json", bytes.NewReader(body))
	var qr queueResponse
	_ = json.Unmarshal(b, &qr)
	if err != nil {
		e := errs.As(err)
		if len(qr.Error) > 0 || len(qr.NodeErrors) > 0 {
			e.Kind = errs.Validation
			e.Message = "ComfyUI rejected the workflow"
			var top struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Details string `json:"details"`
			}
			if json.Unmarshal(qr.Error, &top) == nil && top.Message != "" {
				e.Message += ": " + top.Message
				if top.Details != "" {
					e.With("details", top.Details)
				}
			}
			for id, ne := range qr.NodeErrors {
				e.With("node "+id, nodeErrorText(ne))
			}
			e.Hint("run comfyui_workflows with this workflow's name to see what it needs and what is missing")
			e.Hint("open the workflow in ComfyUI's editor; the same nodes are outlined in red there")
		}
		return "", e
	}
	if qr.PromptID == "" {
		return "", errs.New(errs.Upstream, "ComfyUI accepted the workflow but returned no prompt_id").
			With("body", truncate(string(b), 300))
	}
	return qr.PromptID, nil
}

// nodeErrorText flattens one entry of node_errors into a line.
func nodeErrorText(raw json.RawMessage) string {
	var ne struct {
		ClassType string `json:"class_type"`
		Errors    []struct {
			Message string `json:"message"`
			Details string `json:"details"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &ne) != nil || len(ne.Errors) == 0 {
		return truncate(string(raw), 300)
	}
	var parts []string
	for _, e := range ne.Errors {
		s := e.Message
		if e.Details != "" {
			s += " (" + e.Details + ")"
		}
		parts = append(parts, s)
	}
	return ne.ClassType + ": " + strings.Join(parts, "; ")
}

// HistoryEntry is one prompt in GET /history/{id}.
type HistoryEntry struct {
	Status struct {
		StatusStr string            `json:"status_str"`
		Completed bool              `json:"completed"`
		Messages  []json.RawMessage `json:"messages"`
	} `json:"status"`
	Outputs map[string]map[string]json.RawMessage `json:"outputs"`
}

// History returns the prompt's entry, or nil while it is still queued or running.
func (c *Client) History(ctx context.Context, promptID string) (*HistoryEntry, error) {
	b, _, err := c.do(ctx, "read the job's result (GET /history)", http.MethodGet, "/history/"+url.PathEscape(promptID), "", nil)
	if err != nil {
		return nil, err
	}
	var h map[string]*HistoryEntry
	if err := json.Unmarshal(b, &h); err != nil {
		return nil, errs.Wrap(errs.Upstream, err, "GET /history returned something other than JSON").
			With("body", truncate(string(b), 300))
	}
	return h[promptID], nil
}

// OutputFile is one file a node produced.
type OutputFile struct {
	Node      string `json:"node"`
	Key       string `json:"key"` // images, audio, gifs, videos...
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"` // output, temp or input
}

// View downloads one output file through GET /view.
func (c *Client) View(ctx context.Context, f OutputFile) ([]byte, string, error) {
	q := url.Values{"filename": {f.Filename}, "subfolder": {f.Subfolder}, "type": {f.Type}}
	b, h, err := c.do(ctx, "download "+f.Filename+" (GET /view)", http.MethodGet, "/view?"+q.Encode(), "", nil)
	if err != nil {
		return nil, "", err
	}
	return b, h.Get("Content-Type"), nil
}

// Upload sends a local file to ComfyUI's input folder (POST /upload/image,
// which takes any file type) and returns the name a Load* node should use.
func (c *Client) Upload(ctx context.Context, path string) (string, error) {
	path = config.ExpandHome(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errs.Wrap(errs.IO, err, "could not read the file to upload to ComfyUI").With("path", path).
			Hint("paths are on the machine running mediagen; ~ is expanded")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("image", filepath.Base(path))
	fw.Write(data)
	mw.WriteField("type", "input")
	mw.WriteField("overwrite", "true")
	mw.Close()
	b, _, err := c.do(ctx, "upload "+filepath.Base(path)+" (POST /upload/image)", http.MethodPost, "/upload/image", mw.FormDataContentType(), &buf)
	if err != nil {
		return "", err
	}
	var ur struct {
		Name      string `json:"name"`
		Subfolder string `json:"subfolder"`
	}
	if json.Unmarshal(b, &ur) != nil || ur.Name == "" {
		return "", errs.New(errs.Upstream, "ComfyUI's upload answer had no file name").With("body", truncate(string(b), 300))
	}
	if ur.Subfolder != "" {
		return ur.Subfolder + "/" + ur.Name, nil
	}
	return ur.Name, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
