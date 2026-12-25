package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/cflint"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/knownissues"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/lint/report"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

const cflintUsage = `usage: clif lint [options] <path> [...]
       clif lint --staged | --changed <ref> [options] [<path> ...]

Run lint checks over files or directories. Project .cflintrc rules and
inline suppressions apply, and an unparseable .cflintrc is an error (exit 2)
rather than being silently replaced by default rules.

Only the paths given are linted. Naming the config's own directory lints the
folders its workspacePaths list beneath it; folders outside it are there for
resolution and are never linted.

What to lint:
  <path> ...          files and directories
  --staged            the staged .cfm/.cfc files, as staged: the index
                      content, not the working tree, so an unstaged edit
                      neither hides nor adds a finding (a pre-commit hook)
  --changed <ref>     the .cfm/.cfc files changed between <ref> and HEAD
                      (git diff <ref>...HEAD), from the working tree (CI)
  --changed-lines     with --staged or --changed, report only findings on lines
                      the change adds or alters: a finding elsewhere in a
                      touched file was there before it
  With --staged or --changed, paths narrow the files to those under them; with
  none, the git repository holding the working directory is used.

Output:
  --format <f>        report (default): a known-issues report, one issue per
                      line, paths relative to the .clif.json above the first
                      path, which the editors read as diagnostics
                      text: text lint report, ending "Total issues:N"
                      json: JSON lint report (top-level "issues"), with
                      totals per rule and per severity over the whole run
                      sarif: SARIF 2.1.0, rule ids being lint rule codes, paths
                      relative to the repository or the config's directory
                      sonar: SonarQube's generic external issue format (10.3+),
                      for sonar.externalIssuesReportPaths: each rule marked as
                      security, reliability or maintainability; paths as sarif
  --out <file>        write to this file instead of stdout. A report is written
                      with paths relative to the file's directory, which must
                      hold every path linted
  --write             write the report files the config's knownIssues entries
                      with "generate": "lint" name (report format only). A
                      report whose directory holds more than was linted is
                      refused, since rewriting it would drop the entries for
                      everything else; lint its whole directory, or use --out
  -q, --quiet         no progress on stderr

Baseline:
  --baseline <file>   report, and fail on, only findings the file does not
                      list. The file is a known-issues report, as
                      clif lint --out <file> writes one; a finding matches
                      an entry by file, rule and message, not line, so an
                      edit above it does not make it new. Entries no longer
                      found are listed on stderr: regenerate the file to drop
                      them

Audit:
  --rules <a,b>       run only these native rules, on every file given,
                      whatever the .cflintrc and linting.* rule lists enable
                      (experimental rules included); excludeFiles still apply
  --no-suppress       ignore @CFLintIgnore and // cflint ignore: comments, to
                      see findings someone silenced. Neither writes a report
                      (--write) or compares (--compare); both run the native
                      engine

Severity:
  --min-severity <l>  report, and fail on, lint levels at or above <l>:
                      FATAL, CRITICAL, ERROR, WARNING, CAUTION, INFO, COSMETIC.
                      Overrides linting.minSeverity in the config
  --strict            report and fail on every level, whatever the config says

Engine:
  --engine <e>        lint backend: native (default, pure-Go in-process),
                      cflint (external CFLint binary), or hybrid (native rules
                      + cflint fallback for uncovered rules). cflint and
                      hybrid are deprecated and will be removed.
                      Overrides linting.engine in the config
  --compare           run both native and cflint over the selection and print a
                      per-rule parity and timing comparison

Exit status:
  0  no findings, or a known-issues report was written (--write, or --out in
     the report format: a regeneration, expected to hold findings)
  1  findings
  2  the run could not be trusted: a path or workspacePaths folder that does
     not exist or cannot be read, an unparseable .clif.json or .cflintrc,
     linter unavailable or failing, not a git repository for --staged/--changed,
     or a usage error
`

// clif cflint's exit statuses. A gate reads 1 as "the code has findings" and
// anything else non-zero as "the check itself did not run", so a broken run
// never passes for a clean one and never reads as the code's fault either.
const (
	exitCFLintFindings = 1
	exitCFLintError    = 2
)

// cflintFormats are the --format values.
var cflintFormats = []string{"report", "text", "json", "sarif", "sonar"}

// cflintFailf reports an error that makes the run untrustworthy and exits with
// exitCFLintError.
func cflintFailf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	os.Exit(exitCFLintError)
}

// cflintExitCode is the status a run that completed exits with: findings fail
// it, unless it was writing a known-issues report, which is a regeneration and
// expected to hold findings.
func cflintExitCode(findings int, regenerating bool) int {
	if findings > 0 && !regenerating {
		return exitCFLintFindings
	}

	return 0
}

// cflintFlags is what cmdCFLint's arguments ask for.
type cflintFlags struct {
	out         string
	baseline    string
	format      string
	minSeverity string
	engine      string
	changed     string
	roots       []string
	write       bool
	strict      bool
	quiet       bool
	staged      bool
	lines       bool
	compare     bool
	// rules and noSuppress make the run an audit (lint.AttachAudit).
	rules      []string
	noSuppress bool
}

// regenerating reports whether the run writes a known-issues report, the one
// output that holds findings by design and so does not fail on them.
func (fl *cflintFlags) regenerating() bool {
	return fl.format == "report" && (fl.write || fl.out != "")
}

func parseCFLintFlags(args []string) cflintFlags {
	fl := cflintFlags{format: "report"}

	// The arguments are consumed from the front, an option taking its value
	// with it. A counted loop advancing its own index from a closure read as
	// a plain range to the linter, whose fix silently stopped skipping values.
	rest := args

	for len(rest) > 0 {
		arg := rest[0]
		rest = rest[1:]
		name, inline, hasInline := strings.Cut(arg, "=")

		// value reads an option's value, given as --opt value or --opt=value.
		value := func() string {
			if hasInline {
				return inline
			}

			if len(rest) == 0 {
				cflintFailf("%s needs a value\n\n%s", name, cflintUsage)
			}

			v := rest[0]
			rest = rest[1:]

			return v
		}

		switch name {
		case "--write":
			fl.write = true
		case "--strict":
			fl.strict = true
		case "-q", "--quiet":
			fl.quiet = true
		case "--staged":
			fl.staged = true
		case "--changed-lines":
			fl.lines = true
		case "--compare":
			fl.compare = true
		case "--out":
			fl.out = value()
		case "--format":
			fl.format = value()
		case "--min-severity":
			fl.minSeverity = value()
		case "--engine":
			fl.engine = strings.ToLower(strings.TrimSpace(value()))
		case "--changed":
			fl.changed = value()
		case "--baseline":
			fl.baseline = value()
		case "--rules":
			for c := range strings.SplitSeq(value(), ",") {
				if c = strings.ToUpper(strings.TrimSpace(c)); c != "" {
					fl.rules = append(fl.rules, c)
				}
			}
		case "--no-suppress":
			fl.noSuppress = true
		default:
			fl.roots = append(fl.roots, positionalOr(arg, cflintUsage, exitCFLintError))
		}
	}

	checkCFLintFlags(&fl)

	return fl
}

// checkCFLintFlags refuses combinations that cannot mean anything.
func checkCFLintFlags(fl *cflintFlags) {
	switch {
	case !slices.Contains(cflintFormats, fl.format):
		cflintFailf("--format %q: want one of %s\n\n%s", fl.format, strings.Join(cflintFormats, ", "), cflintUsage)
	case fl.write && fl.out != "":
		cflintFailf("--write and --out cannot be used together\n\n%s", cflintUsage)
	case fl.write && fl.format != "report":
		cflintFailf("--write writes known-issues reports; use --out for --format %s\n\n%s", fl.format, cflintUsage)
	case fl.staged && fl.changed != "":
		cflintFailf("--staged and --changed cannot be used together\n\n%s", cflintUsage)
	case fl.lines && !fl.staged && fl.changed == "":
		cflintFailf("--changed-lines needs --staged or --changed <ref>\n\n%s", cflintUsage)
	case fl.strict && fl.minSeverity != "":
		cflintFailf("--strict and --min-severity cannot be used together\n\n%s", cflintUsage)
	case (len(fl.rules) > 0 || fl.noSuppress) && (fl.write || fl.compare):
		cflintFailf("--rules and --no-suppress audit a run; they cannot write a known-issues report or --compare\n\n%s", cflintUsage)
	case (len(fl.rules) > 0 || fl.noSuppress) && fl.engine != "" && fl.engine != "native":
		cflintFailf("--rules and --no-suppress run the native engine; drop --engine %s\n\n%s", fl.engine, cflintUsage)
	case len(fl.roots) == 0 && !fl.staged && fl.changed == "":
		fmt.Fprint(os.Stderr, cflintUsage)
		os.Exit(exitCFLintError)
	}

	if fl.baseline != "" {
		if _, err := os.Stat(fl.baseline); err != nil {
			cflintFailf("--baseline %s does not exist; write one with clif lint --out %s <path>\n", fl.baseline, fl.baseline)
		}
	}

	if _, ok := config.NormalizeLintEngine(fl.engine); !ok {
		cflintFailf("--engine %q: want one of cflint, native, hybrid\n\n%s", fl.engine, cflintUsage)
	}

	if fl.minSeverity != "" {
		if _, ok := report.MinSeverityRank(fl.minSeverity); !ok {
			cflintFailf("--min-severity %q is not a lint severity level\n\n%s", fl.minSeverity, cflintUsage)
		}
	}
}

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
func warnLintConfig(cfg *daemon.Config, engine string, o lint.ConfigOverrides, files []string) {
	for _, path := range otherLintConfigs(cfg, files) {
		fmt.Fprintf(os.Stderr, "clif: warning: the linting settings in %s are not used: run clif on that folder alone to lint by them\n", path)
	}

	// linting.includes replaces every .cflintrc's.
	if len(o.Includes) == 0 {
		for _, p := range lint.RCProblems(files, engine) {
			fmt.Fprintf(os.Stderr, "clif: warning: %s\n", p)
		}
	}

	if cfg == nil {
		return
	}

	for _, p := range lint.ConfigProblems(engine, cfg.LintMinSeverity(), o) {
		fmt.Fprintf(os.Stderr, "clif: warning: %s: %s\n", cfg.Path, p)
	}
}

// otherLintConfigs are the config files, other than the one a run goes by, that
// govern some of files and have linting settings. One run lints by one config:
// `clif lint one two` applied one's rules to two's files, and to neither when a
// folder above both was given, without saying so.
func otherLintConfigs(used *daemon.Config, files []string) []string {
	nearest := map[string]string{}

	var governing func(dir string) string

	governing = func(dir string) string {
		path, seen := nearest[dir]
		if seen {
			return path
		}

		if found := config.CandidatesIn(dir); len(found) > 0 {
			path = found[0]
		} else if parent := filepath.Dir(dir); parent != dir {
			path = governing(parent)
		}

		nearest[dir] = path

		return path
	}

	others := map[string]bool{}

	for _, f := range files {
		if path := governing(filepath.Dir(f)); path != "" && (used == nil || !cfpath.SamePath(path, used.Path) && !sameFile(path, used.Path)) {
			others[path] = true
		}
	}

	return slices.DeleteFunc(slices.Sorted(maps.Keys(others)), func(path string) bool {
		cfg, _ := daemon.FindConfig(filepath.Dir(path))

		return cfg == nil || cfg.Path != path || cfg.LintMinSeverity() == "" && lint.ConfigOverridesFromResolved(cfg.Resolved()).Empty()
	})
}

// cmdCFLint runs CFLint and writes the result: a known-issues report (to
// stdout relative to the project's .clif.json, to one file with --out, or to
// the files the editor's clif.exportCFLint writes with --write), or CFLint's
// own text or JSON, or SARIF. It is that command for anything that cannot send
// the server one: a git hook, CI, a shell.
func cmdCFLint(args []string) {
	fl := parseCFLintFlags(args)

	logf := func(format string, args ...any) {
		if !fl.quiet {
			fmt.Fprintf(os.Stderr, format, args...)
		}
	}

	roots := cflintRoots(&fl)

	dir := roots[0]
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	configDir := dir
	scanRoots := roots
	minSeverity := ""
	engineName := ""

	var (
		knownIssues   []config.KnownIssues
		lintOverrides lint.ConfigOverrides
		resolved      *config.Resolved
		configPath    string
	)

	var wsFolders []string

	cfg := findLintConfig(dir)
	if cfg != nil {
		configPath = cfg.Path
		configDir = filepath.Dir(cfg.Path)
		minSeverity = cfg.LintMinSeverity()
		engineName = cfg.LintEngine()
		lintOverrides = lint.ConfigOverridesFromResolved(cfg.Resolved())
		resolved = cfg.Resolved()
		knownIssues = cfg.KnownIssues()
		wsFolders = cfg.WorkspaceFolders()
		scanRoots = report.ScanRoots(roots, configDir, wsFolders)

		logf("Using config: %s\n", cfg.Path)
	} else if fl.write {
		cflintFailf("--write needs a .clif.json to say where the report goes; use --out\n")
	}

	switch {
	case fl.strict:
		minSeverity = ""
	case fl.minSeverity != "":
		minSeverity = fl.minSeverity
	}

	if fl.engine != "" {
		engineName = fl.engine
	}

	// An unknown name stays as written, for NewEngine to refuse by name.
	if n, ok := config.NormalizeLintEngine(engineName); ok {
		engineName = n
	}

	var targets []string
	if fl.format == "report" {
		targets = cflintTargets(&fl, knownIssues, configDir, roots, scanRoots)
	}

	sel := selectCFLintFiles(&fl, dir, roots, scanRoots)

	if err := lint.CheckConfigs(sel.files); err != nil {
		cflintFailf("%v\n", err)
	}

	if fl.compare {
		runLintComparison(&sel, minSeverity, logf)

		return
	}

	audit := len(fl.rules) > 0 || fl.noSuppress
	if audit {
		engineName = "native"

		for _, c := range fl.rules {
			if !lint.DefaultRegistry.Has(c) {
				cflintFailf("--rules %s: no such native rule\n", c)
			}
		}
	}

	if notice := config.LintEngineDeprecation(engineName); notice != "" {
		logf("warning: %s\n", notice)
	}

	warnLintConfig(cfg, engineName, lintOverrides, sel.files)

	runner := buildLintEngine(engineName, minSeverity)
	lint.AttachConfigOverrides(runner, lintOverrides)

	if resolved != nil {
		lint.AttachCFMLEngine(runner, resolved.CFMLEngine)
	}

	if audit {
		lint.AttachAudit(runner, fl.rules, fl.noSuppress)
	}

	lint.AttachResolver(runner, lint.WorkspaceResolver(resolved, cliWorkspaceFolders(vfs.OS{}, cfg, scanRoots), lintIncludeRoots(wsFolders, scanRoots)))
	lint.AttachUnresolvedChecker(runner, lintUnresolved(scanRoots))

	for _, sh := range lint.ShadowedIncludes(sel.files, lintOverrides.Includes, configPath) {
		logf("warning: %s\n", sh)
	}

	logf("Running lint (%s) over %d files...\n", engineName, len(sel.files))

	run, err := lintSelection(runner, &sel)
	if err != nil {
		cflintFailf("%v\n", err)
	}

	if fl.lines {
		added, err := gitAddedLines(sel.repo, fl.staged, fl.changed)
		if err != nil {
			cflintFailf("%v\n", err)
		}

		if dropped := run.KeepLines(added); dropped > 0 {
			logf("%d findings on lines the change does not touch left out\n", dropped)
		}
	}

	if fl.baseline != "" {
		applyCFLintBaseline(fl.baseline, run, logf)
	}

	if fl.format == "report" {
		writeCFLintReports(&fl, run, engineName, targets, confine.Roots(roots...), logf)
	} else {
		root := configDir
		if sel.repo != "" {
			root = sel.repo
		}

		writeCFLintFormat(&fl, run, root, logf)
	}

	finishCFLint(&fl, &sel, run)
}

// finishCFLint exits as a run that wrote what it found should: findings in
// what could be read say nothing for what could not.
func finishCFLint(fl *cflintFlags, sel *cflintSelection, run *report.Run) {
	if sel.unread != nil {
		cflintFailf("not everything was linted: %v\n", sel.unread)
	}

	if code := cflintExitCode(len(run.Issues), fl.regenerating()); code != 0 {
		exit(code)
	}
}

// applyCFLintBaseline drops from run the findings the baseline lists, so only
// new ones are reported and fail the run. The baseline is read before CFLint
// would have reason to, so a missing one is checked in checkCFLintFlags.
func applyCFLintBaseline(path string, run *report.Run, logf func(string, ...any)) {
	abs, err := filepath.Abs(path)
	if err != nil {
		cflintFailf("--baseline %s: %v\n", path, err)
	}

	data, err := vfs.ReadRegular(abs)
	if err != nil {
		cflintFailf("--baseline: %v\n", err)
	}

	matched, stale := run.Subtract(knownissues.Parse(string(data), filepath.Dir(abs)))

	logf("Baseline %s: %d findings already listed, %d new\n", path, matched, len(run.Issues))

	if len(stale) > 0 {
		logf("%d baseline entries are no longer found; regenerate it with clif cflint --out %s to drop them:\n", len(stale), path)

		const shown = 20

		for i := range stale[:min(len(stale), shown)] {
			e := &stale[i]
			logf("  %s:%d: [%s] %s\n", e.Path, e.Line+1, e.Code, e.Message)
		}

		if len(stale) > shown {
			logf("  ...and %d more\n", len(stale)-shown)
		}
	}
}

// cflintRoots makes the paths given absolute and checks each exists. With
// --staged or --changed and no paths, the working directory stands in.
func cflintRoots(fl *cflintFlags) []string {
	given := fl.roots
	if len(given) == 0 {
		given = []string{"."}
	}

	roots := make([]string, 0, len(given))

	for _, r := range given {
		abs, err := filepath.Abs(r)
		if err != nil {
			cflintFailf("%s: %v\n", r, err)
		}

		// A path that does not exist used to lint nothing and exit 0, which a
		// hook or CI job reads as clean.
		if _, err := os.Stat(abs); err != nil {
			cflintFailf("%s does not exist\n", r)
		}

		roots = append(roots, abs)
	}

	return roots
}

// cflintSelection is what a run lints: files from disk, or, for --staged, each
// file's staged content under its path.
type cflintSelection struct {
	files   []string
	sources []report.Source
	// repo is the git repository's root for --staged and --changed, which
	// SARIF paths are written relative to.
	repo string
	// unread is what of the paths given could not be read, a workspacePaths
	// folder that does not exist say: with nothing found in the rest, the run
	// passed.
	unread error
}

func selectCFLintFiles(fl *cflintFlags, dir string, roots, scanRoots []string) cflintSelection {
	if !fl.staged && fl.changed == "" {
		files, unread := cfpath.CollectWithErrors(vfs.OS{}, scanRoots, cfpath.IsCFMLFile)
		// A report written without them would drop the entries for what could
		// not be read.
		if unread != nil && (len(files) == 0 || fl.regenerating()) {
			cflintFailf("cannot be linted: %v\n", unread)
		}

		return cflintSelection{files: files, unread: unread}
	}

	repo, err := gitTopLevel(dir)
	if err != nil {
		cflintFailf("%s: %v\n", dir, err)
	}

	var paths []string
	if fl.staged {
		paths, err = gitStagedFiles(repo)
	} else {
		paths, err = gitChangedFiles(repo, fl.changed)
	}

	if err != nil {
		cflintFailf("%v\n", err)
	}

	sel := cflintSelection{repo: repo}

	// The paths given are compared by their real path, as the files are: on macOS /tmp is /private/tmp, and a path through a
	// symlinked directory held none of git's files. With no paths given, the
	// whole repository is linted, as git diff --cached reports it from any
	// directory in it.
	realRepo := repo
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		realRepo = resolved
	}

	within := []string{realRepo}

	if len(fl.roots) > 0 {
		within = within[:0]

		for _, r := range roots {
			if resolved, err := filepath.EvalSymlinks(r); err == nil {
				r = resolved
			}

			within = append(within, r)
		}
	}

	for _, p := range paths {
		onDisk := realRepo + strings.TrimPrefix(p, repo)
		if !cfpath.IsCFMLFile(p) || !slices.ContainsFunc(within, func(r string) bool { return report.Within(onDisk, r) }) {
			continue
		}

		sel.files = append(sel.files, p)

		if fl.staged {
			content, err := gitStagedContent(repo, p)
			if err != nil {
				cflintFailf("%v\n", err)
			}

			sel.sources = append(sel.sources, report.Source{Path: p, Content: content})
		}
	}

	return sel
}

// lintSelection runs CFLint over a selection: the staged content when there is
// any, the files on disk otherwise.
func runLintComparison(sel *cflintSelection, minSeverity string, logf func(string, ...any)) {
	nativeRunner := lint.NewNativeRunner(lint.DefaultRegistry, minSeverity, version)

	cflintRunner, err := cflint.NewRunner(context.Background(), minSeverity)
	if err != nil {
		cflintFailf("cflint unavailable for --compare: %v\n", err)
	}

	workers := min(max(1, runtime.GOMAXPROCS(0)), 8)
	logf("Comparing native vs cflint (per-file, %d workers) over %d files...\n", workers, len(sel.files))

	t0 := time.Now()

	nativeRun, err := lintSelection(nativeRunner, sel)
	if err != nil {
		cflintFailf("native lint failed: %v\n", err)
	}

	nativeDur := time.Since(t0)

	t1 := time.Now()

	cflintRun, err := lint.RunPerFile(context.Background(), cflintRunner, sel.files, sel.sources, workers)
	if err != nil {
		cflintFailf("cflint failed: %v\n", err)
	}

	cflintDur := time.Since(t1)

	cmp := lint.CompareRuns(nativeRun, cflintRun)

	fmt.Printf("CFLint mode: per-file (%d workers)\n", workers)
	fmt.Print(lint.FormatComparison(&cmp, nativeDur, cflintDur, 10))
}

func buildLintEngine(engineName, minSeverity string) lint.Engine {
	runner, err := lint.NewEngine(context.Background(), engineName, minSeverity, version)
	if err != nil {
		cflintFailf("linter unavailable: %v\n", err)
	}

	return runner
}

func lintSelection(runner lint.Engine, sel *cflintSelection) (*report.Run, error) {
	if sel.sources != nil {
		return runner.LintContent(context.Background(), sel.sources)
	}

	return runner.Lint(context.Background(), sel.files)
}

// writeCFLintReports writes the known-issues report: to stdout, or to the
// files --out or --write name.
func writeCFLintReports(fl *cflintFlags, run *report.Run, engineName string, targets, writeRoots []string, logf func(string, ...any)) {
	if !fl.write && fl.out == "" {
		reports, _ := report.WholeReport(run.Diagnostics(), targets[0], version, engineName)
		for _, r := range reports {
			fmt.Print(r.Content)
		}

		return
	}

	reports, left := report.Reports(run.Diagnostics(), targets, version, engineName)

	for _, r := range reports {
		// Owner-only, as the server writes the same report for .exportCFLint.
		// cflintTargets checked a --write target against the directories
		// linted; the write holds it to them too. --out is the user's own
		// path and goes wherever it names.
		write := func() error { return os.WriteFile(r.Path, []byte(r.Content), 0o600) }
		if fl.write {
			write = func() error { return confine.WriteFile(r.Path, []byte(r.Content), 0o600, writeRoots) }
		}

		if err := write(); err != nil {
			cflintFailf("could not write %s: %v\n", r.Path, err)
		}

		logf("Wrote %s (%d entries)\n", r.Path, r.Entries)
	}

	if left > 0 {
		logf("%d issues under no report's directory left out\n", left)
	}
}

// writeCFLintFormat writes CFLint's text or JSON report, or SARIF, to stdout
// or the --out file.
func writeCFLintFormat(fl *cflintFlags, run *report.Run, root string, logf func(string, ...any)) {
	var b strings.Builder

	var err error

	switch fl.format {
	case "text":
		err = report.WriteText(&b, run)
	case "json":
		err = report.WriteJSON(&b, run)
	case "sarif":
		err = report.WriteSARIF(&b, run, root)
	case "sonar":
		err = report.WriteSonar(&b, run, root)
	}

	if err != nil {
		cflintFailf("writing the %s report: %v\n", fl.format, err)
	}

	if fl.out == "" {
		fmt.Print(b.String())

		return
	}

	if err := os.WriteFile(fl.out, []byte(b.String()), 0o600); err != nil {
		cflintFailf("could not write %s: %v\n", fl.out, err)
	}

	logf("Wrote %s (%d issues)\n", fl.out, len(run.Issues))
}

// cflintTargets is where a run's report goes, settled before CFLint runs so a
// refusal costs nothing. Printing writes one report relative to the config's
// directory, as the default file there would be.
func cflintTargets(fl *cflintFlags, knownIssues []config.KnownIssues, configDir string, asked, scanRoots []string) []string {
	switch {
	case fl.out != "":
		out, err := filepath.Abs(fl.out)
		if err != nil {
			cflintFailf("--out %s: %v\n", fl.out, err)
		}

		for _, r := range scanRoots {
			if !report.Within(r, filepath.Dir(out)) {
				cflintFailf("--out %s: its directory does not hold %s, so those paths could not be written relative to it\n", fl.out, r)
			}
		}

		return []string{out}
	case fl.write:
		targets, err := report.WriteTargets(config.GenerateTargets(knownIssues, config.GenerateLint, configDir), asked)
		if err != nil {
			cflintFailf("--write: %v. Lint that whole directory, or write this run with --out\n", err)
		}

		return targets
	default:
		return []string{filepath.Join(configDir, "stdout")}
	}
}

// lintIncludeRoots returns the directories to scan for `<cfinclude>` edges so
// IMPLICIT_SCOPE sees variables set by templates that include a linted partial,
// even when `clif lint` is invoked on a single file or `--staged`.
func lintIncludeRoots(wsFolders, scanRoots []string) []string {
	if len(wsFolders) > 0 {
		return wsFolders
	}

	seen := make(map[string]bool, len(scanRoots))
	out := make([]string, 0, len(scanRoots))

	for _, r := range scanRoots {
		dir := r
		if info, err := os.Stat(r); err == nil && !info.IsDir() {
			dir = filepath.Dir(r)
		}

		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}

	return out
}
