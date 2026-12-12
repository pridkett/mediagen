package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/diag"
)

const helpConnections = "mediagen help connections"

func missingKey(ep config.Endpoint) *diag.Error {
	e := &diag.Error{Code: "missing_key", Message: fmt.Sprintf("no credential for %s: %s is not set", ep.Name, ep.KeyVar),
		Details: map[string]any{"variable": ep.KeyVar, "also_reads": strings.Join(config.Fallbacks(ep.KeyVar), ", "), "server": ep.BaseURL},
		Help:    helpConnections, Exit: diag.ExitConfig}
	if ep.Direct() {
		e.Causes = []string{"Direct mode needs your own " + ep.Name + " key; the proxy app key does not work there."}
		e.Fixes = []string{"export " + ep.KeyVar + "='<your " + ep.Name + " key>', or an op://vault/item/field reference to it.",
			"Or go back to the proxy: unset MEDIAGEN_MODE and drop --mode direct."}
		return e
	}
	e.Causes = []string{"The variable isn't exported in this shell, or isn't in the `env` block of the MCP client's config."}
	e.Fixes = []string{"export " + ep.KeyVar + "='<app key issued by simple-llm-proxy>'",
		"Or use a 1Password reference: export " + ep.KeyVar + "='op://vault/item/field'",
		"Then run `mediagen doctor` to test it."}
	for _, v := range []string{"MEDIAGEN_OPENAI_KEY", "MEDIAGEN_ELEVENLABS_KEY"} {
		if src := config.Source(v); src != "" {
			e.Fixes = append(e.Fixes, src+" is set, so `--mode direct` would also work. That bills your own account, not the proxy.")
			break
		}
	}
	return e
}

// networkError explains a request that got no HTTP answer.
func networkError(ep config.Endpoint, cfg *config.Config, req *http.Request, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	e := &diag.Error{Code: "network_error", Message: fmt.Sprintf("could not reach %s at %s", ep.Name, ep.BaseURL),
		Details: map[string]any{"request": req.Method + " " + req.URL.String(), "cause": err.Error()},
		Help:    helpConnections, Exit: diag.ExitNetwork, Err: err}
	var dns *net.DNSError
	var ne net.Error
	low := strings.ToLower(err.Error())
	switch {
	case errors.As(err, &dns):
		e.Code = "dns_failed"
		e.Causes = []string{"The host name " + req.URL.Hostname() + " does not resolve: a typo in " + ep.URLVar + ", no network, or a VPN that is off.",
			"A sandbox is blocking network access."}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		e.Code = "timeout"
		e.Message = fmt.Sprintf("%s did not answer in time", ep.Name)
		e.Details["timeout"] = cfg.Timeout.String()
		e.Causes = []string{"A long generation (music, high quality images) took more than the timeout.", "The server is overloaded or a firewall is dropping packets."}
		e.Fixes = []string{"Raise the limit: export MEDIAGEN_TIMEOUT=20m",
			"Before retrying a generation, remember that the first one may have finished on the server and been billed."}
	case strings.Contains(low, "connection refused"):
		e.Code = "connection_refused"
		e.Causes = []string{"Nothing is listening at that address: the server is down, or the port in " + ep.URLVar + " is wrong."}
	case strings.Contains(low, "x509"), strings.Contains(low, "tls"):
		e.Code = "tls_failed"
		e.Causes = []string{"The certificate isn't trusted, or the URL should be http:// rather than https:// (or the reverse)."}
	default:
		e.Causes = []string{"The network is down, or something between here and the server closed the connection."}
	}
	e.Fixes = append(e.Fixes, "Check the address: mediagen config",
		"Try it without mediagen: curl -i "+ep.BaseURL+pingPath(ep),
		"Run `mediagen doctor` to test each step.")
	return e
}

func pingPath(ep config.Endpoint) string {
	if ep.Direct() {
		return "/v1/models"
	}
	return "/health"
}

// upstream is the useful part of an error body.
type upstream struct{ message, code, kind, requestID string }

// parseError reads the common error shapes: {"error":{"message","code","type"}}
// (the proxy, OpenAI), {"detail":{"message","status"}} (ElevenLabs),
// {"detail":[{"loc","msg"}]} (validation), and plain strings.
func parseError(body []byte) upstream {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return upstream{}
	}
	str := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	for _, k := range []string{"error", "detail"} {
		switch e := v[k].(type) {
		case string:
			return upstream{message: e}
		case map[string]any:
			u := upstream{message: str(e, "message"), code: str(e, "code", "status"), kind: str(e, "type"), requestID: str(e, "request_id")}
			if u.message == "" {
				b, _ := json.Marshal(e)
				u.message = string(b)
			}
			return u
		case []any:
			var parts []string
			for _, it := range e {
				if m, ok := it.(map[string]any); ok {
					loc, _ := json.Marshal(m["loc"])
					parts = append(parts, strings.TrimSpace(string(loc)+" "+str(m, "msg")))
				}
			}
			return upstream{message: strings.Join(parts, "; "), code: "validation_error"}
		}
	}
	return upstream{message: str(v, "message"), code: str(v, "code")}
}

// apiError explains a non-2xx answer.
func apiError(ep config.Endpoint, req *http.Request, resp *http.Response, body []byte) *diag.Error {
	u := parseError(body)
	status := resp.StatusCode
	msg := u.message
	if msg == "" {
		msg = http.StatusText(status)
	}
	e := &diag.Error{Code: u.code, Message: fmt.Sprintf("%s answered HTTP %d: %s", ep.Name, status, msg),
		Details: map[string]any{"request": req.Method + " " + req.URL.String(), "http_status": status},
		Help:    helpConnections, Exit: diag.ExitAPI}
	if u.kind != "" {
		e.Details["error_type"] = u.kind
	}
	if u.requestID != "" {
		e.Details["request_id"] = u.requestID
	}
	for key, h := range map[string]string{"request_id": "X-Request-Id", "accounting_id": "X-LLM-Accounting-ID", "retry_after": "Retry-After"} {
		if v := resp.Header.Get(h); v != "" {
			e.Details[key] = v
		}
	}
	if raw := strings.TrimSpace(string(body)); raw != "" {
		e.Details["response_body"] = truncate(raw, 2000)
	}
	fallback := fmt.Sprintf("http_%d", status)
	switch {
	case u.code == "missing_permissions" || strings.Contains(u.message, "missing the permission"):
		e.Code = "missing_permissions"
		e.Causes = []string{"The key is real, but it was created without the permission this call needs."}
		e.Fixes = []string{"Edit the key's permissions in the " + ep.Name + " dashboard. `mediagen doctor` needs models_read; generation needs the matching feature."}
	case status == 401:
		e.Code = "invalid_api_key" // providers name this differently
		if u.code != "" && u.code != e.Code {
			e.Details["server_code"] = u.code
		}
		src := config.Source(ep.KeyVar)
		e.Details["key_from"] = src
		e.Causes = []string{"The key in " + src + " is mistyped, expired or revoked.", "It is a key for something else. " + keyKind(ep)}
		e.Fixes = []string{"See which key is in use: mediagen config", "Replace it, then run `mediagen doctor`."}
	case status == 403:
		fallback = "forbidden"
		e.Causes = []string{"The key is valid but may not use this model or route."}
		e.Fixes = []string{"List what the key may use: mediagen models"}
		if !ep.Direct() {
			e.Fixes = append(e.Fixes, "Add the alias to the app key's allowed_models in simple-llm-proxy.")
		}
	case status == 402, u.code == "quota_exceeded", u.code == "insufficient_quota", u.code == "budget_exceeded":
		fallback = "payment_required"
		e.Causes = []string{"The account or app key has run out of budget or credits, or its plan doesn't cover this request (music and some output formats need a paid plan)."}
		e.Fixes = []string{"Check the budget on the app key in simple-llm-proxy, then the provider account behind it.", "Try a cheaper output_format such as mp3_44100_128, or quality=low for images."}
	case status == 429:
		fallback = "rate_limited"
		e.Causes = []string{"Too many requests in a short time, for this key or for the account behind it."}
		e.Fixes = []string{"Wait (see retry_after in the details, if present), then retry. Run generations one at a time."}
	case u.code == "model_not_found":
		e.Causes = []string{"The model name is misspelled, or this key can't see it."}
		e.Fixes = []string{"List valid names: mediagen models", "Pass one with --set model=NAME, or leave model out to use the default."}
	case status == 404:
		fallback = "not_found"
		e.Causes = []string{ep.URLVar + " points at something that isn't " + ep.Name + ", or at a version without this route.", "An ID in the request (voice_id, song_id) doesn't exist."}
		e.Fixes = []string{"Check the address with `mediagen config` and `mediagen doctor`."}
	case status == 400, status == 413, status == 422:
		fallback = "bad_request"
		e.Causes = []string{"The server refused a field or a combination of fields. Its message above usually names it.", "The chosen model doesn't support an option that others do."}
		e.Fixes = []string{"Compare the payload (--dry-run prints it) with the field list in the help for this command.", "Remove optional fields until it works, then add them back."}
		e.Help = "mediagen help payloads"
	case status >= 500:
		fallback = "server_error"
		e.Causes = []string{"A failure on the server's side, usually temporary."}
		if !ep.Direct() {
			e.Causes = append(e.Causes, "The proxy couldn't get an answer from the provider behind it. Its logs have the reason; search for the request_id.")
		}
		e.Fixes = []string{"Retry in a minute.", "If it persists, run `mediagen doctor`."}
	}
	if e.Code == "" {
		e.Code = fallback
	}
	return e
}

func keyKind(ep config.Endpoint) string {
	if ep.Direct() {
		return "Direct mode needs a real " + ep.Name + " key, not a proxy app key."
	}
	return "Proxy mode needs an app key issued by simple-llm-proxy, not an OpenAI or ElevenLabs key."
}

// notAPI explains a 2xx answer that isn't the expected JSON.
func notAPI(ep config.Endpoint, req *http.Request, resp *Response, err error) *diag.Error {
	return &diag.Error{Code: "unexpected_response", Message: fmt.Sprintf("%s answered, but not with a model list", ep.BaseURL),
		Details: map[string]any{"request": req.Method + " " + req.URL.String(), "content_type": resp.ContentType, "parse_error": err.Error(), "response_body": truncate(string(resp.Body), 300)},
		Causes:  []string{ep.URLVar + " points at a web page or another service, not " + ep.Name + ".", "A login page or captive portal is in the way."},
		Fixes:   []string{"Check the address: mediagen config"},
		Help:    helpConnections, Exit: diag.ExitAPI, Err: err}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
