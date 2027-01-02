package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/lint"
	lintreport "github.com/cfmleditor/clif/internal/lint/report"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/unresolved"
)

// report is one generated known-issues file's content, before it is written.
type report struct {
	path    string
	content string
	entries int
}

// handleExport answers clif.exportUnresolved and clif.exportCFLint:
// it scans what exportScope says from disk and writes the findings to the
// knownIssues files marked generate kind, or to that kind's default file
// beside .clif.json (see config.GenerateTargets), then reloads the ones
// knownIssues lists so their entries are published straight away.
//
// Like generateCodeMap, it returns the paths at once and works in the
// background, reporting through window/showMessage.
func (s *Server) handleExport(kind string) (any, error) {
	roots, targets, writeRoots, err := s.exportScope(kind)
	if err != nil {
		// Zed ignores a command's result, error or not, so say it as well.
		s.notifyError(context.Background(), "The "+kind+" report was not written: "+err.Error())

		return nil, err
	}

	if _, busy := s.exporting.LoadOrStore(kind, true); busy {
		return nil, fmt.Errorf("a %s export is already running", kind)
	}

	s.safeGo("export:"+kind, func() {
		// context.Background: this goroutine outlives the handler, whose ctx
		// is pooled and reset on return.
		ctx := context.Background()

		msg, ok := func() (string, bool) {
			defer s.exporting.Delete(kind)

			return s.export(ctx, kind, roots, targets, writeRoots)
		}()

		// Said only once another export may start: whoever reads that this one
		// ended, and asks again at once, was told it was still running.
		if !ok {
			s.notifyError(ctx, msg)

			return
		}

		s.notifyInfo(ctx, msg)
	})

	return map[string]any{"paths": targets, "started": true}, nil
}

// export scans roots and writes the findings to targets. It returns what to
// tell the user of it, and whether it succeeded.
func (s *Server) export(ctx context.Context, kind string, roots, targets, writeRoots []string) (msg string, ok bool) {
	started := time.Now()

	s.notifyInfo(ctx, "Scanning the workspace for the "+kind+" report…")

	files := collectWorkspaceCFMLFiles(s, roots)

	var (
		reports []report
		left    int
		err     error
	)

	switch kind {
	case config.GenerateLint, config.GenerateCFLint:
		reports, left, err = s.cflintReports(ctx, files, targets)
	default:
		reports, left, err = s.unresolvedReports(files, targets)
	}

	if err != nil {
		return "The " + kind + " report failed: " + err.Error(), false
	}

	var written, unlisted []string

	for _, r := range reports {
		// Not writeReport, which refuses any symlink at the name: the
		// known-issues file is named in the config, and a project may keep
		// it behind a symlink on purpose. confine follows such a link only
		// while it stays inside writeRoots, so a cloned repository's link to
		// ~/.zshrc is refused at the moment of writing as well as by
		// exportScope.
		if err := confine.WriteFile(r.path, []byte(r.content), reportPerm, writeRoots); err != nil {
			return "Could not write " + r.path + ": " + err.Error(), false
		}

		written = append(written, fmt.Sprintf("%s (%d)", r.path, r.entries))

		// The file watcher would reload it too, but not every client
		// watches, and the export should show its result either way.
		if s.isKnownIssuesFile(r.path) {
			s.loadKnownIssuesFile(ctx, r.path)
		} else {
			unlisted = append(unlisted, filepath.Base(r.path))
		}
	}

	msg = fmt.Sprintf("The %s report: %s in %s.", kind, strings.Join(written, ", "), time.Since(started).Round(time.Millisecond))
	if left > 0 {
		msg += fmt.Sprintf(" %d findings under no report's directory were left out.", left)
	}

	if len(unlisted) > 0 {
		msg += fmt.Sprintf(` List %s under knownIssues in .clif.json to see the entries as diagnostics.`, strings.Join(unlisted, ", "))
	}

	s.log.Info("known issues exported", cflog.String("kind", kind), cflog.Strings("files", written), cflog.Int("leftOut", left))

	return msg, true
}

// exportScope is what an export scans and the files it writes. The unresolved
// report scans every workspace folder, since resolving a call reads them all.
// The CFLint report scans only the folders open in the editor (lintreport.ScanRoots,
// as the cflint CLI does with its arguments), and refuses a report file whose
// directory holds more than that, which rewriting would empty of everything
// else's entries. It used to lint every workspace folder: an acmeweb window,
// whose config lists all twelve sibling repos for resolution, linted all
// twelve and kept only acmeweb's findings.
//
// writeRoots is where a report may be written, after symlinks: the folders open
// in the editor and the config's own directory. Not the configured
// workspacePaths, since the config that names the report would then be naming
// where it may go, and a cloned repository's .clif.json could list "/" there
// and "../../.zshrc" as its report. Every target is checked against them here,
// so the export refuses before scanning rather than after.
func (s *Server) exportScope(kind string) (roots, targets, writeRoots []string, err error) {
	roots = s.searchRoots()
	if len(roots) == 0 {
		return nil, nil, nil, errors.New("no workspace root to scan; open a folder first")
	}

	open := s.editorRoots()

	configDir := roots[0]
	if len(open) > 0 {
		configDir = open[0]
	}

	if p, _ := s.governingConfig(); p != "" {
		configDir = filepath.Dir(p)
	}

	writeRoots = confine.Roots(append(slices.Clone(open), configDir)...)

	targets = config.GenerateTargets(s.KnownIssues, kind, configDir)
	if kind != config.GenerateLint && kind != config.GenerateCFLint {
		if err := checkTargets(targets, writeRoots); err != nil {
			return nil, nil, nil, err
		}

		return roots, targets, writeRoots, nil
	}

	if len(open) == 0 {
		open = []string{configDir}
	}

	targets, err = lintreport.WriteTargets(targets, open)
	if err != nil {
		return nil, nil, nil, fmt.Errorf(`%w. Open that folder, or list a report file under %s in knownIssues with "generate": "lint"`,
			err, strings.Join(open, ", "))
	}

	if err := checkTargets(targets, writeRoots); err != nil {
		return nil, nil, nil, err
	}

	roots = lintreport.ScanRoots(open, configDir, s.WorkspaceFolders)

	return roots, targets, writeRoots, nil
}

// checkTargets refuses the export when any report would land, after symlinks,
// outside writeRoots.
func checkTargets(targets, writeRoots []string) error {
	for _, t := range targets {
		if _, err := confine.Check(t, writeRoots); err != nil {
			return err
		}
	}

	return nil
}

// unresolvedReports runs the unresolved scan the CLI runs, with this
// session's settings, and splits it across targets.
func (s *Server) unresolvedReports(files, targets []string) ([]report, int, error) {
	rep := unresolved.Scan(s.FS, files, nil, s.batchUnresolvedOptions())
	if rep.Err != nil {
		return nil, 0, rep.Err
	}

	byTarget, rest := unresolved.SplitByTarget(rep.Calls, targets)

	out := make([]report, 0, len(targets))

	for _, t := range targets {
		var b strings.Builder

		skipped := unresolved.WriteKnownIssues(&b, byTarget[t], filepath.Dir(t), false, unresolved.RegenerateHint, s.Version)
		out = append(out, report{path: t, content: b.String(), entries: len(byTarget[t]) - skipped})
	}

	return out, len(rest), nil
}

// cflintReports runs the lint rules over files and splits its
// findings across targets. It builds a dedicated engine with a batch
// InferArgs-enabled unresolved checker (matching `clif lint --write` and
// `clif.exportUnresolved`), built lazily on first UNRESOLVED check so projects
// that do not enable UNRESOLVED pay no extra indexing cost.
func (s *Server) cflintReports(ctx context.Context, files, targets []string) ([]report, int, error) {
	s.mu.RLock()
	engine := s.LintEngine
	minSeverity := s.LintMinSeverity
	overrides := lint.ConfigOverrides{
		Includes:     s.LintIncludes,
		Rules:        s.LintRules,
		Parameters:   s.LintParameters,
		ExcludeFiles: s.LintExcludeFiles,
	}
	cfmlEngine := s.CFMLEngine
	s.mu.RUnlock()

	runner, err := lint.NewEngine(engine, minSeverity, s.Version)
	if err != nil {
		return nil, 0, err
	}

	res := s.getResolver()
	if !s.workspaceIndexed.Load() && len(s.WorkspaceFolders) > 0 {
		lint.IndexIncludes(res, s.WorkspaceFolders)
	}

	runner.SetResolver(res)
	runner.SetUnresolvedChecker(s.batchUnresolvedChecker(files))
	runner.SetConfigOverrides(overrides)
	runner.SetCFMLEngine(cfmlEngine)

	found, err := runner.ScanFiles(ctx, files)
	if err != nil {
		return nil, 0, err
	}

	reports, left := lintreport.Reports(found, targets, s.Version, config.LintEngineNative)

	out := make([]report, 0, len(reports))
	for _, r := range reports {
		out = append(out, report{path: r.Path, content: r.Content, entries: r.Entries})
	}

	return out, left, nil
}

// batchUnresolvedChecker builds a batch resolver once, on first use, from
// batchUnresolvedOptions, so `clif.exportLint` reports what
// `clif.exportUnresolved` does.
func (s *Server) batchUnresolvedChecker(files []string) lint.UnresolvedChecker {
	return unresolved.LintChecker(sync.OnceValues(func() (*resolve.Resolver, *unresolved.Options) {
		opt := s.batchUnresolvedOptions()

		return unresolved.NewResolver(s.FS, files, opt), opt
	}))
}

// batchUnresolvedOptions are the options the server's batch scans for
// unresolved calls run with: the exported report and the export's lint rule
// UNRESOLVED alike. They resolve with the session's own settings, read back
// from its resolver rather than copied field by field, and infer an untyped
// argument from its callers as the CLI's default does: without that the
// exported report listed calls `clif unresolved` accepts. They scan the folders
// the session was configured with, not every root an open document has added.
func (s *Server) batchUnresolvedOptions() *unresolved.Options {
	opt := &unresolved.Options{InferArgs: true, Settings: *s.getResolver().Settings()}
	opt.WorkspaceFolders = s.WorkspaceFolders

	return opt
}

// unresolvedChecker is the lint rule UNRESOLVED's check in the editor: the
// session's resolver, whose index the workspace walk fills, so linting a file
// builds no index of its own. It reports nothing until that walk is done.
func (s *Server) unresolvedChecker() lint.UnresolvedChecker {
	return unresolved.LintChecker(func() (*resolve.Resolver, *unresolved.Options) {
		if !s.workspaceIndexed.Load() {
			return nil, nil
		}

		return s.getResolver(), &unresolved.Options{}
	})
}
