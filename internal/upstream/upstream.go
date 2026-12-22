// Package upstream sends requests either through simple-llm-proxy (the
// normal case: one app key, the proxy holds the provider keys) or straight to
// OpenAI, Google and ElevenLabs with their own keys ("direct" mode). Providers use the
// same paths either way; only the base URL, auth header and model naming
// differ.
package upstream

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// Provider is an upstream API family.
type Provider string

const (
	OpenAI     Provider = "openai"
	ElevenLabs Provider = "elevenlabs"
	Google     Provider = "google"
)

// DirectProviders lists the providers called directly in direct mode.
var DirectProviders = []Provider{OpenAI, Google, ElevenLabs}

// Endpoint is where one provider's requests go in the current mode.
type Endpoint struct {
	Provider Provider    `json:"provider"`
	Mode     config.Mode `json:"mode"`
	BaseURL  string      `json:"base_url"`
	// KeyVar is the variable holding the key for this endpoint.
	KeyVar string `json:"key_var"`
	// AuthHeader is "Authorization" (Bearer), "xi-api-key" or "x-goog-api-key".
	AuthHeader string `json:"auth_header"`
}

// Client is an authenticated client for the configured mode.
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

// Mode is the configured mode.
func (c *Client) Mode() config.Mode { return c.cfg.Mode }

// Direct reports whether requests skip the proxy.
func (c *Client) Direct() bool { return c.cfg.Mode == config.ModeDirect }

// Endpoint for a provider in the current mode.
func (c *Client) Endpoint(p Provider) Endpoint {
	if !c.Direct() {
		return Endpoint{Provider: p, Mode: config.ModeProxy, BaseURL: c.cfg.ProxyURL, KeyVar: "MEDIAGEN_PROXY_KEY", AuthHeader: "Authorization"}
	}
	if p == ElevenLabs {
		return Endpoint{Provider: p, Mode: config.ModeDirect, BaseURL: c.cfg.ElevenLabsURL, KeyVar: "MEDIAGEN_ELEVENLABS_API_KEY", AuthHeader: "xi-api-key"}
	}
	if p == Google {
		return Endpoint{Provider: p, Mode: config.ModeDirect, BaseURL: c.cfg.GoogleURL, KeyVar: "MEDIAGEN_GOOGLE_API_KEY", AuthHeader: "x-goog-api-key"}
	}
	return Endpoint{Provider: p, Mode: config.ModeDirect, BaseURL: c.cfg.OpenAIURL, KeyVar: "MEDIAGEN_OPENAI_API_KEY", AuthHeader: "Authorization"}
}

// checkURL fails when proxy mode is used without MEDIAGEN_PROXY_URL.
func (c *Client) checkURL(p Provider) error {
	if c.Endpoint(p).BaseURL != "" {
		return nil
	}
	return errs.New(errs.Config, "MEDIAGEN_PROXY_URL is not set: mediagen doesn't know where your simple-llm-proxy is").
		With("mode", fmt.Sprintf("%s (%s)", c.cfg.Mode, c.cfg.ModeReason)).
		With("config file", config.Path()).
		Hint("put url = \"https://your-proxy.example.com\" under [proxy] in the config file, or export MEDIAGEN_PROXY_URL (base URL only)").
		Hint("or use direct mode (the default): remove mode = \"proxy\" / MEDIAGEN_MODE, or pass --mode direct, with OpenAI / Google / ElevenLabs keys set").
		Hint("`mediagen help config` lists every setting")
}

// Describe is a short human description of where a provider's calls go.
func (c *Client) Describe(p Provider) string {
	ep := c.Endpoint(p)
	if ep.Mode == config.ModeProxy {
		if ep.BaseURL == "" {
			return "simple-llm-proxy (MEDIAGEN_PROXY_URL not set)"
		}
		return "simple-llm-proxy at " + ep.BaseURL
	}
	return string(p) + " directly at " + ep.BaseURL
}

// Response is a successful reply.
type Response struct {
	Status      int
	Body        []byte
	ContentType string
	Header      http.Header
	Elapsed     time.Duration
}

// Key returns the key for a provider's endpoint, or a verbose config error.
func (c *Client) Key(p Provider) (string, error) {
	ep := c.Endpoint(p)
	if err := c.checkURL(p); err != nil {
		return "", err
	}
	k, err := config.Value(ep.KeyVar)
	if err != nil {
		return "", err
	}
	if k != "" {
		return k, nil
	}
	e := errs.New(errs.Config, "no key for %s: %s is not set", c.Describe(p), ep.KeyVar).
		With("mode", fmt.Sprintf("%s (%s)", c.cfg.Mode, c.cfg.ModeReason))
	if ep.Mode == config.ModeProxy {
		e.With("config file", config.Path()).
			Hint("put key = \"...\" under [proxy] in the config file, or export MEDIAGEN_PROXY_KEY=<app key> (SIMPLE_LLM_PROXY_KEY and ELEVENLABS_PROXY_KEY also work)").
			Hint("or use direct mode (the default) with OpenAI / Google / ElevenLabs keys")
	} else {
		e.With("provider", string(p))
		e.With("config file", config.Path())
		e.Hint("put api_key = \"...\" under [%s] in the config file (`mediagen config init` creates it)", p).
			Hint("or export %s=<key> (or the plain %s)", ep.KeyVar, config.PlainName(ep.KeyVar)).
			Hint("or go through a simple-llm-proxy instead: mode = \"proxy\" with [proxy] url and key set")
	}
	return "", e.Hint("`mediagen config` shows every setting and where it came from; `mediagen help config` documents them")
}

func (c *Client) do(ctx context.Context, p Provider, method, path string, query url.Values, body io.Reader, contentType string, op string) (*Response, error) {
	ep := c.Endpoint(p)
	key, err := c.Key(p)
	if err != nil {
		return nil, err
	}
	u := ep.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, errs.Wrap(errs.Config, err, "could not build the request URL").With("url", u)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if ep.AuthHeader == "Authorization" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		req.Header.Set(ep.AuthHeader, key)
	}
	req.Header.Set("User-Agent", "mediagen")
	start := time.Now()
	resp, err := c.http.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return nil, networkError(err, ep, method, u, op, elapsed, c.cfg.Timeout)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, networkError(err, ep, method, u, op, elapsed, c.cfg.Timeout)
	}
	if resp.StatusCode/100 != 2 {
		return nil, httpError(ep, method, u, op, resp, data, elapsed)
	}
	return &Response{Status: resp.StatusCode, Body: data, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header, Elapsed: elapsed}, nil
}

// PostJSON posts a JSON body. op names the operation for error messages.
func (c *Client) PostJSON(ctx context.Context, p Provider, op, path string, query url.Values, body any) (*Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "could not encode the request body")
	}
	return c.do(ctx, p, http.MethodPost, path, query, bytes.NewReader(data), "application/json", op)
}

// Get fetches a path.
func (c *Client) Get(ctx context.Context, p Provider, op, path string) (*Response, error) {
	return c.GetQuery(ctx, p, op, path, nil)
}

// GetQuery fetches a path with query parameters.
func (c *Client) GetQuery(ctx context.Context, p Provider, op, path string, query url.Values) (*Response, error) {
	return c.do(ctx, p, http.MethodGet, path, query, nil, "", op)
}

// FilePart is a file field in a multipart request.
type FilePart struct {
	Field string
	Path  string
}

// PostMultipart posts form fields and files.
func (c *Client) PostMultipart(ctx context.Context, p Provider, op, path string, fields map[string]string, files []FilePart) (*Response, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := w.WriteField(k, fields[k]); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "could not encode form field %s", k)
		}
	}
	for _, f := range files {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, errs.Wrap(errs.IO, err, "could not read input image for %q", f.Field).
				With("path", f.Path).
				Hint("paths are on the machine running mediagen; use an absolute path or one relative to %s", cwd()).
				Hint("~ is expanded; check the file exists and is readable")
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, filepath.Base(f.Path)))
		h.Set("Content-Type", mimeForPath(f.Path, data))
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "could not encode %s", f.Path)
		}
		if _, err := part.Write(data); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "could not encode %s", f.Path)
		}
	}
	if err := w.Close(); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "could not finish the multipart body")
	}
	return c.do(ctx, p, http.MethodPost, path, nil, &buf, w.FormDataContentType(), op)
}

func cwd() string {
	d, _ := os.Getwd()
	return d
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

// Models lists the proxy aliases this app key may use (GET /v1/models). In
// direct mode it returns (nil, nil): providers there use fixed defaults. A
// successful answer is cached.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	if c.Direct() {
		return nil, nil
	}
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	if c.models != nil {
		return c.models, nil
	}
	resp, err := c.Get(ctx, OpenAI, "list proxy models", "/v1/models")
	if err != nil {
		return nil, err
	}
	ids, err := ParseModelList(resp.Body)
	if err != nil {
		return nil, err
	}
	c.models = ids
	return ids, nil
}

// ModelsPath is where a provider lists its models. The proxy answers
// /v1/models for all of them.
func (c *Client) ModelsPath(p Provider) string {
	if c.Direct() && p == Google {
		return "/v1beta/models?pageSize=1000"
	}
	return "/v1/models"
}

// ParseModelList reads {"data":[{"id":...}]} (OpenAI and the proxy),
// {"models":[{"name":"models/..."}]} (Google) or [{"model_id":...}]
// (ElevenLabs).
func ParseModelList(body []byte) ([]string, error) {
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	var ids []string
	if err := json.Unmarshal(body, &list); err == nil {
		for _, m := range list.Data {
			ids = append(ids, m.ID)
		}
		for _, m := range list.Models {
			ids = append(ids, strings.TrimPrefix(m.Name, "models/"))
		}
	} else {
		var el []struct {
			ModelID string `json:"model_id"`
		}
		if err2 := json.Unmarshal(body, &el); err2 != nil {
			return nil, errs.Wrap(errs.Upstream, err, "the model list was not JSON in a known shape").
				With("body", truncate(string(body), 300))
		}
		for _, m := range el {
			ids = append(ids, m.ModelID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// --- error construction ---------------------------------------------------

func networkError(err error, ep Endpoint, method, u, op string, elapsed, timeout time.Duration) *errs.Error {
	e := errs.Wrap(errs.Network, err, "could not reach %s", hostOf(u)).
		With("operation", op).
		With("request", method+" "+redact(u)).
		With("mode", ep.Mode).
		With("elapsed", elapsed.Round(time.Millisecond).String())
	var dns *net.DNSError
	var opErr *net.OpError
	var certErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		e.Message = fmt.Sprintf("request to %s timed out", hostOf(u))
		e.With("timeout", timeout.String()).
			Hint("music and large images can take minutes; raise MEDIAGEN_TIMEOUT (now %s), e.g. MEDIAGEN_TIMEOUT=20m", timeout).
			Hint("check the server is up: curl -sS %s/health (proxy) or `mediagen doctor`", ep.BaseURL)
	case errors.Is(err, context.Canceled):
		e.Message = "request cancelled"
		e.Hint("the call was interrupted (Ctrl-C, or the MCP client cancelled it)")
	case errors.As(err, &dns):
		e.Hint("the host name %q did not resolve: check the URL for typos and that you are online / on the VPN", dns.Name)
		e.Hint("the URL comes from %s", ep.urlVar())
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostErr):
		e.Hint("TLS certificate verification failed: the server's certificate is not trusted for this host")
		e.Hint("if a corporate proxy intercepts TLS, add its CA to the system trust store (or SSL_CERT_FILE)")
	case errors.As(err, &opErr) && strings.Contains(err.Error(), "refused"):
		e.Hint("nothing is listening at %s: is the proxy running and the port right?", hostOf(u))
	default:
		e.Hint("check the URL (%s) and your network; `mediagen doctor` runs a step-by-step connection test", ep.urlVar())
	}
	if os.Getenv("HTTPS_PROXY") != "" || os.Getenv("https_proxy") != "" {
		e.With("https_proxy", "set (an outbound HTTP proxy is in use and may be blocking this host)")
	}
	return e
}

func (ep Endpoint) urlVar() string {
	if ep.Mode == config.ModeProxy {
		return "MEDIAGEN_PROXY_URL"
	}
	if ep.Provider == ElevenLabs {
		return "MEDIAGEN_ELEVENLABS_BASE_URL"
	}
	if ep.Provider == Google {
		return "MEDIAGEN_GOOGLE_BASE_URL"
	}
	return "MEDIAGEN_OPENAI_BASE_URL"
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func httpError(ep Endpoint, method, u, op string, resp *http.Response, body []byte, elapsed time.Duration) *errs.Error {
	msg, code := errorMessage(body)
	kind := errs.Upstream
	lower := strings.ToLower(msg + " " + code)
	// Google answers a bad key with 400.
	badKey := resp.StatusCode == 401 || resp.StatusCode == 400 && strings.Contains(lower, "api key")
	if badKey || resp.StatusCode == 403 {
		kind = errs.Auth
	}
	who := "the proxy"
	if ep.Mode == config.ModeDirect {
		who = string(ep.Provider)
	}
	summary := fmt.Sprintf("%s returned HTTP %d %s", who, resp.StatusCode, http.StatusText(resp.StatusCode))
	if msg != "" {
		summary += ": " + msg
	}
	e := errs.New(kind, "%s", summary).
		With("operation", op).
		With("request", method+" "+redact(u)).
		With("mode", ep.Mode).
		With("status", resp.StatusCode).
		With("error_code", code).
		With("elapsed", elapsed.Round(time.Millisecond).String())
	for _, h := range []string{"X-LLM-Accounting-ID", "X-Request-Id", "Request-Id", "Retry-After"} {
		if v := resp.Header.Get(h); v != "" {
			e.With(strings.ToLower(h), v)
		}
	}
	if msg == "" {
		e.With("body", truncate(strings.TrimSpace(string(body)), 600))
	}
	switch {
	case badKey:
		e.Hint("the key in %s was rejected: it may be mistyped, revoked, or for a different server", ep.KeyVar)
		if ep.Mode == config.ModeProxy {
			e.Hint("create or check app keys in the simple-llm-proxy admin UI (%s)", ep.BaseURL)
		}
	case resp.StatusCode == 403 && strings.Contains(lower, "model"):
		e.Hint("this key is not allowed to use that model: add it to the app key's allowed_models in the proxy, or pick another")
		e.Hint("`mediagen models` lists the models this key may use")
	case resp.StatusCode == 403:
		e.Hint("the key is valid but not permitted to do this (allowed models, budget, or plan tier)")
	case resp.StatusCode == 404 && (strings.Contains(lower, "model") || code == "model_not_found"):
		e.Hint("no such model: in proxy mode \"model\" is a proxy alias (model_name), not a provider id")
		e.Hint("`mediagen models` lists the aliases this key may use; set \"model\" or MEDIAGEN_*_MODEL to one")
	case resp.StatusCode == 404:
		e.Hint("the path does not exist on this server: is %s the right base URL (no trailing /v1 needed)?", ep.urlVar())
		if ep.Mode == config.ModeProxy {
			e.Hint("an older simple-llm-proxy may not have this route yet; update the proxy")
		}
	case resp.StatusCode == 400 || resp.StatusCode == 422:
		e.Hint("the provider rejected an argument; read the message above, then `mediagen help <tool>` for each field's allowed values")
		e.Hint("some fields only work with some models (e.g. quality xhigh, transparent background, output_compression with png)")
	case resp.StatusCode == 413:
		e.Hint("the request is too large: use smaller or fewer input images")
	case resp.StatusCode == 429 && strings.Contains(lower, "budget"):
		e.Hint("the app key's budget in the proxy is used up; raise it in the proxy admin UI or wait for the period to reset")
	case resp.StatusCode == 429:
		e.Hint("rate limited or out of quota/credits; wait and retry (see retry-after), or check the provider account's usage")
	case resp.StatusCode >= 500:
		e.Hint("the server or the provider behind it failed; retrying in a moment often works")
		if ep.Mode == config.ModeProxy {
			e.Hint("the proxy's admin logs show the upstream error in full (look up the accounting id above)")
		}
	}
	return e
}

// errorMessage pulls a message and code out of the common error shapes:
// {"error":{"message","code","type"}}, {"error":"..."}, {"detail":{"message","status"}},
// {"detail":[{"msg","loc"}]} and {"message":...}. Google sometimes wraps the
// first in a one-element array.
func errorMessage(body []byte) (msg, code string) {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		var list []map[string]any
		if json.Unmarshal(body, &list) != nil || len(list) == 0 {
			return "", ""
		}
		v = list[0]
	}
	pick := func(m map[string]any) (string, string) {
		s, _ := m["message"].(string)
		c, _ := m["code"].(string)
		if c == "" {
			c, _ = m["status"].(string)
		}
		if c == "" {
			c, _ = m["type"].(string)
		}
		return s, c
	}
	for _, k := range []string{"error", "detail"} {
		switch e := v[k].(type) {
		case string:
			return e, ""
		case map[string]any:
			if s, c := pick(e); s != "" {
				return s, c
			}
			b, _ := json.Marshal(e)
			return string(b), ""
		case []any:
			var parts []string
			for _, item := range e {
				if m, ok := item.(map[string]any); ok {
					s, _ := m["msg"].(string)
					if loc, ok := m["loc"].([]any); ok {
						var ls []string
						for _, l := range loc {
							ls = append(ls, fmt.Sprint(l))
						}
						s = strings.Join(ls, ".") + ": " + s
					}
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, "; "), "validation_error"
		}
	}
	return pick(v)
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return u
}

// redact drops query values that could carry secrets.
func redact(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	p.User = nil
	return p.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
