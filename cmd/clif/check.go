package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/knownissues"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/lint/report"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/unresolved"
	"github.com/cfmleditor/clif/internal/vfs"
)

const checkUsage = `usage: clif check [options] <path> [...]

Run the checks a project's .clif.json names over the paths given, print what
each found and a summary line per check, and fail if any check found more than
it allows. Made for CI. The config is the one above the first path.

Checks (run in the order named):
  lint        lint checks, as clif lint runs them: .cflintrc and inline
              suppressions apply, and linting.minSeverity is the default floor
              (the default check)
  unresolved  calls clif cannot resolve, as clif unresolved reports them
  scan        files the grammar cannot parse, as clif scan reports them
  format      files clif format would change. A grammar or safety refusal
              is listed on stderr and not counted; scan is the check for it.
              File-read and traversal failures are errors in every check.

Configuration ("check" in .clif.json, every key optional):
  "check": {
    "checks": ["lint", "unresolved", "format"],
    "lint": {"minSeverity": "WARNING", "maxFindings": 0, "baseline": "..."},
    "unresolved": {"maxFindings": 0, "baseline": "none"},
    "scan": {"maxFindings": 0},
    "format": {"maxFindings": 0}
  }
  maxFindings  how many findings the check may have and still pass (0)
  baseline     a known-issues file, relative to the config, whose entries are
               not counted. lint and unresolved default to the reports the
               config's knownIssues entries generate for them, as
               clif lint --write and clif unresolved --write keep them;
               "none" counts every finding
  minSeverity  lint only: the least severe lint level counted

Options:
  --checks <list>     comma-separated checks to run, replacing check.checks
  --format <f>        text (default): findings, then a summary line per check
                      json: {"passed": ..., "checks": [...]} with each finding
                      github: GitHub Actions ::error annotations, then the
                      summary
  --min-severity <l>  the lint severity floor, replacing check.lint.minSeverity
  --no-baseline       count every finding, whatever the baselines say
  -q, --quiet         no progress on stderr (the unresolved scan still says
                      which config it read and how much it indexes)

Exit status:
  0  every check passed
  1  a check found more than it allows
  2  a check could not run (linter unavailable, an unparseable .clif.json
     or .cflintrc, a baseline that does not exist, inputs or directories that
     cannot be read), a path that does not exist, or a usage error
`

// clif check's exit statuses, as clif lint's: 1 is the code's findings, 2 a
// run that cannot be trusted, so a broken check never passes for a clean one.
const (
	exitCheckFailed = 1
	exitCheckError  = 2
)

// checkFormats are the --format values.
var checkFormats = []string{"text", "json", "github"}

// checkStatus is one check's outcome.
type checkStatus string

const (
	checkPass  checkStatus = "pass"
	checkFail  checkStatus = "fail"
	checkError checkStatus = "error"
)

// checkFinding is one finding of any check.
type checkFinding struct {
	File     string `json:"file"`
	Rule     string `json:"rule,omitempty"`
	Severity string `json:"severity,omitempty"`
	Message  string `json:"message"`
	Line     int    `json:"line"`             // 1-based
	Column   int    `json:"column,omitempty"` // 1-based, 0 for none
}

// checkResult is what one check found.
type checkResult struct {
	Name     string         `json:"name"`
	Status   checkStatus    `json:"status"`
	Error    string         `json:"error,omitempty"`
	Findings []checkFinding `json:"findings"`
	// Baselined is how many findings a baseline listed and so were not counted.
	Baselined   int `json:"baselined,omitempty"`
	MaxFindings int `json:"maxFindings"`
	Files       int `json:"files"`
	// Skipped is how many files the check could not judge (format's refusals).
	Skipped int `json:"skipped,omitempty"`
}

// checkFlags is what cmdCheck's arguments ask for.
type checkFlags struct {
	checks      []string
	roots       []string
	format      string
	minSeverity string
	noBaseline  bool
	quiet       bool
}

// checkEnv is what every check runs against.
type checkEnv struct {
	cfg       *daemon.Config // nil with no .clif.json
	configDir string
	rules     config.ResolvedCheck
	fl        *checkFlags
	roots     []string // absolute, each existing
	logf      func(string, ...any)
	warned    map[string]bool // what warnf has said
}

// warnf writes to stderr even under --quiet: it is for what the user must act
// on, not progress.
//
// It says a thing once: a run asks for each project's lint engine.
func (env *checkEnv) warnf(format string, args ...any) {
	said := fmt.Sprintf("warning: "+format, args...)
	if env.warned[said] {
		return
	}

	if env.warned == nil {
		env.warned = map[string]bool{}
	}

	env.warned[said] = true

	fmt.Fprint(os.Stderr, said)
}

func checkFailf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	os.Exit(exitCheckError)
}

func parseCheckFlags(args []string) checkFlags {
	fl := checkFlags{format: "text"}
	rest := args

	for len(rest) > 0 {
		arg := rest[0]
		rest = rest[1:]
		name, inline, hasInline := strings.Cut(arg, "=")

		value := func() string {
			if hasInline {
				return inline
			}

			if len(rest) == 0 {
				checkFailf("%s needs a value\n\n%s", name, checkUsage)
			}

			v := rest[0]
			rest = rest[1:]

			return v
		}

		switch name {
		case "--checks":
			fl.checks = config.NormalizeChecks(strings.Split(value(), ","))
		case "--format":
			fl.format = value()
		case "--min-severity":
			fl.minSeverity = value()
		case "--no-baseline":
			fl.noBaseline = true
		case "-q", "--quiet":
			fl.quiet = true
		default:
			fl.roots = append(fl.roots, positionalOr(arg, checkUsage, exitCheckError))
		}
	}

	switch {
	case len(fl.roots) == 0:
		fmt.Fprint(os.Stderr, checkUsage)
		os.Exit(exitCheckError)
	case !slices.Contains(checkFormats, fl.format):
		checkFailf("--format %q: want one of %s\n\n%s", fl.format, strings.Join(checkFormats, ", "), checkUsage)
	case fl.checks != nil && len(fl.checks) == 0:
		checkFailf("--checks names no checks; want some of %s\n", strings.Join(config.KnownChecks(), ", "))
	}

	if fl.minSeverity != "" {
		if _, ok := report.MinSeverityRank(fl.minSeverity); !ok {
			checkFailf("--min-severity %q is not a lint level\n\n%s", fl.minSeverity, checkUsage)
		}
	}

	return fl
}

// cmdCheck runs the selected checks and exits with the worst outcome.
func cmdCheck(args []string) {
	fl := parseCheckFlags(args)
	env := newCheckEnv(&fl)

	checks := env.rules.Checks
	if fl.checks != nil {
		checks = fl.checks
	}

	if unknown := config.UnknownChecks(checks); len(unknown) > 0 {
		checkFailf("no check named %s (known: %s)\n", strings.Join(unknown, ", "), strings.Join(config.KnownChecks(), ", "))
	}

	// A run that checks nothing would pass whatever the code holds.
	if len(checks) == 0 {
		checkFailf("\"check.checks\" is empty, so there is nothing to check: name one of %s, or leave it out\n", strings.Join(config.KnownChecks(), ", "))
	}

	results := make([]checkResult, 0, len(checks))
	for _, name := range checks {
		results = append(results, env.run(name))
	}

	// A mistyped folder would pass every check.
	if !slices.ContainsFunc(results, func(r checkResult) bool { return r.Files > 0 || r.Status == checkError }) {
		env.warnf(noCFMLFound, strings.Join(fl.roots, ", "))
	}

	if err := writeCheckResults(os.Stdout, results, fl.format); err != nil {
		checkFailf("writing the results: %v\n", err)
	}

	if code := checkExitCode(results); code != 0 {
		exit(code)
	}
}

// checkExitCode is the status a run exits with: a check that could not run
// outranks one that failed, since its findings are unknown.
func checkExitCode(results []checkResult) int {
	code := 0

	for i := range results {
		switch results[i].Status {
		case checkError:
			return exitCheckError
		case checkFail:
			code = exitCheckFailed
		case checkPass:
		}
	}

	return code
}

func newCheckEnv(fl *checkFlags) *checkEnv {
	env := &checkEnv{fl: fl, logf: func(format string, args ...any) {
		if !fl.quiet {
			fmt.Fprintf(os.Stderr, format, args...)
		}
	}}

	for _, r := range fl.roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			checkFailf("%s: %v\n", r, err)
		}

		if _, err := os.Stat(abs); err != nil {
			checkFailf("%s does not exist\n", r)
		}

		env.roots = append(env.roots, abs)
	}

	dir := env.roots[0]
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	env.configDir = dir
	env.rules = config.ResolveCheck(nil, dir)

	cfg, err := daemon.FindConfig(dir)
	if err != nil {
		if _, ok := errors.AsType[*daemon.InvalidConfigError](err); !ok {
			checkFailf("reading config for %s: %v\n", dir, err)
		}

		checkFailf("the config says which checks run and what they allow: fix it and run again\n")
	}

	if cfg != nil {
		env.cfg = cfg
		env.configDir = filepath.Dir(cfg.Path)
		env.rules = cfg.ResolvedCheck()
		env.logf("Using config: %s\n", cfg.Path)
	}

	return env
}

// run runs one check and judges it against its threshold.
func (env *checkEnv) run(name string) checkResult {
	rule := env.rules.Rule(name)
	res := checkResult{Name: name, MaxFindings: rule.MaxFindings}

	var err error

	switch name {
	case config.CheckLint, config.CheckCFLint:
		err = env.runCFLint(&res, &rule)
	case config.CheckUnresolved:
		err = env.runUnresolved(&res, &rule)
	case config.CheckScan:
		err = env.runScan(&res)
	case config.CheckFormat:
		err = env.runFormat(&res)
	}

	switch {
	case err != nil:
		res.Status = checkError
		res.Error = err.Error()
	case len(res.Findings) > rule.MaxFindings:
		res.Status = checkFail
	default:
		res.Status = checkPass
	}

	if res.Findings == nil {
		res.Findings = []checkFinding{}
	}

	return res
}

// files is every CFML file under the paths given.
func (env *checkEnv) files() ([]string, error) {
	return cfpath.CollectWithErrors(vfs.OS{}, env.roots, cfpath.IsCFMLFile)
}

func (env *checkEnv) runScan(res *checkResult) error {
	files, walkErr := env.files()
	res.Files = len(files)

	env.logf("scan: parsing %d files...\n", len(files))

	var readErrors []error

	for _, f := range files {
		content, err := vfs.ReadRegular(f)
		if err != nil {
			env.logf("  skip %s: %v\n", f, err)

			res.Skipped++

			readErrors = append(readErrors, err)

			continue
		}

		errs := parseErrors(f, content)
		for i := range errs {
			e := &errs[i]
			res.Findings = append(res.Findings, checkFinding{
				File:    e.file,
				Line:    e.line,
				Column:  e.col,
				Rule:    e.lang,
				Message: e.message,
			})
		}
	}

	return errors.Join(walkErr, errors.Join(readErrors...))
}

func (env *checkEnv) runFormat(res *checkResult) error {
	files, walkErr := env.files()
	res.Files = len(files)
	optionsFor := formatOptionsFor("", false)

	env.logf("format: checking %d files...\n", len(files))

	var readErrors []error

	for _, f := range files {
		opts, err := optionsFor(f)
		if err != nil {
			readErrors = append(readErrors, fmt.Errorf("%s: %w", f, err))

			continue
		}

		content, out, err := formatFile(f, &opts)
		if err != nil {
			env.logf("  format refused %s: %v\n", f, err)

			res.Skipped++

			if _, ok := errors.AsType[*os.PathError](err); ok {
				readErrors = append(readErrors, err)
			}

			continue
		}

		if !bytes.Equal(content, out) {
			res.Findings = append(res.Findings, checkFinding{
				File:    f,
				Line:    firstDifferentLine(content, out),
				Message: "would be reformatted; run clif format -w",
			})
		}
	}

	return errors.Join(walkErr, errors.Join(readErrors...))
}

// firstDifferentLine is the 1-based line where a and b first differ, a bare
// carriage return ending a line as an editor counts it.
func firstDifferentLine(a, b []byte) int {
	a, b = lex.NormalizeLineBreaksBytes(a), lex.NormalizeLineBreaksBytes(b)
	n := min(len(a), len(b))
	line := 1

	for i := range n {
		if a[i] != b[i] {
			return line
		}

		if a[i] == '\n' {
			line++
		}
	}

	return line
}

// lintEngineFor picks the engine check lints with. A config that names one
// gets it. One that names none gets the default (native), unless its baseline
// was written by another engine: entries match by exact message, and native
// and CFLint word some findings differently, so comparing a CFLint baseline
// with native findings would report unchanged code as new. Check then lints
// with the baseline's engine and says how to move the baseline to native.
func (env *checkEnv) lintEngineFor(rule *config.ResolvedCheckRule, configured string) string {
	if strings.TrimSpace(configured) != "" {
		if be := env.baselineLintEngine(rule); be != "" {
			if n, ok := config.NormalizeLintEngine(configured); ok && n != be {
				env.warnf("lint: the baseline was written by the %s engine but linting.engine is %s; "+
					"findings worded differently will show as new until it is regenerated (%s)\n",
					be, n, report.RegenerateHint)
			}
		}

		if notice := config.LintEngineDeprecation(configured); notice != "" {
			env.warnf("lint: %s\n", notice)
		}

		return configured
	}

	be := env.baselineLintEngine(rule)
	if be == "" || be == config.LintEngineNative {
		return config.LintEngineNative
	}

	env.warnf("lint: the baseline was written by the %s engine, so check lints with %s to match it; "+
		"that engine is deprecated, so regenerate the baseline (%s) to move to the native default\n", be, be, report.RegenerateHint)

	return be
}

func (env *checkEnv) runCFLint(res *checkResult, rule *config.ResolvedCheckRule) error {
	scanRoots := env.roots
	if env.cfg != nil {
		scanRoots = report.ScanRoots(env.roots, env.configDir, env.cfg.WorkspaceFolders())
	}

	// The floor for every project in the run; without one, each has its own.
	floor := env.fl.minSeverity
	if floor == "" && rule.MinSeverity != "" {
		if _, ok := report.MinSeverityRank(rule.MinSeverity); !ok {
			return fmt.Errorf("check.lint.minSeverity %q is not a lint level", rule.MinSeverity)
		}

		floor = rule.MinSeverity
	}

	files, walkErr := cfpath.CollectWithErrors(vfs.OS{}, scanRoots, cfpath.IsCFMLFile)
	res.Files = len(files)

	if walkErr != nil && len(files) == 0 {
		return walkErr
	}

	baseline, err := env.baseline(rule, config.GenerateLint)
	if err != nil {
		return err
	}

	if err := lint.CheckConfigs(files); err != nil {
		return err
	}

	projects, err := lintProjects(env.cfg, scanRoots, files)
	if err != nil {
		return err
	}

	lr := lintRun{
		engine:      func(configured string) string { return env.lintEngineFor(rule, configured) },
		minSeverity: func(configured string) string { return cmp.Or(floor, configured) },
		unresolved:  lintUnresolved(scanRoots),
		logf:        env.logf,
	}

	env.logf("lint: linting %d files...\n", len(files))

	run, err := lr.lint(projects, nil)

	if unread, ok := errors.AsType[*report.UnreadError](err); ok {
		res.Skipped += len(unread.Errs)
		walkErr = errors.Join(walkErr, unread)
		err = nil
	}

	if err != nil {
		return errors.Join(walkErr, err)
	}

	if baseline != nil {
		res.Baselined, _ = run.Subtract(baseline)
	}

	for i := range run.Issues {
		is := &run.Issues[i]
		loc := firstLocation(&is.Issue)

		res.Findings = append(res.Findings, checkFinding{
			File:     loc.File,
			Line:     max(loc.Line, 1),
			Column:   max(loc.Column, 0),
			Rule:     is.ID,
			Severity: is.Severity,
			Message:  loc.Message,
		})
	}

	return walkErr
}

// firstLocation is where a CFLint issue is reported.
func firstLocation(issue *report.Issue) report.Location {
	if len(issue.Locations) == 0 {
		return report.Location{Message: issue.Message}
	}

	return issue.Locations[0]
}

func (env *checkEnv) runUnresolved(res *checkResult, rule *config.ResolvedCheckRule) error {
	baseline, err := env.baseline(rule, config.GenerateUnresolved)
	if err != nil {
		return err
	}

	rep, _, _ := scanUnresolved(env.roots, &unresolvedFlags{quiet: env.fl.quiet})
	res.Files = rep.Scanned
	res.Skipped = rep.Skipped

	calls := rep.Calls
	if baseline != nil {
		calls, res.Baselined = subtractUnresolved(calls, baseline)
	}

	for i := range calls {
		c := &calls[i]

		res.Findings = append(res.Findings, checkFinding{
			File:    c.File,
			Line:    int(c.Line) + 1,
			Message: unresolvedEntryText(c.CallText(), c.Explanation()),
		})
	}

	return rep.Err
}

// unresolvedEntryText is the message a known-issues report holds for a call,
// as unresolved.WriteKnownIssues writes it.
func unresolvedEntryText(call, reason string) string {
	return call + " (" + reason + ")"
}

// baseline reads the known-issues entries a check's findings are matched
// against: the rule's file, or the reports the config generates for kind
// that exist. It returns nil for no baseline.
func (env *checkEnv) baseline(rule *config.ResolvedCheckRule, kind string) ([]knownissues.Entry, error) {
	paths, explicit := env.baselinePaths(rule, kind)
	if paths == nil {
		return nil, nil
	}

	var out []knownissues.Entry

	for _, t := range paths {
		entries, err := readBaseline(t)
		if err != nil {
			return nil, fmt.Errorf("baseline: %w", err)
		}

		if explicit {
			return entries, nil
		}

		env.logf("%s: baseline %s (%d entries)\n", kind, t, len(entries))

		out = append(out, entries...)
	}

	return out, nil
}

// baselinePaths names the files baseline reads: the rule's own baseline
// (explicit), or each generated report of kind that exists. Nil means no
// baseline applies.
func (env *checkEnv) baselinePaths(rule *config.ResolvedCheckRule, kind string) (paths []string, explicit bool) {
	if env.fl.noBaseline || rule.Baseline == config.BaselineNone {
		return nil, false
	}

	if rule.Baseline != "" {
		return []string{rule.Baseline}, true
	}

	if env.cfg == nil {
		return nil, false
	}

	for _, t := range config.GenerateTargets(env.cfg.KnownIssues(), kind, env.configDir) {
		if _, err := os.Stat(t); err == nil {
			paths = append(paths, t)
		}
	}

	if paths == nil {
		return nil, false
	}

	return paths, false
}

// baselineLintEngine is the engine the lint baseline files were written by,
// when they agree on one ("" otherwise, or when none records it).
func (env *checkEnv) baselineLintEngine(rule *config.ResolvedCheckRule) string {
	paths, _ := env.baselinePaths(rule, config.GenerateLint)
	engine := ""

	for _, p := range paths {
		text, err := (vfs.OS{}).ReadFileString(p)
		if err != nil {
			return ""
		}

		e := report.EngineOf(text)
		if e == "" || (engine != "" && e != engine) {
			return ""
		}

		engine = e
	}

	return engine
}

func readBaseline(path string) ([]knownissues.Entry, error) {
	text, err := (vfs.OS{}).ReadFileString(path)
	if err != nil {
		return nil, err
	}

	// Never nil, so a baseline that exists and lists nothing is still one.
	return append([]knownissues.Entry{}, knownissues.Parse(text, filepath.Dir(path))...), nil
}

// subtractUnresolved drops the calls the baseline lists, returning the rest
// and how many it dropped. They are matched as lint findings are
// (report.Listed): by file and text, not line, the nearest line first.
func subtractUnresolved(calls []unresolved.Call, baseline []knownissues.Entry) ([]unresolved.Call, int) {
	entries := slices.Clone(baseline)
	for i := range entries {
		// Text that starts "[x]" is a call's own, not a rule.
		if e := &entries[i]; e.Code != "" {
			e.Message, e.Code = "["+e.Code+"] "+e.Message, ""
		}
	}

	found := make([]report.RunIssue, len(calls))
	for i := range calls {
		c := &calls[i]
		found[i].Locations = []report.Location{{File: c.File, Line: int(c.Line) + 1, Message: unresolvedEntryText(c.CallText(), c.Reason)}}
	}

	known, matched, _ := report.Listed(found, entries)

	kept := make([]unresolved.Call, 0, len(calls)-matched)

	for i := range calls {
		if !known[i] {
			kept = append(kept, calls[i])
		}
	}

	return kept, matched
}

// writeCheckResults writes the results in the format asked for.
func writeCheckResults(w io.Writer, results []checkResult, format string) error {
	if format == "json" {
		passed := checkExitCode(results) == 0

		return writeJSON(w, struct {
			Checks []checkResult `json:"checks"`
			Passed bool          `json:"passed"`
		}{results, passed})
	}

	for i := range results {
		r := &results[i]

		for j := range r.Findings {
			f := &r.Findings[j]

			if format == "github" {
				_, _ = fmt.Fprintln(w, githubAnnotation(r.Name, f))
			} else {
				_, _ = fmt.Fprintln(w, findingLine(r.Name, f))
			}
		}
	}

	if len(results) > 0 {
		_, _ = fmt.Fprintln(w)
	}

	for i := range results {
		_, _ = fmt.Fprintln(w, summaryLine(&results[i]))
	}

	if checkExitCode(results) == 0 {
		_, _ = fmt.Fprintln(w, "check passed")
	} else {
		_, _ = fmt.Fprintln(w, "check failed")
	}

	return nil
}

// findingLine is path:line[:col]: [check rule] message, the shape a
// known-issues report and an editor's problem matcher read.
func findingLine(check string, f *checkFinding) string {
	pos := strconv.Itoa(f.Line)
	if f.Column > 0 {
		pos += ":" + strconv.Itoa(f.Column)
	}

	tag := strings.TrimSpace(check + " " + f.Rule)

	return fmt.Sprintf("%s:%s: [%s] %s", displayPath(f.File), pos, tag, strings.Join(strings.Fields(f.Message), " "))
}

// githubAnnotation is an ::error workflow command for f.
func githubAnnotation(check string, f *checkFinding) string {
	props := "file=" + githubEscape(displayPath(f.File), true) + ",line=" + strconv.Itoa(f.Line)
	if f.Column > 0 {
		props += ",col=" + strconv.Itoa(f.Column)
	}

	title := strings.TrimSpace("clif " + check + " " + f.Rule)

	return "::error " + props + ",title=" + githubEscape(title, true) + "::" + githubEscape(f.Message, false)
}

// githubEscape escapes s for a workflow command's message, or, with prop, for
// one of its properties.
func githubEscape(s string, prop bool) string {
	s = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
	if prop {
		s = strings.NewReplacer(":", "%3A", ",", "%2C").Replace(s)
	}

	return s
}

func summaryLine(r *checkResult) string {
	switch r.Status {
	case checkError:
		return fmt.Sprintf("%-10s  ERROR  %s", r.Name, r.Error)
	case checkFail, checkPass:
	}

	status := "pass "
	if r.Status == checkFail {
		status = "FAIL "
	}

	s := fmt.Sprintf("%-10s  %s  %d findings in %d files", r.Name, status, len(r.Findings), r.Files)
	if r.MaxFindings > 0 {
		s += fmt.Sprintf(", %d allowed", r.MaxFindings)
	}

	if r.Baselined > 0 {
		s += fmt.Sprintf(", %d more in the baseline", r.Baselined)
	}

	if r.Skipped > 0 {
		s += fmt.Sprintf(", %d files skipped", r.Skipped)
	}

	return s
}

// displayPath is p relative to the working directory when it is beneath it,
// with forward slashes, so CI annotations name files as the repository does.
func displayPath(p string) string {
	wd, err := os.Getwd()
	if err != nil || !filepath.IsAbs(p) {
		return filepath.ToSlash(p)
	}

	if rel, ok := relativeBeneath(wd, p); ok {
		return rel
	}

	// The working directory may be reported through a symlink the path was
	// not, as macOS's /var is /private/var.
	rwd, err1 := filepath.EvalSymlinks(wd)
	rp, err2 := filepath.EvalSymlinks(p)

	if err1 == nil && err2 == nil {
		if rel, ok := relativeBeneath(rwd, rp); ok {
			return rel
		}
	}

	return filepath.ToSlash(p)
}

func relativeBeneath(dir, p string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return filepath.ToSlash(rel), true
}
