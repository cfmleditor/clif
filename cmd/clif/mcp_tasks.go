package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.lsp.dev/protocol"

	cfpath "github.com/cfmleditor/clif/internal/path"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/unresolved"
	"github.com/cfmleditor/clif/internal/vfs"
)

// The MCP server's task tools run what the CLI subcommands run, through the
// same functions, so a tool and its command cannot disagree. Each checks its
// paths first: a path that does not exist would otherwise scan nothing and
// answer "no findings", which reads as a clean bill of health.

// absPaths makes every path absolute and fails on one that does not exist, or
// that lies outside root after symlinks.
//
// The paths come from whatever is driving the assistant, which reads them out
// of files, web pages and tool output as well as from the user. Without the
// check a tool call could scan, lint or quote any file the user can read: an
// SSH key's first line in an explain_call answer, a home directory's every
// .cfm in a lint. root is the workspace --root names (see mcpRoot).
func absPaths(root string, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	roots := confine.Roots(root)

	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}

		// Confined first, so the error for a path outside does not say
		// whether it exists.
		if err := withinRoot(p, abs, roots); err != nil {
			return nil, err
		}

		if _, err := os.Stat(abs); err != nil {
			return nil, fmt.Errorf("%s does not exist (paths are relative to %s)", p, mustGetwd())
		}

		out = append(out, abs)
	}

	return out, nil
}

// withinRoot refuses abs, the path p names, when it resolves outside roots.
func withinRoot(p, abs string, roots []string) error {
	resolved, err := confine.Resolve(abs)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}

	if !confine.Within(resolved, roots) {
		return fmt.Errorf("%s is outside the workspace root %s; start the server with --root to serve another directory", p, strings.Join(roots, ", "))
	}

	return nil
}

func mustGetwd() string {
	wd, _ := os.Getwd()

	return wd
}

// unresolvedCall is unresolved.Call with a 1-based line, as editors and the
// CLI's text output number them, and as explain_call expects one.
type unresolvedCall struct {
	File      string `json:"file"`
	Line      uint32 `json:"line"`
	Caller    string `json:"caller,omitempty"`
	Call      string `json:"call"`
	Reason    string `json:"reason"`
	Unchecked int    `json:"unchecked,omitempty"`
}

type missingBase struct {
	Component string `json:"component"`
	Files     int    `json:"files"`
	Calls     int    `json:"calls"`
}

func sameConfigPath(a, b *daemon.Config) bool {
	var pa, pb string
	if a != nil {
		pa = a.Path
	}

	if b != nil {
		pb = b.Path
	}

	return pa == pb
}

// governingConfig is the directory the first of paths is in, and the config
// that governs it. A repository can hold several projects under one root.
func governingConfig(paths []string) (string, *daemon.Config) {
	dir := paths[0]
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	cfg, _ := daemon.FindConfig(dir)

	return dir, cfg
}

func mcpUnresolvedWithWorkspace(ws *mcpWorkspace, root string, paths []string, globalDefs bool, limit int) (any, error) {
	abs, err := absPaths(root, paths)
	if err != nil {
		return nil, err
	}

	var (
		rep       unresolved.Report
		cfg       *daemon.Config
		searchDir string
		usedWS    bool
	)

	if ws != nil {
		var subCfg *daemon.Config

		searchDir, subCfg = governingConfig(abs)

		if env, wsCfg, wsErr := ws.get(); wsErr == nil && env != nil && sameConfigPath(wsCfg, subCfg) {
			fsys := env.resolver.FS
			// The session's index is the whole root, whatever paths were asked
			// for, so they always narrow the report.
			scanFiles, targetErr := scanTargets(fsys, abs, true)
			opt := *env.opt
			opt.GlobalDefs = globalDefs
			rep = unresolved.ScanWithResolver(fsys, env.resolver, ws.files(), scanFiles, &opt)
			rep.Err = errors.Join(targetErr, rep.Err)
			cfg = wsCfg
			usedWS = true
		}
	}

	if !usedWS {
		rep, cfg, searchDir = scanUnresolved(abs, &unresolvedFlags{globalDefs: globalDefs})
	}

	// What could not be read is said beside what was found, unless it was all.
	if rep.Err != nil && rep.Scanned <= rep.Skipped {
		return nil, rep.Err
	}

	calls := make([]unresolvedCall, 0, len(rep.Calls))

	for i := range rep.Calls {
		c := &rep.Calls[i]

		calls = append(calls, unresolvedCall{
			File: c.File, Line: c.Line + 1, Caller: c.Caller,
			Call: c.CallText(), Reason: c.Explanation(), Unchecked: c.Unchecked,
		})
	}

	out := mcp.Limited("calls", calls, limit)
	out["resolved"] = rep.Resolved
	out["filesScanned"] = rep.Scanned - rep.Skipped
	addUnread(out, rep.Err)

	if cfg != nil {
		out["config"] = cfg.Path
	}

	if bases := unresolved.MissingBases(rep.Calls); len(bases) > 0 {
		capLen := len(bases)
		if limit > 0 && capLen > limit {
			capLen = limit
		}

		list := make([]missingBase, 0, capLen)
		for _, b := range bases[:capLen] {
			list = append(list, missingBase{Component: b.Component, Files: b.Files, Calls: b.Calls})
		}

		out["missingBases"] = list
		out["missingBasesNote"] = "Base components that do not resolve; a mapping or workspace path for each checks the calls it leaves unchecked."
	}

	if hint := presetHint(cfg, searchDir); hint != "" {
		out["hint"] = hint
	}

	return out, nil
}

// addUnread names in out the files err says could not be read. One of them
// used to be the whole answer.
func addUnread(out map[string]any, err error) {
	if err == nil {
		return
	}

	var messages []string

	var each func(error)

	each = func(err error) {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range joined.Unwrap() {
				each(e)
			}

			return
		}

		messages = append(messages, err.Error())
	}

	each(err)

	const shown = 20

	out["filesUnread"] = len(messages)
	out["unread"] = messages[:min(len(messages), shown)]
}

// reference is refs.Entry with a 1-based line.
type reference struct {
	File      string `json:"file"`
	Line      uint32 `json:"line"`
	Function  string `json:"function,omitempty"`
	Variable  string `json:"variable,omitempty"`
	Call      string `json:"call,omitempty"`
	Component string `json:"component,omitempty"`
	Resolved  bool   `json:"resolved"`
	Reason    string `json:"reason,omitempty"`
}

func mcpFindRefsWithWorkspace(ws *mcpWorkspace, root, target string, paths []string, limit int) (any, error) {
	var (
		resolver    *resolve.Resolver
		resolverFor func(string) *resolve.Resolver
	)

	// A path under another project's config is read by that config's mappings.
	if abs, err := absPaths(root, paths); ws != nil && err == nil && len(abs) > 0 {
		_, cfg := governingConfig(abs)

		if env, wsCfg, wsErr := ws.get(); wsErr == nil && env != nil && sameConfigPath(wsCfg, cfg) {
			resolver, resolverFor = env.resolver, env.resolverFor
		}
	}

	return mcpFindRefsWithResolver(resolver, resolverFor, root, target, paths, limit)
}

func mcpFindRefsWithResolver(resolver *resolve.Resolver, resolverFor func(string) *resolve.Resolver, root, target string, paths []string, limit int) (any, error) {
	abs, err := absPaths(root, paths)
	if err != nil {
		return nil, err
	}

	target = strings.TrimSpace(target)
	fsys := vfs.OS{}

	if resolver == nil {
		resolver, resolverFor = workspaceResolver(abs, cfpath.CollectCFML(fsys, abs))
	}

	entries, scanned := refs.FindTarget(fsys, abs, target, resolver, resolverFor)

	return referencesResult(entries, scanned, target, limit), nil
}

// referencesResult is what a tool answers with for the references found.
func referencesResult(entries []refs.Entry, scanned int, target string, limit int) map[string]any {
	list := make([]reference, 0, len(entries))

	for i := range entries {
		e := &entries[i]

		list = append(list, reference{
			File: e.File, Line: e.Line + 1, Function: e.Function, Variable: e.Variable,
			Call: e.Call, Component: e.Component, Resolved: e.Resolved, Reason: e.Reason,
		})
	}

	out := mcp.Limited("references", list, limit)
	out["target"] = target
	out["filesScanned"] = scanned

	return out
}

// initMCPLintEngine builds the lint engine for the MCP lint tool, sharing the
// live mcpWorkspace resolver when it governs the same config.
//
// The rules read the whole project cfg is of, whatever paths were asked for:
// the workspace under root, or the folder of a project within it.
func initMCPLintEngine(ws *mcpWorkspace, root string, cfg *daemon.Config) (*lint.NativeRunner, bool, error) {
	minSeverity := ""
	engineName := ""

	var (
		lintOverrides lint.ConfigOverrides
		resolved      *config.Resolved
	)

	wsRoots := []string{root}

	if cfg != nil {
		minSeverity = cfg.LintMinSeverity()
		engineName = cfg.LintEngine()
		lintOverrides = lint.ConfigOverridesFromResolved(cfg.Resolved())
		resolved = cfg.Resolved()

		dir := filepath.Dir(cfg.Path)
		if report.Within(dir, root) {
			wsRoots = []string{dir}
		}

		wsRoots = report.ScanRoots(wsRoots, dir, cfg.WorkspaceFolders())
	}

	// Stderr: stdout is the protocol's.
	if notice := config.LintEngineRemoved(engineName); notice != "" {
		fmt.Fprintf(os.Stderr, "warning: %s\n", notice)
	}

	r, err := lint.NewEngine(engineName, minSeverity, version)
	if err != nil {
		return nil, false, fmt.Errorf("linter unavailable: %w", err)
	}

	r.SetConfigOverrides(lintOverrides)

	sharedWS := false

	// Share the live mcpWorkspace resolver when it governs the same config,
	// avoiding two extra full workspace indexes + metadataCaches in RAM.
	if ws != nil {
		if env, wsCfg, wsErr := ws.get(); wsErr == nil && env != nil && sameConfigPath(wsCfg, cfg) {
			sharedWS = true

			attachMCPLintWorkspace(r, env)
		}
	}

	if !sharedWS {
		r.SetResolver(lint.WorkspaceResolver(resolved, cliWorkspaceFolders(vfs.OS{}, cfg, wsRoots), wsRoots))
		r.SetUnresolvedChecker(lintUnresolved(wsRoots))
	}

	if resolved != nil {
		r.SetCFMLEngine(resolved.CFMLEngine)
	}

	return r, sharedWS, nil
}

func attachMCPLintWorkspace(r *lint.NativeRunner, env *explainEnv) {
	r.SetResolver(env.resolver)
	r.SetUnresolvedChecker(unresolved.LintChecker(func() (*resolve.Resolver, *unresolved.Options) {
		return env.resolver, env.opt
	}))
}

// configVersion names cfg, as it is on disk now.
func configVersion(cfg *daemon.Config) string {
	if cfg == nil {
		return ""
	}

	info, err := os.Stat(cfg.Path)
	if err != nil {
		return cfg.Path
	}

	return fmt.Sprintf("%s %d %d", cfg.Path, info.ModTime().UnixNano(), info.Size())
}

// newMCPLinterWithWorkspace builds the lint tool, which lints each file by its
// own project's settings, as clif lint does. A runner is made on the first call
// that needs it, since one indexes the workspace, and a server most sessions
// never ask to lint should not pay that at startup.
func newMCPLinterWithWorkspace(ws *mcpWorkspace, root string) mcp.Linter {
	const maxNestedRunners = 8

	type cachedRunner struct {
		runner *lint.NativeRunner
		shared bool
	}

	var (
		mu sync.Mutex
		// runners caches the live workspace's project runner and up to
		// maxNestedRunners nested-project runners keyed by configVersion(cfg),
		// so repeated lint calls on a nested project do not rebuild its
		// WorkspaceResolver and include index on every invocation.
		runners = map[string]cachedRunner{}
	)

	engineFor := func(cfg *daemon.Config) (*lint.NativeRunner, error) {
		made := configVersion(cfg)
		if entry, ok := runners[made]; ok {
			if entry.shared {
				// Refresh the shared live workspace before linting so edited files
				// on disk are reflected without rebuilding a separate index.
				if env, _, wsErr := ws.get(); wsErr == nil && env != nil {
					attachMCPLintWorkspace(entry.runner, env)
				}
			}

			return entry.runner, nil
		}

		r, shared, err := initMCPLintEngine(ws, root, cfg)
		if err == nil {
			if len(runners) >= maxNestedRunners {
				for k, v := range runners {
					if !v.shared {
						delete(runners, k)

						break
					}
				}
			}

			runners[made] = cachedRunner{runner: r, shared: shared}
		}

		return r, err
	}

	return func(paths []string, limit int) (any, error) {
		abs, err := absPaths(root, paths)
		if err != nil {
			return nil, err
		}

		mu.Lock()
		defer mu.Unlock()

		files := cfpath.CollectCFML(vfs.OS{}, abs)
		if len(files) == 0 {
			return nil, errors.New("no CFML files under the paths given")
		}

		_, used := governingConfig(abs)

		projects, err := lintProjects(used, abs, files)
		if err != nil {
			return nil, err
		}

		found := map[string][]protocol.Diagnostic{}

		var unread []error

		for i := range projects {
			if len(projects[i].files) == 0 {
				continue
			}

			r, err := engineFor(projects[i].cfg)
			if err != nil {
				return nil, err
			}

			run, err := r.Lint(context.Background(), projects[i].files)
			if part, ok := errors.AsType[*report.UnreadError](err); ok && run != nil {
				unread = append(unread, part.Errs...)
			} else if err != nil {
				return nil, fmt.Errorf("lint failed: %w", err)
			}

			maps.Copy(found, run.Diagnostics())
		}

		if len(unread) == len(files) {
			return nil, fmt.Errorf("lint failed: %w", errors.Join(unread...))
		}

		out := mcp.Limited("findings", report.Findings(found), limit)
		out["filesLinted"] = len(files) - len(unread)
		addUnread(out, errors.Join(unread...))

		return out, nil
	}
}
