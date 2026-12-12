// Package api sends requests to the server behind a tool: simple-llm-proxy in
// proxy mode (the normal case), or OpenAI and ElevenLabs themselves in direct
// mode. Paths and bodies are the same either way; the base URL, the auth
// header and how a model is named differ.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/pridkett/mediagen/internal/config"
)

// Client is an authenticated client for one endpoint.
type Client struct {
	cfg  *config.Config
	ep   config.Endpoint
	http *http.Client

	modelsMu sync.Mutex
	models   []string
}

// New makes a client.
func New(cfg *config.Config, ep config.Endpoint) *Client {
	return &Client{cfg: cfg, ep: ep, http: &http.Client{Timeout: cfg.Timeout}}
}

// Endpoint says where this client sends requests.
func (c *Client) Endpoint() config.Endpoint { return c.ep }

// Response is a successful reply.
type Response struct {
	Body        []byte
	ContentType string
	Header      http.Header
}

// Key returns the endpoint's credential, or an error saying how to set it.
func (c *Client) Key() (string, error) {
	k, err := c.cfg.Secret(c.ep.KeyVar)
	if err != nil {
		return "", err
	}
	if k == "" {
		return "", missingKey(c.ep)
	}
	return k, nil
}

func (c *Client) do(req *http.Request) (*Response, error) {
	k, err := c.Key()
	if err != nil {
		return nil, err
	}
	req.Header.Set(c.ep.AuthHeader, c.ep.AuthPrefix+k)
	req.Header.Set("User-Agent", "mediagen")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, networkError(c.ep, c.cfg, req, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, networkError(c.ep, c.cfg, req, err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, apiError(c.ep, req, resp, bytes.ReplaceAll(body, []byte(k), []byte("[key]")))
	}
	return &Response{Body: body, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header}, nil
}

// Ping makes one unauthenticated request and returns the status. Any HTTP
// answer proves DNS, TLS and routing work; the proxy's /health answers 200.
func (c *Client) Ping(ctx context.Context) (string, int, error) {
	path := "/health"
	if c.ep.Direct() {
		path = "/v1/models"
	}
	u := c.ep.BaseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return u, 0, err
	}
	req.Header.Set("User-Agent", "mediagen")
	resp, err := c.http.Do(req)
	if err != nil {
		return u, 0, networkError(c.ep, c.cfg, req, err)
	}
	resp.Body.Close()
	return u, resp.StatusCode, nil
}

// PostJSON posts a JSON body to path (e.g. "/v1/images/generations").
func (c *Client) PostJSON(ctx context.Context, path string, query url.Values, body any) (*Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u := c.ep.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

// FilePart is a file field in a multipart request.
type FilePart struct {
	Field string
	Path  string
}

// PostMultipart posts form fields and files.
func (c *Client) PostMultipart(ctx context.Context, path string, fields map[string]string, files []FilePart) (*Response, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := w.WriteField(k, fields[k]); err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, err
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, filepath.Base(f.Path)))
		h.Set("Content-Type", mimeForPath(f.Path, data))
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ep.BaseURL+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.do(req)
}

func mimeForPath(p string, data []byte) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	return http.DetectContentType(data)
}

// Models lists the models this key may use (GET /v1/models). A successful
// answer is cached for the life of the client. ElevenLabs itself lists only
// its speech models there.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.models != nil {
		return c.models, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ep.BaseURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	// the proxy and OpenAI: {"data":[{"id":..}]}; ElevenLabs: [{"model_id":..}]
	type model struct {
		ID      string `json:"id"`
		ModelID string `json:"model_id"`
	}
	var list []model
	if trimmed := bytes.TrimSpace(resp.Body); len(trimmed) > 0 && trimmed[0] == '[' {
		err = json.Unmarshal(resp.Body, &list)
	} else {
		var wrapped struct {
			Data []model `json:"data"`
		}
		err = json.Unmarshal(resp.Body, &wrapped)
		list = wrapped.Data
	}
	if err != nil {
		return nil, notAPI(c.ep, req, resp, err)
	}
	models := make([]string, 0, len(list))
	for _, m := range list {
		if m.ID == "" {
			m.ID = m.ModelID
		}
		models = append(models, m.ID)
	}
	sort.Strings(models)
	c.models = models
	return models, nil
}
