// Package web serves the media library over HTTP: a small browsing page,
// a JSON API that calls the same tools as MCP, and the MCP server itself
// (Streamable HTTP) at /mcp. Templates and assets are embedded; nothing is
// built at runtime.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/library"
	"github.com/pridkett/mediagen/internal/mcpserver"
	"github.com/pridkett/mediagen/internal/tool"
)

//go:embed templates/*.html static/*
var assets embed.FS

// Server is the web front end.
type Server struct {
	env     *tool.Env
	version string
	auth    *auth
	tmpl    map[string]*template.Template
	jobs    *jobs
	queue   *library.Queue
	ctx     context.Context
	filling sync.Mutex // one gap-filling request at a time

	mu      sync.Mutex // guards lib: the library is not safe for concurrent use
	lib     *library.Library
	scanned time.Time
}

// New builds the server. It fails on bad auth settings.
func New(ctx context.Context, env *tool.Env, version string) (*Server, error) {
	a, err := newAuth(ctx)
	if err != nil {
		return nil, err
	}
	s := &Server{env: env, version: version, auth: a, jobs: newJobs(), queue: library.NewQueue(env, 2), ctx: ctx, tmpl: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"seconds": func(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) + " s" },
		"stars":   func(n int) string { return strings.Repeat("★", n) + strings.Repeat("☆", 5-n) },
		"isImage": func(m string) bool { return strings.HasPrefix(m, "image/") },
		"isAudio": func(m string) bool { return strings.HasPrefix(m, "audio/") },
		"join":    strings.Join,
		"base":    filepath.Base,
		"json": func(v any) string {
			b, _ := json.MarshalIndent(v, "", "  ")
			return string(b)
		},
		"query": func(kv ...string) template.URL {
			v := url.Values{}
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i+1] != "" {
					v.Set(kv[i], kv[i+1])
				}
			}
			return template.URL("/?" + v.Encode())
		},
		"seq": func(n int) []int {
			out := make([]int, n)
			for i := range out {
				out[i] = i + 1
			}
			return out
		},
	}
	pages, _ := fs.Glob(assets, "templates/*.html")
	for _, p := range pages {
		name := strings.TrimSuffix(filepath.Base(p), ".html")
		if name == "layout" {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets, "templates/layout.html", p)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "web template %s", name)
		}
		s.tmpl[name] = t
	}
	return s, nil
}

// Handler routes everything.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.browse)
	mux.HandleFunc("GET /item/{id}", s.item)
	mux.HandleFunc("POST /item/{id}", s.updateItem)
	mux.HandleFunc("POST /item/{id}/variant", s.variant)
	mux.HandleFunc("POST /item/{id}/export", s.export)
	mux.HandleFunc("POST /item/{id}/replace", s.replace)
	mux.HandleFunc("GET /group/{group}", s.group)
	mux.HandleFunc("GET /games", s.games)
	mux.HandleFunc("GET /tags", s.tags)
	mux.HandleFunc("GET /plans", s.plans)
	mux.HandleFunc("GET /plan/{game}", s.plan)
	mux.HandleFunc("GET /plan/{game}/playing", s.planPlaying)
	mux.HandleFunc("GET /api/plan/{game}", s.planState)
	mux.HandleFunc("GET /api/plan/{game}/jobs", s.planJobs)
	mux.HandleFunc("POST /api/plan/{game}/{action}", s.planAct)
	mux.HandleFunc("GET /jobs/{id}", s.job)
	mux.HandleFunc("GET /file/{id}", s.file)
	mux.HandleFunc("GET /thumb/{id}", s.thumb)
	mux.HandleFunc("GET /api/tools", s.apiTools)
	mux.HandleFunc("POST /api/call/{tool}", s.apiCall)
	mux.HandleFunc("GET /api/jobs/{id}", s.apiJob)
	srv := mcpserver.New(s.env, s.version)
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	s.auth.routes(mux)
	return s.auth.middleware(sameOrigin(mux))
}

// sameOrigin refuses form posts from other sites (a page elsewhere can't
// make this server generate or change things).
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !strings.HasPrefix(r.URL.Path, "/mcp") {
			o := r.Header.Get("Origin")
			if o == "" {
				o = r.Header.Get("Referer")
			}
			if o != "" {
				if u, err := url.Parse(o); err != nil || u.Host != r.Host {
					http.Error(w, "cross-site request refused", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// library returns the shared library, rescanned at most every two seconds.
// Callers hold s.mu.
func (s *Server) library() (*library.Library, error) {
	if s.lib != nil && time.Since(s.scanned) < 2*time.Second {
		return s.lib, nil
	}
	if s.lib == nil {
		l, _, err := library.Open(s.env.Config.LibraryRoot)
		if err != nil {
			return nil, err
		}
		s.lib = l
	} else if _, err := s.lib.Scan(); err != nil {
		return nil, err
	}
	s.scanned = time.Now()
	return s.lib, nil
}

func (s *Server) forget() {
	s.mu.Lock()
	s.scanned = time.Time{}
	s.mu.Unlock()
}

type page struct {
	Title   string
	Root    string
	Version string
	User    string
	Logout  bool
	Q       url.Values
	Data    any
	Flash   string
	Error   *errs.Error
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name, title string, data any) {
	p := page{Title: title, Root: s.env.Config.LibraryRoot, Version: s.version, User: s.auth.user(r), Logout: s.auth.mode == AuthOIDC,
		Q: r.URL.Query(), Data: data, Flash: r.URL.Query().Get("flash")}
	if e, ok := data.(*errs.Error); ok {
		p.Error, p.Data = e, nil
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl[name].Execute(w, p); err != nil {
		log.Printf("template %s: %v", name, err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := errs.As(err)
	w.WriteHeader(httpStatus(e))
	s.render(w, r, "error", "Error", e)
}

func httpStatus(e *errs.Error) int {
	switch e.Kind {
	case errs.Usage, errs.Validation:
		return http.StatusBadRequest
	case errs.Auth:
		return http.StatusUnauthorized
	case errs.Upstream, errs.Network:
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}

// --- pages ---

type browseData struct {
	Items  []*library.Item
	Total  int
	Kinds  []string
	Status []string
	Sorts  []string
	Next   string
	Prev   string
	Shown  string
}

func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := library.Query{
		Text: q.Get("q"), Kind: q.Get("kind"), Status: q.Get("status"), Game: q.Get("game"),
		Group: q.Get("group"), Sort: q.Get("sort"), Limit: 60,
	}
	if t := q.Get("tag"); t != "" {
		query.Tags = []string{t}
	}
	query.Unused = q.Get("unused") == "1"
	query.Offset, _ = strconv.Atoi(q.Get("offset"))
	s.mu.Lock()
	l, err := s.library()
	var items []*library.Item
	total := 0
	if err == nil {
		items, total = l.Search(query)
	}
	s.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := browseData{Items: items, Total: total, Kinds: library.Kinds, Status: append(append([]string{}, library.Statuses...), "any"), Sorts: library.Sorts}
	page := func(off int) string {
		v := url.Values{}
		for k, vals := range q {
			v[k] = vals
		}
		v.Set("offset", strconv.Itoa(off))
		return "/?" + v.Encode()
	}
	if query.Offset+len(items) < total {
		d.Next = page(query.Offset + len(items))
	}
	if query.Offset > 0 {
		d.Prev = page(max(0, query.Offset-query.Limit))
	}
	if total > 0 {
		d.Shown = fmt.Sprintf("%d–%d of %d", query.Offset+1, query.Offset+len(items), total)
	}
	s.render(w, r, "browse", "Library", d)
}

type itemData struct {
	Item     *library.Item
	Detail   map[string]any
	Group    []*library.Item
	Statuses []string
	Kinds    []string
	Request  string
	Response string
}

func (s *Server) item(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	l, err := s.library()
	var it *library.Item
	var group []*library.Item
	if err == nil {
		it, err = l.Get(r.PathValue("id"))
		if err == nil && it.Meta.Group != "" {
			group, _ = l.Search(library.Query{Group: it.Meta.Group, Status: "any", Sort: "oldest"})
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := itemData{Item: it, Group: group, Statuses: library.Statuses, Kinds: library.Kinds}
	if b, ok := detailField(it.Sidecar, "request"); ok {
		d.Request = b
	}
	if b, ok := detailField(it.Sidecar, "response"); ok {
		d.Response = b
	}
	title := it.Meta.Title
	if title == "" {
		title = filepath.Base(it.Path)
	}
	s.render(w, r, "item", title, d)
}

func detailField(sidecar, key string) (string, bool) {
	b, err := os.ReadFile(sidecar)
	if err != nil {
		return "", false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || m[key] == nil {
		return "", false
	}
	var v any
	json.Unmarshal(m[key], &v)
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out), true
}

// call runs a registered tool with arguments, as MCP and the CLI do.
func (s *Server) call(ctx context.Context, name string, args map[string]any) (*tool.Result, error) {
	t, ok := tool.Get(name)
	if !ok {
		return nil, errs.New(errs.Usage, "unknown tool %q", name).Hint("GET /api/tools lists them")
	}
	raw, _ := json.Marshal(args)
	res, err := t.Call(ctx, s.env, raw)
	s.forget()
	return res, err
}

func (s *Server) updateItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm()
	args := map[string]any{"id": id}
	for _, k := range []string{"title", "status", "notes", "kind"} {
		if r.Form.Has(k) {
			args[k] = r.Form.Get(k)
		}
	}
	if r.Form.Has("rating") {
		n, _ := strconv.Atoi(r.Form.Get("rating"))
		args["rating"] = n
	}
	if r.Form.Has("tags") {
		tags := []string{}
		for _, t := range strings.Split(r.Form.Get("tags"), ",") {
			if t = strings.TrimSpace(t); t != "" {
				tags = append(tags, t)
			}
		}
		args["tags"] = tags
	}
	if _, err := s.call(r.Context(), "library_update", args); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/item/"+id+"?flash=Saved", http.StatusSeeOther)
}

func (s *Server) variant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm()
	n, _ := strconv.Atoi(r.Form.Get("n"))
	if n < 1 {
		n = 1
	}
	args := map[string]any{"id": id, "n": n, "role": r.Form.Get("role")}
	if p := strings.TrimSpace(r.Form.Get("prompt_add")); p != "" {
		args["prompt_add"] = p
	}
	if p := strings.TrimSpace(r.Form.Get("prompt")); p != "" {
		args["prompt"] = p
	}
	if r.Form.Get("reference") == "1" {
		args["reference"] = true
	}
	if t, ok := tool.Get("library_variant"); ok {
		if _, err := t.Prepare(mustJSON(args)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	j := s.jobs.start(fmt.Sprintf("%d take(s) of %s", n, id), func(ctx context.Context) (any, error) {
		res, err := s.call(ctx, "library_variant", args)
		if err != nil {
			return nil, err
		}
		return res.Data, nil
	})
	http.Redirect(w, r, "/jobs/"+j, http.StatusSeeOther)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm()
	args := map[string]any{"ids": []string{id}, "dir": strings.TrimSpace(r.Form.Get("dir"))}
	for _, k := range []string{"pool", "format", "name"} {
		if v := strings.TrimSpace(r.Form.Get(k)); v != "" {
			args[k] = v
		}
	}
	res, err := s.call(r.Context(), "library_export", args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rep := res.Data.(*library.ExportReport)
	msg := "Exported"
	if len(rep.Files) > 0 {
		msg = fmt.Sprintf("%s %s for %s", strings.ToUpper(rep.Files[0].Action[:1])+rep.Files[0].Action[1:], rep.Files[0].Path, rep.Game)
	}
	http.Redirect(w, r, "/item/"+id+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) replace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm()
	res, err := s.call(r.Context(), "library_replace", map[string]any{"old": r.Form.Get("old"), "new": id, "export": r.Form.Get("export") == "1"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rep := res.Data.(*library.ReplaceReport)
	msg := "This take now replaces " + rep.Old
	if n := len(rep.Exported); n > 0 {
		msg += fmt.Sprintf(" in %d manifest(s)", n)
	}
	http.Redirect(w, r, "/item/"+id+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) group(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/?status=any&sort=oldest&group="+url.QueryEscape(r.PathValue("group")), http.StatusFound)
}

type gameManifest struct {
	Game     string
	Manifest string
	Path     string
	Items    []*library.Item
	Pools    map[string][]string
}

func (s *Server) games(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	l, err := s.library()
	byKey := map[string]*gameManifest{}
	if err == nil {
		for _, it := range l.Items() {
			for _, u := range it.Meta.UsedIn {
				k := u.Game + "\x00" + u.Manifest
				gm := byKey[k]
				if gm == nil {
					gm = &gameManifest{Game: u.Game, Manifest: u.Manifest, Path: u.Path}
					byKey[k] = gm
				}
				if gm.Path == "" {
					gm.Path = u.Path
				}
				gm.Items = append(gm.Items, it)
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var list []*gameManifest
	for _, gm := range byKey {
		if gm.Path != "" {
			if m, err := library.ReadManifest(gm.Path, false); err == nil {
				gm.Pools = m.Pools
			}
		}
		list = append(list, gm)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Game != list[j].Game {
			return list[i].Game < list[j].Game
		}
		return list[i].Manifest < list[j].Manifest
	})
	s.render(w, r, "games", "Games", list)
}

type tagCount struct {
	Tag   string
	Count int
}

func (s *Server) tags(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	l, err := s.library()
	var list []tagCount
	if err == nil {
		for t, n := range l.Tags() {
			list = append(list, tagCount{t, n})
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].Tag < list[j].Tag
	})
	s.render(w, r, "tags", "Tags", list)
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobs.get(r.PathValue("id"))
	if !ok {
		s.fail(w, r, errs.New(errs.Validation, "no such job").Hint("jobs are kept in memory until the server restarts"))
		return
	}
	s.render(w, r, "job", "Job", j)
}

// --- files ---

func (s *Server) lookup(id string) (*library.Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := s.library()
	if err != nil {
		return nil, err
	}
	return l.Get(id)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	it, err := s.lookup(r.PathValue("id"))
	if err != nil || len(r.PathValue("id")) < 12 {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(it.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	w.Header().Set("Content-Type", it.MIMEType)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable") // the id is the content hash
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(it.Path)))
	}
	http.ServeContent(w, r, filepath.Base(it.Path), st.ModTime(), f)
}

// thumb serves a small JPEG of an image, cached under .mediagen/thumbs.
func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	it, err := s.lookup(id)
	if err != nil || len(id) < 12 || !strings.HasPrefix(it.MIMEType, "image/") {
		http.NotFound(w, r)
		return
	}
	cache := filepath.Join(s.env.Config.LibraryRoot, ".mediagen", "thumbs", it.ID+".jpg")
	b, err := os.ReadFile(cache)
	if err != nil {
		src, err := os.ReadFile(it.Path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if b = tool.Preview(src); b == nil {
			http.Redirect(w, r, "/file/"+it.ID, http.StatusFound)
			return
		}
		os.MkdirAll(filepath.Dir(cache), 0o755)
		os.WriteFile(cache, b, 0o644)
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Write(b)
}

// --- API ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func (s *Server) apiTools(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, t := range tool.All() {
		out[t.Name] = map[string]any{"title": t.Title, "description": t.Description, "inputSchema": t.InputSchema(nil)}
	}
	writeJSON(w, 200, out)
}

// apiCall runs any tool: POST /api/call/library_search with the arguments as
// the JSON body. The answer is the tool's result, as `mediagen TOOL --json`
// prints it, or {"error": {...}}.
func (s *Server) apiCall(w http.ResponseWriter, r *http.Request) {
	var args map[string]any
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&args); err != nil {
			e := errs.Wrap(errs.Usage, err, "the body is not a JSON object").Hint("POST the tool's arguments as JSON, e.g. {\"query\":\"door\"}")
			writeJSON(w, 400, e.JSON())
			return
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	res, err := s.call(r.Context(), r.PathValue("tool"), args)
	if err != nil {
		e := errs.As(err)
		writeJSON(w, httpStatus(e), e.JSON())
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobs.get(r.PathValue("id"))
	if !ok {
		writeJSON(w, 404, errs.New(errs.Validation, "no such job").JSON())
		return
	}
	writeJSON(w, 200, j)
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Loopback reports whether an address only listens on this machine.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Mode is the auth mode in effect.
func (s *Server) Mode() string { return s.auth.mode }

// urlEscape escapes a query value.
func urlEscape(s string) string { return url.QueryEscape(s) }
