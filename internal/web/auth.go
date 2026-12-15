package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// Auth modes.
const (
	AuthNone   = "none"
	AuthHeader = "header"
	AuthOIDC   = "oidc"
)

type auth struct {
	mode       string
	userHeader string
	allowed    []string
	mcpToken   string
	secret     []byte
	oauth      *oauth2.Config
	userinfo   string
	secure     bool // cookies only over https
}

const sessionCookie = "mediagen_session"
const stateCookie = "mediagen_oauth"
const sessionTTL = 7 * 24 * time.Hour

// newAuth reads the web.* settings. For OIDC it fetches the provider's
// discovery document, so a wrong issuer fails at startup.
func newAuth(ctx context.Context) (*auth, error) {
	a := &auth{
		mode:       strings.ToLower(strings.TrimSpace(config.Raw("MEDIAGEN_WEB_AUTH"))),
		userHeader: config.Raw("MEDIAGEN_WEB_USER_HEADER"),
		mcpToken:   config.Raw("MEDIAGEN_WEB_MCP_TOKEN"),
	}
	if a.mode == "" {
		a.mode = AuthNone
	}
	if a.userHeader == "" {
		a.userHeader = "X-Forwarded-Email"
	}
	for _, u := range strings.Split(config.Raw("MEDIAGEN_WEB_ALLOWED_USERS"), ",") {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			a.allowed = append(a.allowed, u)
		}
	}
	if s := config.Raw("MEDIAGEN_WEB_SESSION_SECRET"); s != "" {
		a.secret = []byte(s)
	} else {
		a.secret = make([]byte, 32)
		rand.Read(a.secret)
	}
	switch a.mode {
	case AuthNone, AuthHeader:
		return a, nil
	case AuthOIDC:
	default:
		return nil, errs.New(errs.Config, "unknown web.auth %q", a.mode).
			Hint("use none (no login), header (a login proxy in front sets the user header) or oidc")
	}
	issuer := strings.TrimRight(config.Raw("MEDIAGEN_OIDC_ISSUER"), "/")
	id, secret, redirect := config.Raw("MEDIAGEN_OIDC_CLIENT_ID"), config.Raw("MEDIAGEN_OIDC_CLIENT_SECRET"), config.Raw("MEDIAGEN_OIDC_REDIRECT_URL")
	var missing []string
	for k, v := range map[string]string{"web.oidc.issuer": issuer, "web.oidc.client_id": id, "web.oidc.redirect_url": redirect} {
		if v == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, errs.New(errs.Config, "web.auth = oidc needs %s", strings.Join(missing, ", ")).
			Hint("set them under [web.oidc] in %s, or as MEDIAGEN_OIDC_* environment variables", config.Path()).
			Hint("redirect_url is this server's address plus /auth/callback; register it with the provider")
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(dctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errs.Wrap(errs.Network, err, "could not read the OIDC provider's discovery document").With("issuer", issuer).
			Hint("check web.oidc.issuer and that this machine can reach it")
	}
	defer resp.Body.Close()
	var disc struct {
		Auth     string `json:"authorization_endpoint"`
		Token    string `json:"token_endpoint"`
		UserInfo string `json:"userinfo_endpoint"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&disc) != nil || disc.Auth == "" || disc.Token == "" || disc.UserInfo == "" {
		return nil, errs.New(errs.Config, "the OIDC discovery document is unusable").With("issuer", issuer).With("status", resp.StatusCode).
			Hint("it needs authorization_endpoint, token_endpoint and userinfo_endpoint; check the issuer URL")
	}
	a.oauth = &oauth2.Config{
		ClientID: id, ClientSecret: secret, RedirectURL: redirect,
		Endpoint: oauth2.Endpoint{AuthURL: disc.Auth, TokenURL: disc.Token},
		Scopes:   []string{"openid", "email", "profile"},
	}
	a.userinfo = disc.UserInfo
	a.secure = strings.HasPrefix(redirect, "https://")
	return a, nil
}

func (a *auth) allowedUser(u string) bool {
	if u == "" {
		return false
	}
	return len(a.allowed) == 0 || slices.Contains(a.allowed, strings.ToLower(u))
}

// user returns who is making the request, or "" when nobody is signed in.
// With auth none everyone is "local".
func (a *auth) user(r *http.Request) string {
	if a.mcpToken != "" {
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") &&
			subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(h, "Bearer ")), []byte(a.mcpToken)) == 1 {
			return "token"
		}
	}
	switch a.mode {
	case AuthNone:
		return "local"
	case AuthHeader:
		if u := strings.TrimSpace(r.Header.Get(a.userHeader)); a.allowedUser(u) {
			return u
		}
	case AuthOIDC:
		if c, err := r.Cookie(sessionCookie); err == nil {
			var s struct {
				User string `json:"u"`
				Exp  int64  `json:"e"`
			}
			if a.verify(c.Value, &s) && time.Now().Unix() < s.Exp && a.allowedUser(s.User) {
				return s.User
			}
		}
	}
	return ""
}

// middleware admits signed-in users. Pages send others to the login; the API
// and MCP get a 401.
func (a *auth) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/auth/") || r.URL.Path == "/static/style.css" {
			next.ServeHTTP(w, r)
			return
		}
		if a.user(r) != "" {
			next.ServeHTTP(w, r)
			return
		}
		api := strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/mcp")
		switch {
		case api:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `{"error":{"kind":"auth","message":"not signed in","hints":["send Authorization: Bearer <web.mcp_token>, or sign in through the web page"]}}`)
		case a.mode == AuthOIDC:
			http.Redirect(w, r, "/auth/login?next="+urlEscape(r.URL.RequestURI()), http.StatusFound)
		default:
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, "Not allowed. This server expects a login proxy in front of it to set the %s header, and that user to be in web.allowed_users.\n", a.userHeader)
		}
	})
}

func (a *auth) sign(v any) string {
	b, _ := json.Marshal(v)
	p := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *auth) verify(s string, into any) bool {
	p, sig, ok := strings.Cut(s, ".")
	if !ok {
		return false
	}
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(p))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) != 1 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(p)
	return err == nil && json.Unmarshal(b, into) == nil
}

func (a *auth) routes(mux *http.ServeMux) {
	if a.mode != AuthOIDC {
		return
	}
	mux.HandleFunc("GET /auth/login", func(w http.ResponseWriter, r *http.Request) {
		state := rand.Text()
		verifier := oauth2.GenerateVerifier()
		next := r.URL.Query().Get("next")
		if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
			next = "/"
		}
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: a.sign(map[string]any{"s": state, "v": verifier, "n": next, "e": time.Now().Add(10 * time.Minute).Unix()}),
			Path: "/auth/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: 600})
		http.Redirect(w, r, a.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), http.StatusFound)
	})
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(stateCookie)
		var st struct {
			S, V, N string
			E       int64
		}
		if err != nil || !a.verify(c.Value, &st) || time.Now().Unix() > st.E || r.URL.Query().Get("state") != st.S {
			http.Error(w, "The login expired or came from somewhere else. Try again from the start page.", http.StatusBadRequest)
			return
		}
		if e := r.URL.Query().Get("error"); e != "" {
			http.Error(w, "The provider refused the login: "+e+" "+r.URL.Query().Get("error_description"), http.StatusForbidden)
			return
		}
		tok, err := a.oauth.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(st.V))
		if err != nil {
			http.Error(w, "Could not finish the login with the provider: "+err.Error(), http.StatusBadGateway)
			return
		}
		user, err := a.fetchUser(r.Context(), tok)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if !a.allowedUser(user) {
			http.Error(w, user+" is not in web.allowed_users.", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: a.sign(map[string]any{"u": user, "e": time.Now().Add(sessionTTL).Unix()}),
			Path: "/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/auth/", MaxAge: -1})
		http.Redirect(w, r, st.N, http.StatusFound)
	})
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
		http.Redirect(w, r, "/auth/login", http.StatusFound)
	})
}

// fetchUser asks the userinfo endpoint who signed in: the email when the
// provider has one, else the subject.
func (a *auth) fetchUser(ctx context.Context, tok *oauth2.Token) (string, error) {
	resp, err := a.oauth.Client(ctx, tok).Get(a.userinfo)
	if err != nil {
		return "", fmt.Errorf("could not ask the provider who signed in: %w", err)
	}
	defer resp.Body.Close()
	var info struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified *bool  `json:"email_verified"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&info) != nil {
		return "", fmt.Errorf("the provider's userinfo answer was unusable (HTTP %d)", resp.StatusCode)
	}
	if info.Email != "" && (info.EmailVerified == nil || *info.EmailVerified) {
		return info.Email, nil
	}
	if info.Sub == "" {
		return "", fmt.Errorf("the provider did not say who signed in")
	}
	return info.Sub, nil
}
