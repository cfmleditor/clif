package server

import (
	"context"
	"maps"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/lint"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
)

// lintSettings is the part of a resolved config that decides how files are
// linted: the fields initLinter builds the linter from.
type lintSettings struct {
	Linting      bool
	MinSeverity  string
	Engine       string
	Includes     []string
	Rules        map[string]string
	Parameters   map[string]any
	ExcludeFiles []string
}

func (s *Server) currentLintSettings() lintSettings {
	return lintSettings{
		Linting:      s.Linting,
		MinSeverity:  s.LintMinSeverity,
		Engine:       s.LintEngine,
		Includes:     s.LintIncludes,
		Rules:        s.LintRules,
		Parameters:   s.LintParameters,
		ExcludeFiles: s.LintExcludeFiles,
	}
}

// reloadLintConfig re-reads the session's config file after it changed and,
// when its linting settings differ, rebuilds the linter from them and lints
// every open document again (or clears their lint diagnostics, when linting
// was switched off).
//
// The linter used to be built once, at initialize, so an edit to linting.*
// (an includes list, a rule's severity, a parameter) did nothing until the
// editor restarted the server, and a daemon outlives any one editor window.
// Only the linting block is re-read: the rest of the config (resolvers,
// mappings, the index's scope) still needs a restart. A .cflintrc needs
// nothing, being read afresh on every lint run.
func (s *Server) reloadLintConfig(ctx context.Context) {
	fileCfg := s.readConfigFile(s.lintConfigPath)
	if fileCfg == nil {
		s.log.Warn("config changed but could not be read; keeping the lint settings", cflog.String("path", s.lintConfigPath))

		return
	}

	var editorCfg *config.JSON
	if s.editorLinting != nil {
		editorCfg = &config.JSON{Linting: s.editorLinting}
	}

	r := config.ResolveFile(config.Merge(editorCfg, fileCfg), s.lintConfigPath)
	next := lintSettings{
		Linting:      r.Linting,
		MinSeverity:  r.LintMinSeverity,
		Engine:       r.LintEngine,
		Includes:     r.LintIncludes,
		Rules:        r.LintRules,
		Parameters:   r.LintParameters,
		ExcludeFiles: r.LintExcludeFiles,
	}

	s.mu.Lock()

	if reflect.DeepEqual(s.currentLintSettings(), next) {
		s.mu.Unlock()

		return
	}

	s.Linting = next.Linting
	s.LintMinSeverity = next.MinSeverity
	s.LintEngine = next.Engine
	s.LintIncludes = next.Includes
	s.LintRules = next.Rules
	s.LintParameters = next.Parameters
	s.LintExcludeFiles = next.ExcludeFiles
	s.linter = nil
	s.shadowChecked = nil
	s.shadowWarned = nil

	open := slices.Collect(maps.Keys(s.documents))
	s.mu.Unlock()

	s.log.Info("lint settings changed; rebuilding the linter", cflog.String("path", s.lintConfigPath))

	s.initLinter()

	for _, u := range open {
		if !next.Linting {
			s.setDiagnostics(ctx, u, sourceLint, []protocol.Diagnostic{})

			continue
		}

		s.safeGo("relint", func() { s.runDiagnostics(ctx, u) })
	}
}

// warnIncludesShadow reports, once per .cflintrc, that the session's
// linting.includes replaces the includes list of the .cflintrc governing
// filePath and differs from it (see lint.IncludesShadow). The first is shown
// to the user; every one is logged.
func (s *Server) warnIncludesShadow(ctx context.Context, filePath string) {
	dir := filepath.Dir(filePath)

	s.mu.Lock()

	includes, configFile := s.LintIncludes, s.lintConfigPath
	if len(includes) == 0 || s.shadowChecked[dir] {
		s.mu.Unlock()

		return
	}

	if s.shadowChecked == nil {
		s.shadowChecked = make(map[string]bool)
		s.shadowWarned = make(map[string]bool)
	}

	s.shadowChecked[dir] = true
	s.mu.Unlock()

	for _, sh := range lint.ShadowedIncludes([]string{filePath}, includes, configFile) {
		s.mu.Lock()
		if s.shadowWarned == nil {
			// reloadLintConfig cleared shadow state while ShadowedIncludes was running.
			s.mu.Unlock()

			return
		}

		first := len(s.shadowWarned) == 0
		seen := s.shadowWarned[sh.CFLintRC]
		s.shadowWarned[sh.CFLintRC] = true
		s.mu.Unlock()

		if seen {
			continue
		}

		s.log.Warn(sh.String())

		if first {
			s.notify(ctx, protocol.MethodWindowShowMessage, &protocol.ShowMessageParams{
				Type:    protocol.MessageTypeWarning,
				Message: "clif: " + sh.String() + ". Other folders may differ too; see the clif log.",
			})
		}
	}
}
