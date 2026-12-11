// Package proxy talks to simple-llm-proxy. Every provider goes through it:
// the proxy holds the upstream keys, and mediagen only holds an app key.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// Client is an authenticated proxy client.
type Client struct {
	cfg  *config.Config
	http *http.Client

	modelsMu sync.Mutex
	models   []string
}

// New makes a client.
func New(cfg *config.Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
}

// BaseURL is the proxy's base URL.
func (c *Client) BaseURL() string { return c.cfg.ProxyURL }

// Response is a successful upstream reply.
type Response struct {
	Body        []byte
	ContentType string
	Header      http.Header
}

// Error is a non-2xx reply, with the proxy's message when it sent one.
type Error struct {
	Status  int
	Message string
	Body    string
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("proxy returned HTTP %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("proxy returned HTTP %d: %s", e.Status, e.Body)
}

func (c *Client) key() (string, error) {
	k, err := c.cfg.Secret("MEDIAGEN_PROXY_KEY")
	if err != nil {
		return "", err
	}
	if k == "" {
		return "", errors.New("MEDIAGEN_PROXY_KEY is not set (an app key for simple-llm-proxy, or an op:// reference to one)")
	}
	return k, nil
}

func (c *Client) do(req *http.Request) (*Response, error) {
	k, err := c.key()
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+k)
	req.Header.Set("User-Agent", "mediagen")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", req.URL.Path, err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, &Error{Status: resp.StatusCode, Message: errorMessage(body), Body: truncate(string(body), 500)}
	}
	return &Response{Body: body, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header}, nil
}

// errorMessage pulls a message out of the common error shapes
// ({"error":{"message":..}}, {"error":".."}, {"detail":{"message":..}}).
func errorMessage(body []byte) string {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	for _, k := range []string{"error", "detail"} {
		switch e := v[k].(type) {
		case string:
			return e
		case map[string]any:
			if m, ok := e["message"].(string); ok {
				return m
			}
			b, _ := json.Marshal(e)
			return string(b)
		}
	}
	if m, ok := v["message"].(string); ok {
		return m
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// PostJSON posts a JSON body to path (e.g. "/v1/images/generations").
func (c *Client) PostJSON(ctx context.Context, path string, query url.Values, body any) (*Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u := c.cfg.ProxyURL + path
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.ProxyURL+path, &buf)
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

// Models lists the aliases this app key may use (GET /v1/models). A
// successful answer is cached for the life of the client.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.models != nil {
		return c.models, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.ProxyURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &list); err != nil {
		return nil, fmt.Errorf("parsing /v1/models: %w", err)
	}
	models := make([]string, 0, len(list.Data))
	for _, m := range list.Data {
		models = append(models, m.ID)
	}
	sort.Strings(models)
	c.models = models
	return models, nil
}
