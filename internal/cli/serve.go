package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/library"
	"github.com/pridkett/mediagen/internal/web"
)

var serveCommand = &command{
	Name:    "serve",
	Summary: "Serve the media library as a web page, a JSON API and MCP over HTTP",
	Usage:   "mediagen serve [--listen ADDR] [--root DIR] [--plan PATH]",
	Details: "One HTTP server with three things on it:\n\n" +
		"  /          the library page: browse, search, play, tag, rate, make more takes, export into a game\n" +
		"  /plans     what each game still needs: generate the gaps, listen, keep or reject (`mediagen help plans`)\n" +
		"  /api/      POST /api/call/TOOL with the tool's JSON arguments runs any tool, as `mediagen TOOL --json`\n" +
		"             does; GET /api/tools lists them with their schemas\n" +
		"  /mcp       the MCP server over Streamable HTTP, for agents on other machines\n\n" +
		"It listens on web.listen (default 127.0.0.1:8370, this machine only). Login is web.auth: none (default), " +
		"header (a login proxy in front such as oauth2-proxy or Authelia sets web.user_header) or oidc (mediagen does " +
		"the OAuth/OIDC login itself; set [web.oidc] issuer, client_id, client_secret and redirect_url). web.allowed_users " +
		"limits who gets in. web.mcp_token admits requests with Authorization: Bearer TOKEN, for agents that can't log in. " +
		"Generation from the page uses the same keys and settings as the CLI. Stop with Ctrl-C. See `mediagen help web`.",
	Flags: []flagDoc{
		{"--listen", "ADDR", "Address to listen on, e.g. :8370 for every interface (default web.listen / $MEDIAGEN_WEB_LISTEN)."},
		{"--root", "DIR", "Library folder (default library.root / $MEDIAGEN_LIBRARY_ROOT, else the output directory)."},
		{"--plan", "PATH", "Also serve this plan; repeatable. library.plans in the config file sets them for good."},
	},
	Examples: []string{
		"mediagen serve",
		"mediagen serve --listen :8370",
		"curl -s localhost:8370/api/call/library_search -d '{\"query\":\"door\"}'",
		"claude mcp add --transport http mediagen http://localhost:8370/mcp",
	},
	SeeAlso: []string{"help web", "help library", "lib"},
	Run:     runServe,
}

func runServe(ctx context.Context, args []string) error {
	fs := newFlags("serve")
	listen := fs.String("listen", "", "")
	root := fs.String("root", "", "")
	var plans multi
	fs.Var(&plans, "plan", "")
	if err := parseFlags(fs, "serve", args, map[string]bool{"listen": true, "root": true, "plan": true}); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr("serve takes no arguments, got %q", fs.Args())
	}
	env, err := newEnv("")
	if err != nil {
		return err
	}
	if *root != "" {
		env.Config.LibraryRoot = config.ExpandHome(*root)
	}
	if err := addPlans(env.Config, plans); err != nil {
		return err
	}
	addr := *listen
	if addr == "" {
		addr = config.Raw("MEDIAGEN_WEB_LISTEN")
	}
	if addr == "" {
		addr = "127.0.0.1:8370"
	}
	if _, err := os.Stat(env.Config.LibraryRoot); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(env.Config.LibraryRoot, 0o755); err != nil {
			return errs.Wrap(errs.IO, err, "could not create the library folder").With("root", env.Config.LibraryRoot)
		}
	}
	if _, rep, err := library.Open(env.Config.LibraryRoot); err != nil {
		return err
	} else if !g.json {
		fmt.Fprintf(os.Stderr, "%s library %s: %d items\n", green("✓"), rep.Root, rep.Items)
	}
	if _, err := library.Plans(env.Config); err != nil {
		fmt.Fprintf(os.Stderr, "%s a plan can't be used:\n%v\n", yellow("warning"), err)
	}
	srv, err := web.New(ctx, env, g.version)
	if err != nil {
		return err
	}
	if srv.Mode() == web.AuthNone && !web.Loopback(addr) {
		fmt.Fprintf(os.Stderr, "%s listening on %s with no login (web.auth = none): anyone who can reach it can browse, generate and export\n", yellow("warning"), addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return errs.Wrap(errs.Config, err, "could not listen on %s", addr).
			Hint("is another server using the port? pick another with --listen or web.listen")
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	url := "http://" + ln.Addr().String()
	if g.json {
		_ = printJSON(map[string]any{"listening": ln.Addr().String(), "url": url, "auth": srv.Mode(), "root": env.Config.LibraryRoot})
	} else {
		fmt.Fprintf(os.Stderr, "%s %s  %s\n", green("✓"), bold(url), dim("auth "+srv.Mode()+" · MCP at "+url+"/mcp · Ctrl-C stops"))
	}
	plansReady, _ := library.Plans(env.Config)
	for _, p := range plansReady {
		if !g.json {
			fmt.Fprintf(os.Stderr, "  %s: %s/plan/%s\n", p.Title, url, p.Game)
		}
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errs.Wrap(errs.Network, err, "the web server stopped")
	}
	return nil
}
