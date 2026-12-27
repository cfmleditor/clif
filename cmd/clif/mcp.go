package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
	"github.com/cfmleditor/clif/internal/codemap/store"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/daemon"
	cflog "github.com/cfmleditor/clif/internal/log"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

const mcpUsage = `usage: clif mcp [--db <file>] [--watch] [--root <dir>] [--tools <list>] [--daemon] [--daemon-socket <path>] [--allow-lint] [--allow-debug] [--map-only] [--no-explain]

Serve a CFML workspace over the Model Context Protocol on stdio, so an
assistant can ask about the code instead of grepping for it. It writes nothing
unless --watch is set, which updates the --db code map.

Always offered, reading source on disk:
  explore                 one-shot symbol/file context (source, callers, callees, impact)
  find_unresolved_calls   what "unresolved" reports
  find_references         what "refs" reports
  explain_call            what "explain" reports
  get_outline             component declaration, properties, and function signatures
  get_type_hierarchy      supertypes and subtypes of a CFC
  lookup_docs             embedded CFML tag, function, and member documentation
  check_structure         tag-structure and duplicate-argument diagnostics
  resolve_route           resolve a framework route via .clif.json routes config
  check_format            read-only format check and optional diff preview
With --db, the code map "graph --db" built:
  search_symbols, get_symbol, get_callers, get_callees, find_path,
  impact_analysis, list_islands, list_orphans, get_stats
With --allow-lint:
  lint                    what "lint" reports. It reads every file it is given,
                          and starts a CFLint process only where the config's
                          linting.engine asks for one
With --allow-debug:
  debug                   step-debug a running server (Adobe ColdFusion, or Lucee
                          through its own debugger): attach, breakpoints, wait for
                          a stop, stack, values, step, continue, pause, detach.
                          It stops requests and can set variables in a live
                          server: offer it only against one you may debug

  --db <file>     the database written by "graph --db"
  --watch         auto-sync the --db code map in the background when CFML files
                  change on disk (debounced incremental rebuild; needs --db)
  --root <dir>    workspace root: explain_call indexes it, and every tool's
                  paths must lie in it (default: the map's own root, or the
                  working directory without a map)
  --tools <list>  comma-separated allowlist of MCP tools to advertise (or "slim"
                  for explore,find_unresolved_calls,explain_call); also read
                  from CLIF_MCP_TOOLS
  --daemon        connect to a running clif daemon for this workspace so MCP
                  shares the daemon's live index (falls back locally if down)
  --daemon-socket <path>
                  explicit Unix socket path for --daemon
  --allow-lint    offer the lint tool
  --allow-debug   offer the debug tool
  --map-only      offer only the map tools, and never read source (needs --db)
  --no-explain    do not offer explain_call

Paths given to a tool are relative to the server's working directory, and
must lie inside the workspace root (--root, the map's root, or the working
directory), after symlinks.

Register it with your MCP client, for example:
  {"command": "clif", "args": ["mcp", "--allow-lint"], "cwd": "/path/to/project"}
or with a map, built first by: clif graph --db .clif/codemap.db .
  {"command": "clif", "args": ["mcp", "--db", ".clif/codemap.db"]}
`

// fatalf prints to stderr and exits. It exists so a caller that has already
// released its resources can exit without gocritic flagging the os.Exit as
// skipping a defer it deliberately does not need.
func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	os.Exit(1)
}

type mcpFlags struct {
	db, root, tools, daemonSocket                            string
	allowLint, allowDebug, mapOnly, noExplain, watch, daemon bool
}

func parseMCPFlags(args []string) mcpFlags {
	var f mcpFlags

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--db", "--root", "--tools", "--daemon-socket":
			if i+1 >= len(args) {
				fatalf("%s needs a value\n\n%s", args[i], mcpUsage)
			}

			switch args[i] {
			case "--db":
				f.db = args[i+1]
			case "--root":
				f.root = args[i+1]
			case "--tools":
				f.tools = args[i+1]
			case "--daemon-socket":
				f.daemonSocket = args[i+1]
				f.daemon = true
			}

			i++
		case "--daemon":
			f.daemon = true
		case "--allow-lint":
			f.allowLint = true
		case "--allow-debug":
			f.allowDebug = true
		case "--map-only":
			f.mapOnly = true
		case "--no-explain":
			f.noExplain = true
		case "--watch":
			f.watch = true
		default:
			fatalf("unknown option %q\n\n%s", args[i], mcpUsage)
		}
	}

	if f.watch && f.db == "" {
		fatalf("--watch needs --db: there is no code map database to sync\n\n%s", mcpUsage)
	}

	if f.mapOnly && f.db == "" {
		fatalf("--map-only needs --db: without a map there is nothing to offer\n\n%s", mcpUsage)
	}

	if f.mapOnly && f.allowLint {
		fatalf("--map-only and --allow-lint cannot be used together\n\n%s", mcpUsage)
	}

	if f.mapOnly && f.allowDebug {
		fatalf("--map-only and --allow-debug cannot be used together\n\n%s", mcpUsage)
	}

	return f
}

// openMap opens and checks the map at path, or exits saying how to build one.
func openMap(path string) *store.Store {
	if _, err := os.Stat(path); err != nil {
		fatalf("No map at %s. Build one first:\n  clif graph --db %s <dir>\n", path, path)
	}

	// Read-only: the command says it writes nothing, and Open would create
	// the schema in whatever file --db names.
	db, err := store.OpenReadOnly(path)
	if err != nil {
		fatalf("%v\n", err)
	}

	if _, err := db.Stats(); err != nil {
		// Closed explicitly and then exited via a helper, because os.Exit runs no
		// defers and a WAL-mode database left open strands its -wal and -shm files.
		_ = db.Close()

		fatalf("%s holds no map yet. Run: clif graph --db %s <dir>\n", path, path)
	}

	return db
}

// mcpAllowedTools parses a comma-separated tool allowlist (from --tools or
// CLIF_MCP_TOOLS), expanding the "slim" preset.
func mcpAllowedTools(spec string) []string {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = strings.TrimSpace(os.Getenv("CLIF_MCP_TOOLS"))
	}

	if spec == "" {
		return nil
	}

	if strings.EqualFold(spec, "slim") {
		return []string{"explore", "find_unresolved_calls", "explain_call"}
	}

	parts := strings.Split(spec, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if name := strings.TrimSpace(p); name != "" {
			out = append(out, name)
		}
	}

	return out
}

// mcpServer builds the server the flags ask for. db may be nil.
func mcpServer(f *mcpFlags, db *store.Store) *mcp.Server {
	srv := &mcp.Server{
		Store:        db,
		Name:         "clif",
		Version:      version,
		AllowedTools: mcpAllowedTools(f.tools),
	}

	if f.mapOnly {
		return srv
	}

	root := mcpRoot(f, db)
	ws := newMCPWorkspace(root)

	srv.ReadSnippet = func(file string, line, maxLines int) (string, error) {
		return mcpReadSnippet(root, file, line, maxLines)
	}
	srv.LiveExplore = func(query string, includeSource bool) (any, error) {
		return mcpLiveExplore(ws, root, query, includeSource)
	}
	srv.Unresolved = func(paths []string, globalDefs bool, limit int) (any, error) {
		return mcpUnresolvedWithWorkspace(ws, root, paths, globalDefs, limit)
	}
	srv.FindRefs = func(target string, paths []string, limit int) (any, error) {
		return mcpFindRefsWithWorkspace(ws, root, target, paths, limit)
	}
	srv.Outline = func(file string) (any, error) {
		return mcpOutline(root, file)
	}
	srv.TypeHierarchy = func(file string) (any, error) {
		return mcpTypeHierarchy(ws, root, file)
	}
	srv.LookupDocs = mcpLookupDocs
	srv.Structure = func(paths []string, limit int) (any, error) {
		return mcpCheckStructure(root, paths, limit)
	}
	srv.ResolveRoute = func(routeStr, file string) (any, error) {
		return mcpResolveRoute(ws, root, routeStr, file)
	}
	srv.CheckFormat = func(paths []string, includeDiff bool, limit int) (any, error) {
		return mcpCheckFormat(root, paths, includeDiff, limit)
	}
	srv.ConfigSummary = func() (any, error) {
		return mcpConfigSummary(root)
	}

	if f.allowLint {
		srv.Lint = newMCPLinterWithWorkspace(ws, root)
	}

	if f.allowDebug {
		srv.Debug, srv.CloseDebug = newMCPDebug(root)
	}

	if !f.noExplain {
		srv.Explain = newWorkspaceExplainer(ws, root)
	}

	return srv
}

// mcpRoot is the workspace the task tools serve, and every path a tool is
// given must lie in it: --root, or the map's own root, or the working
// directory.
func mcpRoot(f *mcpFlags, db *store.Store) string {
	root := f.root
	if root == "" && db != nil {
		root, _ = db.Meta("root")
	}

	if root == "" {
		root = mustGetwd()
	}

	return root
}

func cmdMCP(args []string) {
	f := parseMCPFlags(args)

	limitLongLivedCaches()

	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	var db *store.Store
	if f.db != "" {
		db = openMap(f.db)
		defer func() { _ = db.Close() }()
	}

	srv := mcpServer(&f, db)

	var watcher *mcpMapWatcher

	if f.watch {
		watcher = newMCPMapWatcher(mcpRoot(&f, db), f.db)
		watcher.confined = f.root != ""

		watcher.Start(sigCtx)
		defer watcher.Stop()

		srv.SyncStatus = watcher.status
	}

	var dc *mcpDaemonClient

	if f.daemon && !f.mapOnly {
		var err error

		dc, err = connectMCPDaemon(mcpRoot(&f, db), f.daemonSocket)
		if err != nil {
			fmt.Fprintf(os.Stderr, "clif mcp --daemon: %v (falling back to local workspace index)\n", err)
		} else {
			defer func() { _ = dc.Close() }()

			fmt.Fprintf(os.Stderr, "clif MCP server connected to daemon (%s)\n", dc.sockPath)
			wireMCPDaemon(srv, dc)
		}
	}

	// Diagnostics go to stderr. Stdout is the protocol channel, and one stray line
	// on it is a parse error at the other end rather than a log message.
	if f.db != "" {
		fmt.Fprintf(os.Stderr, "clif MCP server on stdio (db: %s)\n", f.db)
	} else {
		fmt.Fprintf(os.Stderr, "clif MCP server on stdio (no code map)\n")
	}

	if srv.CloseDebug != nil {
		defer srv.CloseDebug()
	}

	err := serveUntil(sigCtx, func() error { return srv.ServeContext(sigCtx, os.Stdin, os.Stdout) })

	// What is left is the cleanup. A second signal ends the process if that hangs.
	stopSignals()

	if sigCtx.Err() != nil {
		waitForMCPCall(srv, mcpStopGrace)
	}

	if err != nil {
		// Drain any in-flight sync, detach any live debug session, close the
		// daemon socket, and close the WAL DB before exiting, because os.Exit skips defers.
		if srv.CloseDebug != nil {
			srv.CloseDebug()
		}

		if watcher != nil {
			watcher.Stop()
		}

		if dc != nil {
			_ = dc.Close()
		}

		if db != nil {
			_ = db.Close()
		}

		fatalf("%v\n", err)
	}
}

// mcpStopGrace is how long a tool call still running gets to finish once the
// server is told to stop: less than clients wait before they kill it.
const mcpStopGrace = time.Second

// waitForMCPCall gives the tool call in flight up to grace to finish, so the
// database and the daemon's socket are not closed under it; once sigCtx is
// done no new call starts. It is only a grace: a scan can take a minute, and a
// call whose answer no client reads any more never ends. The debugger is
// detached first, which ends a call waiting for a breakpoint and lets the
// requests it holds go on.
func waitForMCPCall(srv *mcp.Server, grace time.Duration) {
	if srv.CloseDebug != nil {
		srv.CloseDebug()
	}

	idle := make(chan struct{})

	go func() {
		srv.WaitIdle()
		close(idle)
	}()

	select {
	case <-idle:
	case <-time.After(grace):
	}
}

// serveUntil runs serve until it returns or ctx is done, whichever is first.
// serve is left running when ctx ends it: closing stdin does not wake a read
// blocked on it, so waiting for serve kept the process after a signal. The
// caller cleans up and the process exits.
func serveUntil(ctx context.Context, serve func() error) error {
	done := make(chan error, 1)

	go func() {
		var err error

		// Returned as an error, a panic still reaches the caller's cleanup: a
		// debug session left attached would keep requests on that server
		// stopped.
		if r := cflog.Guard(nil, "mcp server panic", func() { err = serve() }); r != nil {
			err = fmt.Errorf("internal error: %v", r)
		}

		done <- err
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}

// wireMCPDaemon wraps live MCP hooks to query the running daemon's shared
// index first, falling back to the local workspace hooks only when the daemon
// transport itself fails (never on normal tool or path-confinement errors).
//
// explore is the other way round: the session knows functions by name but no
// component or reference, so it is asked only for what no file on disk has, a
// function not saved yet or a name like the one asked for.
func wireMCPDaemon(srv *mcp.Server, dc *mcpDaemonClient) {
	if srv.Explain != nil {
		fallback := srv.Explain
		srv.Explain = func(file string, line int, match string) (string, error) {
			out, err := dc.ExplainCall(file, line, match)
			if err == nil || !dc.isTransportFailure(err) {
				return out, err
			}

			return fallback(file, line, match)
		}
	}

	if srv.ResolveRoute != nil {
		fallback := srv.ResolveRoute
		srv.ResolveRoute = func(routeStr, file string) (any, error) {
			out, err := dc.ResolveRoute(routeStr, file)
			if err == nil || !dc.isTransportFailure(err) {
				return out, err
			}

			return fallback(routeStr, file)
		}
	}

	if srv.LiveExplore != nil {
		onDisk := srv.LiveExplore
		srv.LiveExplore = func(query string, includeSource bool) (any, error) {
			out, err := onDisk(query, includeSource)
			if err == nil && !foundNothing(out) {
				return out, nil
			}

			live, derr := dc.LiveExplore(query, includeSource)
			if derr != nil || foundNothing(live) {
				return out, err
			}

			return live, nil
		}
	}
}

// foundNothing reports whether an explore answer names no file, component,
// function or call.
func foundNothing(answer any) bool {
	m, ok := answer.(map[string]any)
	if !ok || m["outline"] != nil || m["components"] != nil || m["similar"] != nil {
		return false
	}

	if refs, ok := m["references"].(map[string]any); ok && refs["total"] != 0 {
		return false
	}

	defs, _ := m["definitions"].([]map[string]any)

	return len(defs) == 0
}

func mcpConfigSummary(root string) (any, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	cfg, _ := daemon.FindConfig(absRoot)
	if cfg == nil {
		return map[string]any{
			"root":       absRoot,
			"configured": false,
		}, nil
	}

	r := cfg.Resolved()

	return map[string]any{
		"root":               absRoot,
		"configured":         true,
		"configPath":         cfg.Path,
		"workspaceFolders":   r.WorkspaceFolders,
		"frameworks":         r.Frameworks,
		"mappings":           r.Mappings,
		"componentResolvers": len(r.ComponentResolvers),
		"routesEnabled":      r.Routes.Enabled(),
		"lintingEnabled":     r.Linting,
	}, nil
}

// newWorkspaceExplainer traces call sites using the shared, incrementally
// refreshed workspace index.
func newWorkspaceExplainer(ws *mcpWorkspace, root string) mcp.Explainer {
	return func(file string, line int, match string) (string, error) {
		env, _, err := ws.get()
		if err != nil {
			return "", err
		}

		return explainAt(root, env, file, line, match)
	}
}

func explainAt(root string, env *explainEnv, file string, line int, match string) (string, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", file, err)
	}

	// The answer quotes the line it explains, so a file outside the
	// workspace would be read back to the caller; see absPaths.
	if err := withinRoot(file, abs, confine.Roots(root)); err != nil {
		return "", err
	}

	text, err := (vfs.OS{}).ReadFileString(abs)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", file, err)
	}

	text, _ = cfpath.AsTextString(text)

	var b strings.Builder

	if !env.explain(&b, abs, text, line, match) {
		return fmt.Sprintf("No call site found at %s:%d%s.\n", file, line,
			map[bool]string{true: "", false: " matching " + match}[match == ""]), nil
	}

	return b.String(), nil
}
