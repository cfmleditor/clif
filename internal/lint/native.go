package lint

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// NativeRunner executes native pure-Go lint rules from a Registry, honoring
// per-directory .cflintrc configs, inline suppressions, and minSeverity.
type NativeRunner struct {
	registry        *Registry
	minSeverity     string
	minRank         int
	version         string
	resolver        func() *resolve.Resolver
	configOverrides ConfigOverrides
	// cfmlEngine is .clif.json's cfmlEngine, normalized; see SetCFMLEngine.
	cfmlEngine string
	// auditRules, when set, are the only rules run, whatever the .cflintrc
	// and linting.* rule lists say (experimental rules included); see
	// SetAudit.
	auditRules map[string]bool
	// noSuppress ignores @CFLintIgnore and `// cflint ignore:` comments.
	noSuppress bool
	// unresolved is the rule UNRESOLVED's check; see SetUnresolvedChecker.
	unresolved UnresolvedChecker
}

// SetUnresolvedChecker gives the rule UNRESOLVED its check: a function that
// resolves one file's calls against the workspace. Without one the rule
// reports nothing.
func (n *NativeRunner) SetUnresolvedChecker(c UnresolvedChecker) {
	n.unresolved = c
}

// SetAudit makes the runner an audit: when codes names rules, only those run,
// on every file the run is given whatever its .cflintrc and linting.* rule
// lists enable (experimental rules included); with noSuppress the code's
// suppression comments are ignored. With no codes the rule lists apply as
// usual. `clif lint --rules X
// --no-suppress` is how a project checks a rule everywhere, findings someone
// once silenced included, without editing any config.
func (n *NativeRunner) SetAudit(codes []string, noSuppress bool) {
	n.noSuppress = noSuppress
	n.auditRules = nil

	if len(codes) == 0 {
		return
	}

	n.auditRules = make(map[string]bool, len(codes))
	for _, c := range codes {
		if c = strings.ToUpper(strings.TrimSpace(c)); c != "" {
			n.auditRules[c] = true
		}
	}
}

// SetResolver attaches an optional workspace Resolver so cross-file workspace
// lint rules (INVALID_EXTENDS_TARGET, INVALID_IMPLEMENTS_TARGET,
// MISSING_INTERFACE_METHOD) can resolve component and interface targets.
func (n *NativeRunner) SetResolver(r *resolve.Resolver) {
	if r == nil {
		return
	}

	n.resolver = func() *resolve.Resolver { return r }
}

// SetResolverSource is SetResolver for a caller whose resolver is replaced as
// it runs: source is asked as each lint starts.
func (n *NativeRunner) SetResolverSource(source func() *resolve.Resolver) {
	n.resolver = source
}

// SetRuleOverrides configures per-rule overrides (from .clif.json linting.rules)
// layered on top of each directory's .cflintrc.
func (n *NativeRunner) SetRuleOverrides(overrides map[string]string) {
	n.configOverrides.Rules = overrides
}

// SetCFMLEngine records the CFML engine the project runs on (.clif.json's
// cfmlEngine, in any case; "" or an unknown value leaves it unset), for the
// rules about one engine's behaviour.
func (n *NativeRunner) SetCFMLEngine(engine string) {
	if name, ok := config.NormalizeCFMLEngine(engine); ok {
		n.cfmlEngine = name
	}
}

// SetConfigOverrides configures .clif.json linting.* overrides (includes, rules,
// parameters, excludeFiles) layered on top of (or replacing) .cflintrc.
func (n *NativeRunner) SetConfigOverrides(overrides ConfigOverrides) {
	n.configOverrides = overrides
}

// NewNativeRunner constructs a NativeRunner using reg (or DefaultRegistry when
// nil) and filtering findings below minSeverity.
func NewNativeRunner(reg *Registry, minSeverity, version string) *NativeRunner {
	if reg == nil {
		reg = DefaultRegistry
	}

	// Rank 0 is FATAL, not "no floor".
	minRank := report.NoSeverityFloor

	if minSeverity != "" {
		if r, ok := report.MinSeverityRank(minSeverity); ok {
			minRank = r
		}
	}

	if version == "" {
		version = "clif-native"
	}

	return &NativeRunner{
		registry:    reg,
		minSeverity: minSeverity,
		minRank:     minRank,
		version:     version,
	}
}

// Registry returns the underlying rule registry.
func (n *NativeRunner) Registry() *Registry {
	return n.registry
}

// Lint runs native rules over files read from disk. Each is read by the worker
// that lints it, and let go with it: read all first, a workspace's whole source
// was held until the last file was done. One that cannot be read (a link to
// nothing, a file gone since it was listed) does not stop the rest: they are
// returned with a report.UnreadError.
func (n *NativeRunner) Lint(ctx context.Context, files []string) (*report.Run, error) {
	return n.lintAll(ctx, len(files), true,
		func(i int) string { return files[i] },
		func(i int) ([]byte, error) { return vfs.ReadRegular(files[i]) })
}

// isLintableExt reports whether filePath has a CFML template/component
// extension (.cfm or .cfc). Non-CFML files such as .cfs (search index files)
// are skipped, matching CFLint.
func isLintableExt(filePath string) bool {
	ext := strings.ToLower(filepath.Ext(filePath))

	return ext == ".cfm" || ext == ".cfc"
}

// notSource reports whether content is a binary file, whatever it is called:
// MasaCMS keeps a zip archive as theme.zip.cfm, which gave 33,304 findings. A
// NUL alone does not make it one here, as it does for the other commands:
// INVALID_SOURCE_CHARACTER is there to report one in source. At least a quarter
// of a binary's first bytes are control characters or not UTF-8 (55% and up in
// the archives, images and encrypted templates measured), where source in
// UTF-8 has next to none.
func notSource(content []byte) bool {
	if !cfpath.IsBinary(content) {
		return false
	}

	head := content[:min(len(content), 8000)]
	odd := 0

	for i := 0; i < len(head); {
		c, size := utf8.DecodeRune(head[i:])
		if c == utf8.RuneError && size == 1 || c < ' ' && !strings.ContainsRune("\t\n\f\r", c) {
			odd++
		}

		i += size
	}

	return odd >= (len(head)+3)/4
}

// LintContent runs native rules over in-memory sources in parallel across
// available CPU cores, returning deterministically sorted findings.
func (n *NativeRunner) LintContent(ctx context.Context, sources []report.Source) (*report.Run, error) {
	return n.lintAll(ctx, len(sources), false,
		func(i int) string { return sources[i].Path },
		func(i int) ([]byte, error) { return sources[i].Content, nil })
}

// lintAll lints count files, asking read for one's content only where it is to
// be linted. ownedBytes is true when read returns freshly allocated slices
// nobody else retains (e.g. vfs.ReadRegular), allowing zero-copy string views.
func (n *NativeRunner) lintAll(ctx context.Context, count int, ownedBytes bool, path func(int) string, read func(int) ([]byte, error)) (*report.Run, error) {
	run := &report.Run{Version: n.version}
	if count == 0 {
		return run, nil
	}

	rcCache := &rcDirCache{
		byDir:     make(map[string]*RCConfig),
		overrides: n.configOverrides,
	}
	csrfCache := &sync.Map{}
	rules := n.registry.Rules()

	// One resolver for the whole run, the current one: an editor's session
	// replaces its resolver when the configuration or an Application.cfc
	// changes.
	var res *resolve.Resolver
	if n.resolver != nil {
		res = n.resolver()
	}

	workers := min(max(runtime.GOMAXPROCS(0), 1), count)
	jobs := make(chan int, count)

	for i := range count {
		jobs <- i
	}

	close(jobs)

	var (
		mu           sync.Mutex
		wg           sync.WaitGroup
		firstErr     error
		pendingFiles []*pendingLintFile
		unread       = map[int]error{}
	)

	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()

		if firstErr == nil {
			firstErr = err
		}
	}

	for range workers {
		wg.Go(func() {
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					fail(err)

					return
				}

				file := path(idx)
				if !isLintableExt(file) {
					continue
				}

				var (
					rc  *RCConfig
					err error
				)

				if r := recovering("lint configuration panic", file, func() { rc, err = rcCache.forFile(file) }); r != nil {
					err = fmt.Errorf("reading the lint configuration for %s: internal error: %v", file, r)
				}

				if err != nil {
					fail(err)

					return
				}

				if rc.FileExcluded(file) {
					continue
				}

				raw, err := read(idx)
				if err != nil {
					mu.Lock()

					unread[idx] = err
					mu.Unlock()

					continue
				}

				if notSource(raw) {
					continue
				}

				issues, pf, lines := n.lintFile(file, raw, ownedBytes, rc, rules, res, csrfCache)

				mu.Lock()
				run.TotalFiles++
				run.TotalLines += lines
				run.Issues = append(run.Issues, issues...)

				if pf != nil {
					pendingFiles = append(pendingFiles, pf)
				}
				mu.Unlock()
			}
		})
	}

	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	for _, pf := range pendingFiles {
		var settled []report.RunIssue

		if p := recovering("lint panic", pf.filePath, func() { settled = n.settlePendingFile(pf) }); p != nil {
			settled = []report.RunIssue{pluginError(pf.filePath, "rule "+UnresolvedCode, p)}
		}

		run.Issues = append(run.Issues, settled...)
	}

	sortRunIssues(run.Issues)

	if len(unread) > 0 {
		errs := make([]error, 0, len(unread))
		for _, idx := range slices.Sorted(maps.Keys(unread)) {
			errs = append(errs, unread[idx])
		}

		return run, &report.UnreadError{Errs: errs}
	}

	return run, nil
}

// Scan lints a single file from disk and returns LSP diagnostics.
func (n *NativeRunner) Scan(ctx context.Context, filePath string) ([]protocol.Diagnostic, error) {
	run, err := n.Lint(ctx, []string{filePath})
	if err != nil {
		return nil, err
	}

	return runToDiagnostics(run), nil
}

// ScanContent lints an in-memory buffer for filePath and returns LSP
// diagnostics without reading from disk, enabling instant live diagnostics on
// unsaved editor buffers.
func (n *NativeRunner) ScanContent(ctx context.Context, filePath string, content []byte) ([]protocol.Diagnostic, error) {
	run, err := n.LintContent(ctx, []report.Source{{Path: filePath, Content: content}})
	if err != nil {
		return nil, err
	}

	return runToDiagnostics(run), nil
}

func runToDiagnostics(run *report.Run) []protocol.Diagnostic {
	diags := make([]protocol.Diagnostic, 0, len(run.Issues))

	for i := range run.Issues {
		iss := &run.Issues[i].Issue
		if len(iss.Locations) == 0 {
			continue
		}

		loc := iss.Locations[0]
		line := max(loc.Line-1, 0)
		col := max(loc.Column-1, 0)
		msg := loc.Message

		if msg == "" {
			msg = iss.Message
		}

		diags = append(diags, protocol.Diagnostic{
			Range: protocol.Range{
				Start: protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col)},
				End:   protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col)},
			},
			Severity: mapLintSeverity(iss.Severity),
			Code:     protocol.String(iss.ID),
			Source:   protocol.NewOptional("lint"),
			Message:  protocol.String(msg),
		})
	}

	return diags
}

// ScanFiles lints multiple files from disk and returns LSP diagnostics keyed by
// file path.
func (n *NativeRunner) ScanFiles(ctx context.Context, files []string) (map[string][]protocol.Diagnostic, error) {
	run, err := n.Lint(ctx, files)
	if err != nil {
		return nil, err
	}

	return run.Diagnostics(), nil
}

// pendingLintFile holds a file's deferred UNRESOLVED findings (whose fate
// depends on workspace-wide declaration counts once every file has been
// scanned) plus the lightweight suppression state needed to run PostPass rules
// after they settle.
type pendingLintFile struct {
	filePath      string
	rc            *RCConfig
	suppressions  *LineSuppressions
	ranRules      map[string]bool
	unresolvedSev string
	pending       []UnresolvedFinding
	postPass      []Rule
}

// lintFile is lintOne and the file's line count. What a rule raises is
// recovered rule by rule; this recovers what the file's reading does around
// them.
func (n *NativeRunner) lintFile(file string, raw []byte, ownedBytes bool, rc *RCConfig, rules []Rule, res *resolve.Resolver, csrfCache *sync.Map) (issues []report.RunIssue, pf *pendingLintFile, lines int) {
	p := recovering("lint panic", file, func() {
		content := normalizeLineBreaks(raw)
		owned := ownedBytes || (len(content) > 0 && (len(raw) == 0 || &content[0] != &raw[0]))
		issues, pf = n.lintOne(file, content, owned, rc, rules, res, csrfCache)
		lines = countLines(content)
	})
	if p != nil {
		return []report.RunIssue{pluginError(file, "lint", p)}, nil, 0
	}

	return issues, pf, lines
}

func (n *NativeRunner) lintOne(filePath string, content []byte, owned bool, rc *RCConfig, rules []Rule, res *resolve.Resolver, csrfCache *sync.Map) ([]report.RunIssue, *pendingLintFile) {
	fc := &FileContext{
		Path:            filePath,
		Content:         content,
		RC:              rc,
		Resolver:        res,
		CFMLEngine:      n.cfmlEngine,
		Unresolved:      n.unresolved,
		deferPending:    true,
		csrfGlobalCache: csrfCache,
	}
	if owned && len(content) > 0 {
		fc.text = unsafe.String(&content[0], len(content)) //nolint:gosec // audited: content is owned by lintOne and never mutated
	}

	defer fc.Close()

	suppressions := ParseFileSuppressions(filePath, fc.Text())
	fc.suppressions = suppressions
	fc.noSuppress = n.noSuppress
	fc.ranRules = make(map[string]bool, len(rules))

	var (
		out           []report.RunIssue
		postPass      []Rule
		unresolvedSev string
	)

	runRule := func(rule Rule) {
		sev, ok := n.ruleSeverityIfEnabled(rule, rc)
		if !ok {
			return
		}

		if !rule.PostPass {
			fc.ranRules[rule.Code] = true
		}

		if rule.Code == UnresolvedCode {
			unresolvedSev = sev
		}

		var issues []report.Issue

		if p := recovering("lint rule panic: "+rule.Code, filePath, func() { issues = rule.Check(fc) }); p != nil {
			// It did not run, so a suppression of it is not an unused one.
			delete(fc.ranRules, rule.Code)

			out = append(out, pluginError(filePath, "rule "+rule.Code, p))

			return
		}

		for i := range issues {
			out = append(out, n.collectIssue(filePath, rc, suppressions, rule.Code, sev, &issues[i])...)
		}
	}

	for _, rule := range rules {
		if rule.PostPass {
			postPass = append(postPass, rule)

			continue
		}

		runRule(rule)
	}

	if len(fc.pendingUnresolved) > 0 {
		return out, &pendingLintFile{
			filePath:      filePath,
			rc:            rc,
			suppressions:  suppressions,
			ranRules:      fc.ranRules,
			unresolvedSev: unresolvedSev,
			pending:       fc.pendingUnresolved,
			postPass:      postPass,
		}
	}

	for _, rule := range postPass {
		runRule(rule)
	}

	return out, nil
}

func (n *NativeRunner) settlePendingFile(pf *pendingLintFile) []report.RunIssue {
	var out []report.RunIssue

	for i := range pf.pending {
		f := &pf.pending[i]
		if !f.Pending() {
			continue
		}

		iss := unresolvedFindingIssue(pf.filePath, *f)
		out = append(out, n.collectIssue(pf.filePath, pf.rc, pf.suppressions, UnresolvedCode, pf.unresolvedSev, &iss)...)
	}

	if len(pf.postPass) == 0 {
		return out
	}

	fc := &FileContext{
		Path:         pf.filePath,
		RC:           pf.rc,
		suppressions: pf.suppressions,
		ranRules:     pf.ranRules,
		noSuppress:   n.noSuppress,
	}

	for _, rule := range pf.postPass {
		sev, ok := n.ruleSeverityIfEnabled(rule, pf.rc)
		if !ok {
			continue
		}

		var issues []report.Issue

		if p := recovering("lint rule panic: "+rule.Code, pf.filePath, func() { issues = rule.Check(fc) }); p != nil {
			out = append(out, pluginError(pf.filePath, "rule "+rule.Code, p))

			continue
		}

		for i := range issues {
			out = append(out, n.collectIssue(pf.filePath, pf.rc, pf.suppressions, rule.Code, sev, &issues[i])...)
		}
	}

	return out
}

func (n *NativeRunner) ruleSeverityIfEnabled(rule Rule, rc *RCConfig) (string, bool) {
	if n.auditRules != nil {
		if !n.auditRules[rule.Code] {
			return "", false
		}
	} else if !rc.RuleEnabled(rule.Code) || (rule.Experimental && !rc.RuleEnabledByName(rule.Code)) ||
		(rule.OptIn && !rc.RuleOptedIn(rule.Code)) {
		return "", false
	}

	sev := rc.RuleSeverity(rule.Code, rule.DefaultSeverity)
	if !report.MeetsFloor(sev, n.minRank) {
		return "", false
	}

	return sev, true
}

func (n *NativeRunner) collectIssue(filePath string, rc *RCConfig, suppressions *LineSuppressions, code, sev string, iss *report.Issue) []report.RunIssue {
	iss.ID = code
	if iss.Severity == "" {
		iss.Severity = sev
	} else {
		iss.Severity = rc.RuleSeverity(code, iss.Severity)
	}

	var out []report.RunIssue

	for i := range iss.Locations {
		loc := iss.Locations[i]
		if !n.noSuppress && suppressions.IsSuppressed(loc.Line, code) {
			continue
		}

		if loc.File == "" {
			loc.File = filePath
		}

		if loc.FileName == "" {
			loc.FileName = filepath.Base(filePath)
		}

		single := report.Issue{
			Severity:  iss.Severity,
			ID:        iss.ID,
			Message:   iss.Message,
			Locations: []report.Location{loc},
		}

		// Raw JSON is populated lazily by report.WriteJSON so LSP diagnostics,
		// text/markdown/SARIF output, and clif check pay no JSON marshal cost.
		out = append(out, report.RunIssue{Issue: single})
	}

	return out
}

type rcDirCache struct {
	mu        sync.Mutex
	byDir     map[string]*RCConfig
	overrides ConfigOverrides
}

func (c *rcDirCache) forFile(filePath string) (*RCConfig, error) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return nil, err
	}

	dir := filepath.Dir(abs)

	c.mu.Lock()
	if rc, ok := c.byDir[dir]; ok {
		c.mu.Unlock()

		return rc, nil
	}
	c.mu.Unlock()

	rc, err := LoadRCForDir(dir)
	if err != nil {
		return nil, err
	}

	rc, err = rc.ApplyConfigOverrides(c.overrides)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.byDir[dir] = rc
	c.mu.Unlock()

	return rc, nil
}

// normalizeLineBreaks makes each bare carriage return in content a line
// feed (lex.NormalizeLineBreaksBytes), so a file with classic Mac line endings
// is as many lines to every rule as to CFLint and the editor, not one. Every
// offset is kept, and a CRLF is left as it is. content itself is returned,
// uncopied, when it holds no bare CR.
func normalizeLineBreaks(content []byte) []byte {
	return lex.NormalizeLineBreaksBytes(content)
}

var newlineByte = []byte{'\n'}

func countLines(content []byte) int {
	if len(content) == 0 {
		return 0
	}

	n := bytes.Count(content, newlineByte) + 1
	if content[len(content)-1] == '\n' {
		n--
	}

	return n
}

func sortRunIssues(issues []report.RunIssue) {
	slices.SortFunc(issues, func(a, b report.RunIssue) int {
		la, lb := firstLoc(a.Issue), firstLoc(b.Issue)

		return cmp.Or(
			strings.Compare(la.File, lb.File),
			cmp.Compare(la.Line, lb.Line),
			cmp.Compare(la.Column, lb.Column),
			strings.Compare(a.ID, b.ID),
			strings.Compare(la.Message, lb.Message),
			strings.Compare(la.Function, lb.Function),
			strings.Compare(la.Variable, lb.Variable),
			strings.Compare(la.Expression, lb.Expression),
		)
	})
}

func firstLoc(iss report.Issue) report.Location {
	if len(iss.Locations) == 0 {
		return report.Location{}
	}

	return iss.Locations[0]
}

func mapLintSeverity(sev string) protocol.DiagnosticSeverity {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case "FATAL", "CRITICAL", "ERROR":
		return protocol.DiagnosticSeverityError
	default:
		return protocol.DiagnosticSeverityWarning
	}
}
