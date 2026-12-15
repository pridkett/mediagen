package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	_ "github.com/pridkett/mediagen/internal/providers/all"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

// setup makes a library with one sound and returns a running server.
func setup(t *testing.T, env map[string]string) (*httptest.Server, string) {
	t.Helper()
	for _, k := range []string{"MEDIAGEN_WEB_AUTH", "MEDIAGEN_WEB_USER_HEADER", "MEDIAGEN_WEB_ALLOWED_USERS", "MEDIAGEN_WEB_MCP_TOKEN",
		"MEDIAGEN_OIDC_ISSUER", "MEDIAGEN_OIDC_CLIENT_ID", "MEDIAGEN_OIDC_CLIENT_SECRET", "MEDIAGEN_OIDC_REDIRECT_URL", "MEDIAGEN_WEB_SESSION_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	config.ResetFile()
	for k, v := range env {
		t.Setenv(k, v)
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "door.mp3"), []byte("ID3 not really audio"), 0o644)
	os.WriteFile(filepath.Join(root, "door.json"), []byte(`{"tool":"sound_effect","file":"door.mp3","request":{"text":"old door creak"}}`), 0o644)
	t.Setenv("MEDIAGEN_LIBRARY_ROOT", root)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), &tool.Env{Config: cfg, Upstream: upstream.New(cfg)}, "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, root
}

func get(t *testing.T, c *http.Client, u string, hdr map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func post(t *testing.T, u, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPagesAndAPI(t *testing.T) {
	srv, _ := setup(t, nil)
	code, body := get(t, http.DefaultClient, srv.URL+"/", nil)
	if code != 200 || !strings.Contains(body, "old door creak") {
		t.Fatalf("browse: %d %s", code, body)
	}
	code, body = post(t, srv.URL+"/api/call/library_search", `{"query":"door"}`, nil)
	var res struct {
		Data struct {
			Items []struct{ ID string } `json:"items"`
		} `json:"data"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil || len(res.Data.Items) != 1 {
		t.Fatalf("api: %d %s", code, body)
	}
	id := res.Data.Items[0].ID
	for _, p := range []string{"/item/" + id, "/games", "/tags", "/file/" + id, "/static/style.css"} {
		if code, body := get(t, http.DefaultClient, srv.URL+p, nil); code != 200 {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
	if code, _ := get(t, http.DefaultClient, srv.URL+"/item/nope", nil); code != 400 {
		t.Errorf("unknown item: %d", code)
	}
	if code, body := post(t, srv.URL+"/api/call/library_update", `{"id":"`+id+`","status":"great"}`, nil); code != 400 || !strings.Contains(body, `"error"`) {
		t.Errorf("bad update: %d %s", code, body)
	}
	if code, _ := post(t, srv.URL+"/api/call/library_update", `{"id":"`+id+`","status":"keep"}`, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Errorf("cross-site post: %d", code)
	}
	// form post from the page itself
	form := url.Values{"title": {"Door"}, "tags": {"door, wood"}, "status": {"keep"}, "rating": {"4"}}
	resp, err := http.PostForm(srv.URL+"/item/"+id, form)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("form: %v %v", err, resp.StatusCode)
	}
	_, body = get(t, http.DefaultClient, srv.URL+"/?tag=wood", nil)
	if !strings.Contains(body, "Door") {
		t.Errorf("tag filter after save: %s", body)
	}
	// MCP over HTTP
	code, body = post(t, srv.URL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		map[string]string{"Accept": "application/json, text/event-stream"})
	if code != 200 || !strings.Contains(body, "mediagen") {
		t.Errorf("mcp: %d %s", code, body)
	}
}

func TestHeaderAuthAndToken(t *testing.T) {
	srv, _ := setup(t, map[string]string{"MEDIAGEN_WEB_AUTH": "header", "MEDIAGEN_WEB_ALLOWED_USERS": "me@example.com", "MEDIAGEN_WEB_MCP_TOKEN": "tok"})
	if code, _ := get(t, http.DefaultClient, srv.URL+"/", nil); code != 403 {
		t.Errorf("no header: %d", code)
	}
	if code, _ := get(t, http.DefaultClient, srv.URL+"/", map[string]string{"X-Forwarded-Email": "other@example.com"}); code != 403 {
		t.Errorf("not allowed: %d", code)
	}
	if code, _ := get(t, http.DefaultClient, srv.URL+"/", map[string]string{"X-Forwarded-Email": "Me@example.com"}); code != 200 {
		t.Errorf("allowed: %d", code)
	}
	if code, body := post(t, srv.URL+"/api/call/library_scan", `{}`, nil); code != 401 || !strings.Contains(body, "Bearer") {
		t.Errorf("api without token: %d %s", code, body)
	}
	if code, _ := post(t, srv.URL+"/api/call/library_scan", `{}`, map[string]string{"Authorization": "Bearer tok"}); code != 200 {
		t.Errorf("api with token: %d", code)
	}
	if code, _ := post(t, srv.URL+"/api/call/library_scan", `{}`, map[string]string{"Authorization": "Bearer nope"}); code != 401 {
		t.Errorf("api with bad token: %d", code)
	}
}

func TestOIDCLogin(t *testing.T) {
	var issuer string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"authorization_endpoint":"%s/authorize","token_endpoint":"%s/token","userinfo_endpoint":"%s/userinfo"}`, issuer, issuer, issuer)
		case "/authorize":
			q := r.URL.Query()
			if q.Get("code_challenge_method") != "S256" {
				http.Error(w, "no pkce", 400)
				return
			}
			http.Redirect(w, r, q.Get("redirect_uri")+"?code=abc&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
		case "/token":
			r.ParseForm()
			if r.Form.Get("code") != "abc" || r.Form.Get("code_verifier") == "" {
				http.Error(w, "bad code", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"at","token_type":"Bearer"}`)
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer at" {
				http.Error(w, "no", 401)
				return
			}
			fmt.Fprint(w, `{"sub":"123","email":"me@example.com","email_verified":true}`)
		}
	}))
	defer idp.Close()
	issuer = idp.URL
	// the redirect URL must point at the mediagen server, which doesn't exist
	// yet: start it on a listener first.
	ln := httptest.NewUnstartedServer(nil)
	redirect := "http://" + ln.Listener.Addr().String() + "/auth/callback"
	srvTmp, _ := setup(t, map[string]string{"MEDIAGEN_WEB_AUTH": "oidc", "MEDIAGEN_OIDC_ISSUER": issuer, "MEDIAGEN_OIDC_CLIENT_ID": "mg",
		"MEDIAGEN_OIDC_CLIENT_SECRET": "s", "MEDIAGEN_OIDC_REDIRECT_URL": redirect, "MEDIAGEN_WEB_ALLOWED_USERS": "me@example.com"})
	ln.Config = srvTmp.Config
	ln.Start()
	defer ln.Close()

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	code, body := get(t, c, ln.URL+"/tags", nil)
	if code != 200 || !strings.Contains(body, "Tags") || !strings.Contains(body, "me@example.com") {
		t.Fatalf("after login: %d %s", code, body)
	}
	// without the cookie: sent to the login
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	code, _ = get(t, noRedirect, ln.URL+"/tags", nil)
	if code != http.StatusFound {
		t.Errorf("anonymous: %d", code)
	}
}

func TestBadOIDCConfig(t *testing.T) {
	t.Setenv("MEDIAGEN_WEB_AUTH", "oidc")
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for _, k := range []string{"MEDIAGEN_OIDC_ISSUER", "MEDIAGEN_OIDC_CLIENT_ID", "MEDIAGEN_OIDC_REDIRECT_URL"} {
		t.Setenv(k, "")
	}
	config.ResetFile()
	if _, err := newAuth(context.Background()); err == nil || !strings.Contains(err.Error(), "web.oidc.client_id") {
		t.Fatalf("err = %v", err)
	}
}

func TestVariantJob(t *testing.T) {
	n := 0
	el := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "audio/mpeg")
		fmt.Fprintf(w, "ID3 new take %d", n)
	}))
	defer el.Close()
	srv, _ := setup(t, map[string]string{"ELEVENLABS_API_KEY": "k", "MEDIAGEN_ELEVENLABS_BASE_URL": el.URL, "MEDIAGEN_MODE": "direct", "MEDIAGEN_SFX_MODEL": ""})
	_, body := post(t, srv.URL+"/api/call/library_search", `{}`, nil)
	var res struct {
		Data struct {
			Items []struct{ ID string } `json:"items"`
		} `json:"data"`
	}
	json.Unmarshal([]byte(body), &res)
	id := res.Data.Items[0].ID
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.PostForm(srv.URL+"/item/"+id+"/variant", url.Values{"n": {"2"}, "role": {"complement"}, "prompt_add": {"louder"}})
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("variant post: %v %v", err, resp.Status)
	}
	job := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	var j Job
	for i := 0; i < 200; i++ {
		_, body := get(t, http.DefaultClient, srv.URL+"/api/jobs/"+job, nil)
		json.Unmarshal([]byte(body), &j)
		if j.State != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if j.State != "done" {
		t.Fatalf("job: %+v", j)
	}
	_, body = post(t, srv.URL+"/api/call/library_search", `{"group":"g-`+id+`"}`, nil)
	if !strings.Contains(body, `"total": 3`) {
		t.Fatalf("group after variants: %s", body)
	}
}
