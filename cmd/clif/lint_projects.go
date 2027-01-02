package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/lint/report"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// lintProject is the files of a lint run that one config governs, linted by its
// settings.
type lintProject struct {
	cfg   *daemon.Config // nil for files no config governs in a run with none
	files []string
	// roots are what was asked for of the project: where its rules look for
	// components and templates when its config names no workspacePaths.
	roots []string
}

// lintProjects groups files by the .clif.json nearest above each, so that a run
// over several projects lints each as a run on it alone does; every file went
// by the config above the first path. A file under no config goes by the run's
// (used), as in `clif unresolved`. The run's own project comes first, even with
// no files; the others are in the order their files are in.
//
// A project's config that cannot be read is an error: its files would be linted
// by settings that are not theirs.
func lintProjects(used *daemon.Config, scanRoots, files []string) ([]lintProject, error) {
	projects := []lintProject{{cfg: used}}
	of := map[string]int{"": 0} // config path → index in projects
	nearest := map[string]string{}

	for _, f := range files {
		path := nearestConfig(nearest, filepath.Dir(f))

		i, seen := of[path]
		if !seen {
			if used != nil && (cfpath.SamePath(path, used.Path) || sameFile(path, used.Path)) {
				of[path] = 0
			} else {
				cfg, err := daemon.FindConfig(filepath.Dir(path))
				if err != nil {
					return nil, fmt.Errorf("the config says what lint reports, and one cannot be used: %w", err)
				}

				// Deleted since it was found, with nothing above it.
				if cfg == nil {
					cfg = used
				}

				of[path] = len(projects)
				projects = append(projects, lintProject{cfg: cfg})
			}

			i = of[path]
		}

		projects[i].files = append(projects[i].files, f)
	}

	if len(projects) == 1 {
		projects[0].roots = scanRoots

		return projects, nil
	}

	for _, r := range scanRoots {
		if i, ok := of[nearestConfig(nearest, dirOf(r))]; ok && !slices.Contains(projects[i].roots, r) {
			projects[i].roots = append(projects[i].roots, r)
		}
	}

	for i := range projects {
		p := &projects[i]
		if p.cfg == nil {
			continue
		}

		// Reached from a folder above it, the whole project was asked for.
		dir := filepath.Dir(p.cfg.Path)
		if len(p.roots) == 0 || slices.ContainsFunc(scanRoots, func(r string) bool { return r != dir && report.Within(dir, r) }) {
			p.roots = []string{dir}
		}
	}

	return projects, nil
}

// nearestConfig is the path of the config that governs files in dir, "" for
// none, remembered in seen for every folder walked.
func nearestConfig(seen map[string]string, dir string) string {
	path, ok := seen[dir]
	if ok {
		return path
	}

	if found := config.CandidatesIn(dir); len(found) > 0 {
		path = found[0]
	} else if parent := filepath.Dir(dir); parent != dir {
		path = nearestConfig(seen, parent)
	}

	seen[dir] = path

	return path
}

// dirOf is path, or the folder of a path that is a file.
func dirOf(path string) string {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return filepath.Dir(path)
	}

	return path
}

// lintRun is what a lint run holds for every project in it.
type lintRun struct {
	// engine and minSeverity are what a project whose config says configured
	// ("" when it says nothing) is linted with.
	engine      func(configured string) string
	minSeverity func(configured string) string
	unresolved  lint.UnresolvedChecker
	logf        func(string, ...any)
	// rules and noSuppress make the run an audit (NativeRunner.SetAudit).
	rules      []string
	noSuppress bool
}

// lint lints each project by its own settings and returns the findings as one
// run. sources, when not nil, holds the content to lint in place of the files'.
// Files that could not be read are a report.UnreadError beside the run.
func (r *lintRun) lint(projects []lintProject, sources []report.Source) (*report.Run, error) {
	var content map[string]report.Source
	if sources != nil {
		content = make(map[string]report.Source, len(sources))
	}

	for _, s := range sources {
		content[s.Path] = s
	}

	merged := &report.Run{}

	var unread report.UnreadError

	for i := range projects {
		p := &projects[i]
		if len(p.files) == 0 && len(projects) > 1 {
			continue
		}

		if i > 0 && p.cfg != nil {
			r.logf("Using config: %s for %d of the files\n", p.cfg.Path, len(p.files))
		}

		run, err := r.lintOne(p, content)

		var part *report.UnreadError
		if run != nil && errors.As(err, &part) {
			unread.Errs = append(unread.Errs, part.Errs...)
			err = nil
		}

		if err != nil {
			// Which of several configs asks for what cannot be done.
			if p.cfg != nil {
				err = fmt.Errorf("linting by %s: %w", p.cfg.Path, err)
			}

			return nil, err
		}

		if len(projects) == 1 {
			merged = run

			break
		}

		merged.Add(run)
	}

	if len(projects) > 1 {
		merged.Sort()
	}

	if len(unread.Errs) > 0 {
		return merged, &unread
	}

	return merged, nil
}

// lintOne lints p's files, or, when content is not nil, what it holds for them.
func (r *lintRun) lintOne(p *lintProject, content map[string]report.Source) (*report.Run, error) {
	runner, err := r.runner(p)
	if err != nil {
		return nil, err
	}

	if content == nil {
		return runner.Lint(context.Background(), p.files)
	}

	sources := make([]report.Source, 0, len(p.files))
	for _, f := range p.files {
		sources = append(sources, content[f])
	}

	return runner.LintContent(context.Background(), sources)
}

// runner is the engine p's settings ask for, with its warnings about them said.
func (r *lintRun) runner(p *lintProject) (*lint.NativeRunner, error) {
	var (
		overrides  lint.ConfigOverrides
		resolved   *config.Resolved
		configPath string
		engineName string
		severity   string
	)

	if p.cfg != nil {
		resolved = p.cfg.Resolved()
		overrides = lint.ConfigOverridesFromResolved(resolved)
		configPath = p.cfg.Path
		engineName = p.cfg.LintEngine()
		severity = p.cfg.LintMinSeverity()
	}

	engineName = r.engine(engineName)

	warnLintConfig(p.cfg, overrides, p.files)

	for _, sh := range lint.ShadowedIncludes(p.files, overrides.Includes, configPath) {
		r.logf("warning: %s\n", sh)
	}

	runner, err := lint.NewEngine(engineName, r.minSeverity(severity), version)
	if err != nil {
		return nil, fmt.Errorf("linter unavailable: %w", err)
	}

	runner.SetConfigOverrides(overrides)

	if resolved != nil {
		runner.SetCFMLEngine(resolved.CFMLEngine)
	}

	if len(r.rules) > 0 || r.noSuppress {
		runner.SetAudit(r.rules, r.noSuppress)
	}

	// The same folders for components and for includes: a template linted on its
	// own reads variables that the one including it, elsewhere in the project,
	// sets.
	folders := cliWorkspaceFolders(vfs.OS{}, p.cfg, p.roots)
	runner.SetResolver(lint.WorkspaceResolver(resolved, folders, folders))
	runner.SetUnresolvedChecker(r.unresolved)

	return runner, nil
}

// findLintConfig is the config above dir, for a run that cannot be trusted
// without the settings of one that does not parse.
func findLintConfig(dir string) *daemon.Config {
	cfg, err := daemon.FindConfig(dir)
	if err != nil {
		if _, ok := errors.AsType[*daemon.InvalidConfigError](err); !ok {
			cflintFailf("reading config for %s: %v\n", dir, err)
		}

		cflintFailf("the config says what lint reports: fix it and run again\n")
	}

	return cfg
}

// warnLintConfig says on stderr, --quiet or not, what the config's linting
// block names that lint does not know (lint.ConfigProblems), and what the
// .cflintrc files of the files linted do (lint.RCProblems).
func warnLintConfig(cfg *daemon.Config, o lint.ConfigOverrides, files []string) {
	// linting.includes replaces every .cflintrc's.
	if len(o.Includes) == 0 {
		for _, p := range lint.RCProblems(files) {
			fmt.Fprintf(os.Stderr, "clif: warning: %s\n", p)
		}
	}

	if cfg == nil {
		return
	}

	for _, p := range lint.ConfigProblems(cfg.LintMinSeverity(), o) {
		fmt.Fprintf(os.Stderr, "clif: warning: %s: %s\n", cfg.Path, p)
	}
}
