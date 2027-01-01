// Package unresolved finds the calls the resolver cannot follow to a
// definition, and writes them as a known-issues file. The `clif
// unresolved` command and the server's clif.exportUnresolved command
// both run it, so the report is the same whichever wrote it.
package unresolved

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/knownissues"
	"github.com/cfmleditor/clif/internal/lint/report"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Call is one call the resolver could not follow.
type Call struct {
	This     bool   `json:"this,omitempty"` // explicit this.method() must not become an assumed mixin
	File     string `json:"file"`
	Line     uint32 `json:"line"`
	Caller   string `json:"caller,omitempty"`
	Variable string `json:"variable,omitempty"`
	Function string `json:"function"`
	Reason   string `json:"reason"`
	Text     string `json:"text"`
	// Note is a hint at the cause, printed after the reason. It is a field of
	// its own because baselines and comparisons match on the reason's text.
	Note string `json:"note,omitempty"`
	// Unchecked is, on the one entry for a file whose extends chain breaks,
	// how many inherited calls that leaves unchecked. Function holds the
	// base that does not resolve.
	Unchecked int `json:"unchecked,omitempty"`
	// Category, Candidates and CandidateCount are set by a scan with
	// Options.Candidates: which link is missing, and the liberal matches
	// offered for it (candidates.go). The finding stands either way.
	Category       string      `json:"category,omitempty"`
	Candidates     []Candidate `json:"candidates,omitempty"`
	CandidateCount int         `json:"candidateCount,omitempty"`
	// Definitions counts indexed declarations of the reported function name,
	// including stubs. Zero does not establish absence at runtime; a match
	// does not establish receiver ownership. Chains may fail on another name.
	Definitions *int `json:"definitions,omitempty"`
	// MethodEvidence distinguishes name availability from the missing link.
	MethodEvidence *MethodEvidence `json:"methodEvidence,omitempty"`
	Inference      *Inference      `json:"inference,omitempty"`
	methodTargets  []Candidate
	baseMethods    []baseMethod // direct calls in the original missing-base group
}

// Options is what a scan resolves with: the .clif.json settings that
// shape parsing and resolution.
type Options struct {
	// Settings is what the scan resolves with: the configuration reduced to the
	// plain fields a resolver is built from, the same ones every batch command
	// and the editor build theirs from (resolve.SettingsFromConfig). The
	// options used to repeat its fields and convert to and from it.
	resolve.Settings

	SpeculativeMethods  bool // opt-in direct global declaration shortcuts
	methodTargets       bool
	SpeculativeRanked   bool // opt-in unique best receiver-role candidate
	AssumeOpenWorld     bool // classify unproven runtime connections separately
	keepUntypedHops     bool // set by the open-world pass: report a call chained on an untyped method, to be assumed
	receiverRoles       bool
	unlimitedCandidates bool
	SpeculativeNative   bool // opt-in native family guesses, then primitive-family fallback

	Speculative bool // opt-in sole-candidate receiver guesses; not source-proven

	GlobalDefs bool // accept a bare call any indexed file defines
	Confidence bool // Attach provisional evidence without changing the strict findings.
	Candidates bool // annotate each finding with its category and liberal matches; see candidates.go
	InferArgs  bool // type an untyped argument from what every caller passes it (resolve.Resolver.InferArgsFiles)
	// NoSuppress keeps the calls an inline `@CFLintIgnore UNRESOLVED`
	// suppression covers (suppress.go), as lint's --no-suppress does.
	NoSuppress bool
	Verbose    io.Writer

	// tally counts, by rule, the calls a scan set aside without proof. Scan
	// sets it; Report.Rules is its result.
	tally *ruleTally

	// suppress collects each checked file's inline suppressions; Scan sets it
	// unless NoSuppress.
	suppress *suppressions

	// ResolverFor, when set, gives the resolver a file is checked and indexed
	// under, given the scan's own resolver (whose index it must share). It is how
	// a workspace of several applications reads each file under the .clif.json
	// that governs it. Returning nil, or leaving it unset, keeps the scan's
	// resolver. Speculative scans ignore it.
	ResolverFor func(base *resolve.Resolver, file string) *resolve.Resolver
}

// resolverFor is the resolver one file is read under.
func (o *Options) resolverFor(base *resolve.Resolver, file string) *resolve.Resolver {
	if o.ResolverFor != nil {
		if r := o.ResolverFor(base, file); r != nil {
			return r
		}
	}

	return base
}

// Report is a scan's result.
type Report struct {
	// Err describes incomplete coverage, independently of findings or their
	// baselines. Skipped counts targets that could not be scanned.
	Err     error `json:"-"`
	Skipped int

	SpeculativeMethodConnections []SpeculativeMethodConnection
	AssumedCalls                 []AssumedCall
	SpeculativeConnections       []SpeculativeConnection

	// Rules counts the calls the scan accepted or set aside as built-in
	// without the resolver proving them, by the classify rule that did it.
	// The reported total hides these; a judgement rule is a guess.
	Rules map[string]int

	Calls    []Call
	Resolved int
	// Suppressed counts the unresolved calls an inline suppression removed
	// from Calls (suppress.go).
	Suppressed int
	Indexed    int
	Scanned    int
	IndexTime  time.Duration
	ScanTime   time.Duration
}

// Scan indexes files, then reports the unresolved calls in targets, or in
// every one of files when targets is nil. An empty, non-nil targets is a
// report asked for over paths that hold no CFML, and checks nothing.
func Scan(fsys vfs.FS, files, targets []string, opt *Options) Report {
	defer resolve.BatchTextCaches()()

	if opt == nil {
		opt = &Options{}
	}

	// A batch scan assumes its input tree is stable until it completes. Reuse
	// metadata across indexing, resolution and any speculative passes.
	fsys = vfs.CacheMetadata(fsys)

	if opt.SpeculativeMethods {
		closed := *opt
		closed.SpeculativeMethods = false
		closed.AssumeOpenWorld = false
		closed.keepUntypedHops = opt.AssumeOpenWorld
		closed.Candidates = true
		closed.methodTargets = true
		rep := Scan(fsys, files, targets, &closed)
		classifyMethodShortcuts(&rep, opt.Verbose)

		if opt.AssumeOpenWorld {
			classifyOpenWorld(&rep, opt.Verbose)
		}

		return rep
	}

	if opt.AssumeOpenWorld {
		closed := *opt
		closed.AssumeOpenWorld = false
		closed.keepUntypedHops = true
		rep := Scan(fsys, files, targets, &closed)
		classifyOpenWorld(&rep, opt.Verbose)

		return rep
	}

	if opt.Speculative || opt.SpeculativeNative || opt.SpeculativeRanked {
		return scanSpeculative(fsys, files, targets, opt)
	}

	started := time.Now()
	resolver := NewResolver(fsys, files, opt)
	indexTime := time.Since(started)

	rep := ScanWithResolver(fsys, resolver, files, targets, opt)
	rep.IndexTime = indexTime

	return rep
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.w.Write(p)
}

// ScanWithResolver runs an unresolved-call scan using an already-indexed
// resolver. It copies opt locally before attaching per-scan tally/suppression
// state so long-lived callers (such as the MCP server) can reuse a workspace
// resolver across calls without mutating shared options or rebuilding the
// workspace index on every request.
func ScanWithResolver(fsys vfs.FS, resolver *resolve.Resolver, files, targets []string, opt *Options) Report {
	var scanOpt Options
	if opt != nil {
		scanOpt = *opt
	}

	if scanOpt.Verbose != nil {
		scanOpt.Verbose = &syncWriter{w: scanOpt.Verbose}
	}

	scanOpt.tally = &ruleTally{}

	scanOpt.suppress = nil
	if !scanOpt.NoSuppress {
		scanOpt.suppress = newSuppressions()
	}

	rep := Report{Indexed: len(files)}

	if targets == nil {
		targets = files
	}

	rep.Scanned = len(targets)
	started := time.Now()

	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		pending    []pendingCall
		readErrors []error
	)

	sem := make(chan struct{}, runtime.GOMAXPROCS(0))

	for _, f := range targets {
		wg.Add(1)

		sem <- struct{}{}

		go func(file string) {
			defer wg.Done()
			defer func() { <-sem }()

			calls, resolved, open, err := scanFileRecovered(fsys, resolver, file, &scanOpt)

			mu.Lock()

			rep.Calls = append(rep.Calls, calls...)
			rep.Resolved += resolved

			if err != nil {
				readErrors = append(readErrors, err)
				rep.Skipped++
			}

			pending = append(pending, open...)
			mu.Unlock()
		}(f)
	}

	wg.Wait()

	slices.SortFunc(readErrors, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	rep.Err = errors.Join(readErrors...)

	settlePending(&rep, pending, &scanOpt)

	if scanOpt.suppress != nil {
		rep.Calls, rep.Suppressed = scanOpt.suppress.drop(rep.Calls)
	}

	if scanOpt.Candidates || scanOpt.Confidence {
		annotateAll(fsys, resolver, files, rep.Calls, &scanOpt)
	}

	rep.ScanTime = time.Since(started)
	rep.Rules = scanOpt.tally.snapshot()

	// Every field takes part, so two calls on one line come out in the same
	// order whichever goroutine finished first: a report is diffed against
	// an earlier one.
	sort.Slice(rep.Calls, func(i, j int) bool {
		a, b := &rep.Calls[i], &rep.Calls[j]

		return cmp.Or(
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Variable, b.Variable),
			cmp.Compare(a.Function, b.Function),
			cmp.Compare(a.Reason, b.Reason),
			cmp.Compare(a.Caller, b.Caller),
			cmp.Compare(a.Text, b.Text),
			cmp.Compare(a.Unchecked, b.Unchecked),
		) < 0
	})

	return rep
}

// scanFileRecovered is scanFile, with a panic on the file recorded and the
// file reported as one it could not scan. It runs on a worker goroutine,
// which the caller's own recovery does not cover: the editor's export runs a
// scan inside the language server, and one bad file ended it. A file left
// out silently would read as one with nothing unresolved in it.
func scanFileRecovered(fsys vfs.FS, resolver *resolve.Resolver, file string, opt *Options) (out []Call, resolved int, open []pendingCall, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "unresolved scan panic", rec, cflog.String("file", file))

			out = []Call{{File: file, Line: 0, Reason: fmt.Sprintf("%s: %v", ScanFailedReason, rec)}}
			resolved = 0
			open = nil
			err = fmt.Errorf("scanning %s: %s: %v", file, ScanFailedReason, rec)
		}
	}()

	return scanFile(fsys, opt.resolverFor(resolver, file), file, opt)
}

// ScanFailedReason begins the reason of the entry for a file the scan could
// not check because checking it panicked.
const ScanFailedReason = "clif could not scan this file (an internal error, recorded on stderr or in the crash log)"

// NewResolver is the resolver a scan checks calls with, its index built from
// files. The explain command builds its resolver here too, so a trace and the
// strict report it explains cannot disagree: explain used to build its own, without
// beanPaths or the setter and constructor policies, and rejected calls the
// report accepted. Speculative batch scans add their own fallback snapshot;
// explain retains strict behavior.
func NewResolver(fsys vfs.FS, files []string, opt *Options) *resolve.Resolver {
	if opt == nil {
		opt = &Options{}
	}

	settings := opt.Settings
	if opt.InferArgs {
		settings.InferArgsFiles = files
	}

	resolver := resolve.NewBatchResolver(fsys, index.New(), &settings)
	// Discovery lazily indexes factory metadata with the original rules.
	// The scan must index every return using the augmented rules.
	resolver.Index = index.New()
	resolver.LoadBeans(opt.BeanPaths)

	if opt.ResolverFor == nil {
		resolver.IndexFiles(files, nil)

		return resolver
	}

	// Each file is indexed under the rules of the config that governs it, as the
	// code map does; the index is shared, so every config fills one index, and
	// one pool indexes them all rather than one config's files at a time.
	under := make(map[string]*resolve.Resolver, len(files))
	distinct := map[*resolve.Resolver]bool{}

	for _, f := range files {
		r := opt.resolverFor(resolver, f)
		r.InferArgsFiles = settings.InferArgsFiles
		under[f] = r
		distinct[r] = true
	}

	// Each config's DI policies are built at once, side by side, before any
	// worker needs them; see resolve.Resolver.PrepareDI. Share a single DI
	// discovery cache so sibling configs do not re-walk the same workspace
	// folders or re-parse the same Application.cfc files.
	diResolvers := make([]*resolve.Resolver, 0, len(distinct))
	for r := range distinct {
		diResolvers = append(diResolvers, r)
	}

	resolve.ShareDICache(diResolvers)

	var wg sync.WaitGroup

	for _, r := range diResolvers {
		wg.Go(func() {
			defer func() {
				if rec := recover(); rec != nil {
					cflog.Recovered(nil, "DI discovery panic", rec)
				}
			}()

			r.PrepareDI()
		})
	}

	wg.Wait()

	// One caller index for every config: a caller under one config passes an
	// argument to a function under another.
	if opt.InferArgs {
		rs := []*resolve.Resolver{resolver}
		for r := range distinct {
			rs = append(rs, r)
		}

		resolve.ShareEmptyCallerIndex(rs)
		resolve.ShareCallerHomes(rs, func(f string) *resolve.Resolver { return under[f] })
	}

	resolve.IndexFilesUnder(files, func(f string) *resolve.Resolver { return under[f] }, nil)

	if opt.InferArgs {
		rs := []*resolve.Resolver{resolver}
		for r := range distinct {
			rs = append(rs, r)
		}

		resolve.ShareTagCalls(rs)
	}

	return resolver
}

func scanFile(fsys vfs.FS, resolver *resolve.Resolver, file string, opt *Options) (out []Call, resolved int, open []pendingCall, readErr error) {
	content, err := vfs.ReadString(fsys, file)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("reading %s: %w", file, err)
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return nil, 0, nil, nil
	}

	opt.suppress.add(file, content)

	out, resolved, open = checkContent(resolver, file, content, opt)

	return out, resolved, open, nil
}

// callNote is the hint a finding carries beside its reason, or "".
func callNote(call *parser.CallSite, reason string, hints *resolve.LocalHints) string {
	if Category(reason) != CategoryVariable {
		return ""
	}

	owner := hints.Owner(call)
	if owner == "" {
		return ""
	}

	return "it is a local variable of " + owner + "(), not visible here"
}

// Explanation is the finding's reason with its note.
func (c *Call) Explanation() string {
	if c.Note == "" {
		return c.Reason
	}

	return c.Reason + report.NoteMark + c.Note
}

// checkContent classifies every call in one file's content: the unresolved
// ones, how many resolved, and the ones left open until the index is
// complete (settlePending). scanFile reads the file; LintChecker is handed it.
func checkContent(resolver *resolve.Resolver, file, content string, opt *Options) (out []Call, resolved int, open []pendingCall) {
	baseDir := filepath.Dir(file)
	pr := Parse(resolver, file, content)
	calls := pr.AllCalls()

	// Calls into a base that does not resolve are one finding per file and
	// base, not one per call: see resolve.MissingBaseReason. The base is the
	// file's own, for an inherited call, or a receiver's, for a call on a
	// component whose chain breaks.
	var bases baseGroups

	hints := resolve.NewLocalHints(pr)

	for i := range calls {
		call := &calls[i]

		c := resolver.ClassifyCall(call, pr, baseDir, resolve.ClassifyOptions{GlobalDefs: opt.GlobalDefs, KeepUntypedHops: opt.AssumeOpenWorld || opt.keepUntypedHops, DeferCounts: true})

		if c.Pending != nil {
			open = append(open, pendingCall{
				pending:  c.Pending,
				resolver: resolver,
				entry: Call{
					This:     call.OnThis(),
					File:     file,
					Line:     call.Line,
					Caller:   strings.Clone(call.Caller),
					Variable: strings.Clone(call.Variable),
					Function: strings.Clone(call.FuncName),
					Reason:   c.Reason,
					Text:     strings.Clone(call.Text),
					Note:     strings.Clone(callNote(call, c.Reason, hints)),
				},
			})

			continue
		}

		opt.tally.add(c.Rule)

		switch c.Verdict {
		case resolve.Accepted:
			resolved++

			if opt.Verbose != nil {
				_, _ = fmt.Fprintf(opt.Verbose, "  ✓ %s:%d: %s.%s\n", filepath.Base(file), call.Line+1, call.Variable, call.FuncName)
			}

			continue
		case resolve.Builtin:
			continue
		case resolve.GlobalDef:
			resolved++

			if opt.Verbose != nil {
				_, _ = fmt.Fprintf(opt.Verbose, "  ✓ %s:%d: %s (global def)\n", filepath.Base(file), call.Line+1, call.FuncName)
			}

			continue
		case resolve.MissingBase:
			bases.add(c.Base, call, opt.Candidates || opt.Confidence)

			continue
		case resolve.Unresolved:
		}

		reason := c.Reason

		entry := Call{
			This:     call.OnThis(),
			File:     file,
			Line:     call.Line,
			Caller:   call.Caller,
			Variable: call.Variable,
			Function: call.FuncName,
			Reason:   reason,
			Text:     call.Text,
			Note:     callNote(call, reason, hints),
		}

		out = append(out, entry)
	}

	out = append(out, missingNamedMethods(resolver, file, baseDir, pr, opt)...)

	if len(bases.order) > 0 {
		own := ""
		if pr.Extends != "" {
			own = resolver.MissingBase(pr.Extends, baseDir)
		}

		for _, g := range bases.order {
			entry := receiverBaseCall(file, g)
			if strings.EqualFold(g.base, own) {
				entry = missingBaseCall(file, content, pr.Extends, g.base, g.calls)
				entry.baseMethods = g.methods
			}

			if opt.Candidates || opt.Confidence {
				entry.Category = CategoryObject
			}

			out = append(out, entry)
		}
	}

	return out, resolved, open
}

// missingNamedMethods is a finding for each method that is called by name,
// <cfinvoke component="Svc" method="save"> or invoke( svc, "save" ), and that
// the component does not have. One whose component is not known is left out:
// the parse records no call for it, and its receiver is often computed.
func missingNamedMethods(resolver *resolve.Resolver, file, baseDir string, pr *parser.ParseResult, opt *Options) []Call {
	var out []Call

	calls := refs.NamedCalls(file, pr)
	for i := range calls {
		call := &calls[i]

		c := resolver.ClassifyCall(call, pr, baseDir, resolve.ClassifyOptions{GlobalDefs: opt.GlobalDefs})
		missing := c.Reason == "no qualifier, not in file" ||
			c.Reason == "not found in extends chain" ||
			strings.HasPrefix(c.Reason, "method '") && strings.Contains(c.Reason, "' not found in ")

		if c.Verdict != resolve.Unresolved || !missing {
			continue
		}

		variable := call.Variable
		if variable == "" {
			variable = call.Component
		}

		out = append(out, Call{
			File: file, Line: call.Line, Caller: call.Caller, Variable: variable, Function: call.FuncName, Reason: c.Reason,
			Text: call.Text,
		})
	}

	return out
}

// baseGroup is the calls in one file left unchecked by one missing base, and
// the first of them.
type baseGroup struct {
	methods []baseMethod
	first   *parser.CallSite
	base    string
	calls   int
}

// baseGroups collects baseGroup by base, in the order each base is first met.
type baseGroups struct {
	by    map[string]*baseGroup
	order []*baseGroup
}

func (b *baseGroups) add(base string, call *parser.CallSite, evidence bool) {
	key := strings.ToLower(base)

	g := b.by[key]
	if g == nil {
		if b.by == nil {
			b.by = map[string]*baseGroup{}
		}

		g = &baseGroup{base: base, first: call}
		b.by[key] = g
		b.order = append(b.order, g)
	}

	g.calls++
	// A method on another receiver or at the end of a chain is not
	// evidence for a method on the proposed parent.
	if evidence && len(call.Chain) == 0 && (call.Variable == "" || strings.EqualFold(call.Variable, "super")) {
		g.methods = append(g.methods, baseMethod{name: strings.ToLower(strings.Clone(call.FuncName)), qualified: call.Variable != "" || call.OnThis()})
	}
}

// receiverBaseCall is the one entry for the calls in a file made on
// components whose extends chain breaks at a base that is not the file's own:
// ContentBox's services extend cborm's VirtualEntityService, and with cborm
// missing every findWhere and save on one is unchecked. It sits on the first
// such call.
func receiverBaseCall(file string, g *baseGroup) Call {
	return Call{
		File:      file,
		Line:      g.first.Line,
		Caller:    g.first.Caller,
		Function:  g.base,
		Reason:    fmt.Sprintf("calls a component whose chain breaks at %s, which does not resolve; %d %s not checked", g.base, g.calls, plural(g.calls, "call", "calls")),
		Text:      g.first.Text,
		Unchecked: g.calls,
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

// missingBaseCall is the one entry for a file whose extends chain breaks at
// base, on the line of the file's own extends, which is where the chain
// starts: base may be further up it, in a component the file never names.
func missingBaseCall(file, content, extends, base string, unchecked int) Call {
	line := uint32(0)

	i := 0

	for l := range strings.Lines(content) {
		if parser.IndexFold(l, "extends") >= 0 && parser.IndexFold(l, extends) >= 0 {
			line = conv.Uint32(i)

			break
		}

		i++
	}

	noun := plural(unchecked, "call", "calls")

	reason := fmt.Sprintf("base component does not resolve; %d inherited %s not checked", unchecked, noun)
	if !strings.EqualFold(extends, base) {
		reason = fmt.Sprintf("extends %s, whose chain breaks at %s, which does not resolve; %d inherited %s not checked", extends, base, unchecked, noun)
	}

	return Call{
		File:      file,
		Line:      line,
		Function:  base,
		Reason:    reason,
		Text:      "extends " + extends,
		Unchecked: unchecked,
	}
}

// MissingBase is one base component that does not resolve, across a report.
type MissingBase struct {
	Component string
	Files     int
	Calls     int
}

// MissingBases totals the report's missing bases, most calls first. Each is
// usually one mapping or workspace path away from checking every call it
// accounts for.
func MissingBases(calls []Call) []MissingBase {
	by := map[string]*MissingBase{}

	for i := range calls {
		c := &calls[i]
		if c.Unchecked == 0 {
			continue
		}

		key := strings.ToLower(c.Function)
		if by[key] == nil {
			by[key] = &MissingBase{Component: c.Function}
		}

		by[key].Files++
		by[key].Calls += c.Unchecked
	}

	out := make([]MissingBase, 0, len(by))
	for _, m := range by {
		out = append(out, *m)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}

		return out[i].Component < out[j].Component
	})

	return out
}

// CallText is how a call is written in the report: variable.function.
func (c *Call) CallText() string {
	if c.Variable != "" {
		return c.Variable + "." + c.Function
	}

	return c.Function
}

// RegenerateHint is the report header's how-to-regenerate line when it is
// written to its configured files. It is the same whichever writes it, so a
// report regenerated from the editor and from the command line diffs clean.
const RegenerateHint = "clif unresolved --write <project>, or the editor's clif.exportUnresolved command"

// WriteKnownIssues writes calls as a known-issues file: the unresolved line
// format with paths relative to baseDir, sorted by path and line, under a #
// header saying how to regenerate and use it. Listed under knownIssues in a
// .clif.json, the server publishes each entry as a diagnostic.
//
// A path is never written absolute: the file is committed to one project and
// read on other machines, where it would not name the same file. A call
// outside baseDir, a workspacePaths neighbour, is left out and counted, unless
// includeWorkspace asks for it, when it is written as a ../ path the way
// workspacePaths name it. One that cannot be made relative at all, on another
// volume, is always left out.
//
// regenerate is the header's how-to-regenerate line. The header carries no
// date, so regenerating an unchanged report changes nothing a diff would show.
func WriteKnownIssues(w io.Writer, calls []Call, baseDir string, includeWorkspace bool, regenerate, version string) (skipped int) {
	type row struct {
		path string
		line int
		text string
	}

	rows := make([]row, 0, len(calls))

	for i := range calls {
		c := &calls[i]

		rel, ok := relativePath(baseDir, c.File)
		if !ok || (isOutside(rel) && !includeWorkspace) {
			skipped++

			continue
		}

		rows = append(rows, row{path: filepath.ToSlash(rel), line: int(c.Line) + 1, text: c.CallText() + " (" + c.Reason + ")"})
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].path != rows[j].path {
			return rows[i].path < rows[j].path
		}

		if rows[i].line != rows[j].line {
			return rows[i].line < rows[j].line
		}

		return rows[i].text < rows[j].text
	})

	_, _ = fmt.Fprintf(w, "# Calls clif cannot resolve, one per line: path:line: call (reason).\n")
	_, _ = fmt.Fprintf(w, "# Paths are relative to this file's directory. List the file under knownIssues in\n")
	_, _ = fmt.Fprintf(w, "# .clif.json to show the entries as editor diagnostics. Regenerate with:\n")
	_, _ = fmt.Fprintf(w, "#   %s\n", regenerate)
	_, _ = fmt.Fprintf(w, "# %d entries; clif %s.\n", len(rows), version)

	for _, r := range rows {
		_, _ = fmt.Fprintf(w, "%s:%d: %s\n", knownissues.EntryPath(r.path), r.line, r.text)
	}

	return skipped
}

// SplitByTarget assigns each call to the target file whose directory holds it,
// the deepest when directories nest, for writing one report per target. A
// call under none of them is returned in rest.
func SplitByTarget(calls []Call, targets []string) (byTarget map[string][]Call, rest []Call) {
	byTarget = make(map[string][]Call, len(targets))
	for _, t := range targets {
		byTarget[t] = nil
	}

	for i := range calls {
		c := &calls[i]

		best := knownissues.DeepestTarget(c.File, targets)
		if best == "" {
			rest = append(rest, *c)

			continue
		}

		byTarget[best] = append(byTarget[best], *c)
	}

	return byTarget, rest
}

func relativePath(base, file string) (string, bool) {
	rel, err := filepath.Rel(base, file)
	if err != nil || filepath.IsAbs(rel) {
		return "", false
	}

	return rel, true
}

func isOutside(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Parse is file parsed as a scan checks it: with the resolver's lookups, so
// what a variable is assigned from is typed the same way in both commands.
func Parse(resolver *resolve.Resolver, file, content string) *parser.ParseResult {
	return resolver.ScanParse(file, content)
}

// ruleTally counts calls by the classify rule that decided them.
type ruleTally struct {
	mu sync.Mutex
	n  map[string]int
}

// add counts one call; a nil tally, an empty rule (the resolver's own proof,
// or an unresolved call) and a plain built-in function count nothing.
func (t *ruleTally) add(rule string) {
	if t == nil || rule == "" || rule == "builtin" {
		return
	}

	t.mu.Lock()

	if t.n == nil {
		t.n = map[string]int{}
	}

	t.n[rule]++

	t.mu.Unlock()
}

func (t *ruleTally) snapshot() map[string]int {
	t.mu.Lock()
	defer t.mu.Unlock()

	out := make(map[string]int, len(t.n))
	maps.Copy(out, t.n)

	return out
}

// pendingCall is a call whose classification waits for the index to be
// complete (resolve.ClassifyOptions.DeferCounts): the report entry it becomes
// if nothing accounts for it, and the resolver of the file it is in.
type pendingCall struct {
	pending  *resolve.Pending
	resolver *resolve.Resolver
	entry    Call
}

// settlePending decides the calls left open by the scan, against the index as
// it now is: the framework stubs a scan reached are all in it, whatever order
// the workers reached them in, so the same workspace gives the same report. An
// accepted call counts as resolved, a built-in one is set aside, and one
// nothing accounts for joins the report. The calls are taken in file and line
// order so that --verbose reads the same every run.
func settlePending(rep *Report, pending []pendingCall, opt *Options) {
	slices.SortFunc(pending, func(a, b pendingCall) int {
		return cmp.Or(
			cmp.Compare(a.entry.File, b.entry.File),
			cmp.Compare(a.entry.Line, b.entry.Line),
			cmp.Compare(a.entry.Variable, b.entry.Variable),
			cmp.Compare(a.entry.Function, b.entry.Function),
		)
	})

	for i := range pending {
		p := &pending[i]

		verdict, rule := p.pending.Settle(p.resolver)
		opt.tally.add(rule)

		switch verdict {
		case resolve.Accepted:
			rep.Resolved++

			if opt.Verbose != nil {
				_, _ = fmt.Fprintf(opt.Verbose, "  ✓ %s:%d: %s.%s\n", filepath.Base(p.entry.File), p.entry.Line+1, p.entry.Variable, p.entry.Function)
			}
		case resolve.Unresolved:
			rep.Calls = append(rep.Calls, p.entry)
		case resolve.Builtin, resolve.GlobalDef, resolve.MissingBase:
			// A pending call is only ever a receiver nothing typed or a bare call
			// nothing answers, which these do not decide; set aside as they are elsewhere.
		}
	}
}
