package unresolved

import (
	"cmp"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

// Candidates are the liberal matches a scan run with Options.Candidates
// attaches to a finding. They never resolve it: the finding stays in the
// report, and each candidate says why it was offered and how far it can be
// trusted. They are the unreliable connections a strict resolver refuses, for
// a person to weigh — the method may be declared somewhere the resolver cannot
// reach, or the receiver may be a component its use describes.

// Category says which link a finding is missing.
const (
	CategoryObject     = "object"      // a component path names no file, or a chain breaks at one
	CategoryVariable   = "variable"    // a receiver whose component is unknown
	CategoryReturnType = "return-type" // a chained call on a method that declares no component
	CategoryMethod     = "method"      // a method not found where it was looked for
)

// Confidence levels, most trusted first.
const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"
)

// maxCandidates is how many candidates a finding lists; CandidateCount
// says how many there were.
const maxCandidates = 8

// Candidate is one possible answer for a finding.
type Candidate struct {
	File       string   `json:"file"`
	Line       uint32   `json:"line,omitempty"`
	Confidence string   `json:"confidence"`
	Basis      []string `json:"basis"`
}

// SourceTarget is an indexed name match. Positions are zero-based, with
// columns in UTF-16 code units when the identifier range is available.
type SourceTarget struct {
	File      string `json:"file"`
	Line      uint32 `json:"line"`
	Column    uint32 `json:"column"`
	Generated bool   `json:"generated,omitempty"`
}

// MethodEvidence describes declarations in the scan's index, not runtime
// existence or a proven call-to-definition relationship. Generated source
// accessors count as source declarations; framework stubs do not.
type MethodEvidence struct {
	PossibleTargets     []SourceTarget `json:"possibleTargets,omitempty"`
	Function            string         `json:"function"`
	IndexedDeclarations int            `json:"indexedDeclarations"`
	SourceDeclarations  int            `json:"sourceDeclarations"`
	NameStatus          string         `json:"nameStatus"`
	Relationship        string         `json:"relationship"`
	Ownership           string         `json:"ownership"`
}

func missingMethodName(c *Call) string {
	if name, ok := failedMethodName(c.Reason); ok {
		return name
	}

	return c.Function
}

func (a *annotator) methodEvidence(c *Call) *MethodEvidence {
	name := missingMethodName(c)

	var targets []SourceTarget

	for _, def := range a.resolver.Index.Lookup(name) {
		if def.URI.IsFile() && !frameworkapi.IsStub(fileuri.Path(def.URI)) {
			target := SourceTarget{File: fileuri.Path(def.URI), Line: def.Line, Generated: def.Generated}
			if def.NameEndCol != 0 {
				target.Line = def.NameLine
				target.Column = def.NameCol
			}

			targets = append(targets, target)
		}
	}

	source := len(targets)

	status := "no-source-declaration"
	if source == 1 {
		status = "unique-source-declaration"
		targets = nil
	} else if source > 1 {
		status = "ambiguous-source-declarations"
		// List all declarations independently of the ranked receiver sample.
		slices.SortFunc(targets, func(a, b SourceTarget) int {
			return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
		})
	}

	relationship := "binding-unproven"

	switch c.Category {
	case CategoryVariable:
		relationship = "receiver-type-unproven"
	case CategoryReturnType:
		relationship = "return-type-unproven"
	case CategoryObject:
		relationship = "source-or-context-missing"
	case CategoryMethod:
		if _, ok := failedMethodName(c.Reason); ok {
			relationship = "selected-contract-mismatch"
			if strings.Contains(c.Reason, "not found on builtin ") {
				relationship = "native-contract-mismatch"
			}
		} else if strings.Contains(c.Reason, "parent component") || strings.Contains(c.Reason, "extends chain") {
			relationship = "inheritance-binding-unproven"
		}
	}

	return &MethodEvidence{
		Function: name, IndexedDeclarations: a.resolver.Index.CountFunctions(name),
		PossibleTargets: targets, SourceDeclarations: source, NameStatus: status,
		Relationship: relationship, Ownership: "unproven",
	}
}

// Category classifies a finding's reason.
func Category(reason string) string {
	switch {
	case strings.HasPrefix(reason, "variable "):
		return CategoryVariable
	case strings.Contains(reason, "has no component return type"):
		return CategoryReturnType
	case strings.HasPrefix(reason, resolve.AmbiguousImportReason), strings.HasPrefix(reason, "component "), strings.HasPrefix(reason, "chained on "),
		strings.Contains(reason, "does not resolve"), strings.Contains(reason, "chain breaks"):
		return CategoryObject
	default:
		return CategoryMethod
	}
}

// annotateAll sets the category and candidates of every finding, after the
// scan: annotating during it would read an index the parallel scan is still
// filling lazily, so the same workspace gave different candidates from run to
// run. Every file is indexed first, and each file with findings is parsed
// again; the findings themselves are the scan's, untouched.
func annotateAll(fsys vfs.FS, resolver *resolve.Resolver, files []string, calls []Call, opt *Options) {
	parallel(files, func(f string) { opt.resolverFor(resolver, f).EnsureIndexed(f) })

	byFile := map[string][]int{}

	var order []string

	for i := range calls {
		f := calls[i].File
		if _, ok := byFile[f]; !ok {
			order = append(order, f)
		}

		byFile[f] = append(byFile[f], i)
	}

	parallel(order, func(file string) {
		data, err := vfs.ReadString(fsys, file)
		if err != nil {
			return
		}

		// Match scanFile's decoding so line numbers identify the same call.
		content, isText := cfpath.AsTextString(data)
		if !isText {
			return
		}

		fileResolver := opt.resolverFor(resolver, file)
		pr := Parse(fileResolver, file, content)
		sites := pr.AllCalls()
		a := &annotator{resolver: fileResolver, pr: pr, calls: sites, file: file, receiverRoles: opt.receiverRoles, unlimitedCandidates: opt.unlimitedCandidates}

		for _, i := range byFile[file] {
			c := &calls[i]
			if c.Unchecked > 0 || c.Category != "" {
				if c.Unchecked > 0 {
					a.baseEvidence(c, fsys, opt.Confidence)
				}

				c.Category = CategoryObject

				continue
			}

			// Keep all imported classes, including ones missing the method.
			// Method name evidence cannot decide which class was constructed.
			if names, ok := strings.CutPrefix(c.Reason, resolve.AmbiguousImportReason); ok {
				c.Category = CategoryObject

				for name := range strings.SplitSeq(names, ", ") {
					path := fileResolver.ComponentPath(name, filepath.Dir(file))
					if path != "" {
						c.Candidates = append(c.Candidates, Candidate{File: path, Confidence: ConfidenceLow, Basis: []string{"Wildcard import matches " + name}})
					}
				}

				c.CandidateCount = len(c.Candidates)

				continue
			}

			if opt.methodTargets {
				// A direct final-method shortcut deliberately bypasses failed
				// intermediate hops. Keep ordinary failed-hop candidates intact.
				c.methodTargets = a.methodCandidates(&parser.CallSite{FuncName: c.Function}, "")
			}

			if site := a.matchingSite(c); site != nil {
				a.annotate(c, site)

				if opt.Confidence {
					c.Inference = a.infer(c, site, fsys, fileResolver.NativeEngine)
				}
			} else {
				c.Category = Category(c.Reason)
				c.MethodEvidence = a.methodEvidence(c)
			}
		}
	})
}

// matchingSite is the call site a finding was made from.
func (a *annotator) matchingSite(c *Call) *parser.CallSite {
	var first *parser.CallSite

	for _, idx := range a.callsOnLine(c.Line) {
		s := &a.calls[idx]
		if s.FuncName != c.Function || s.Variable != c.Variable || s.Caller != c.Caller {
			continue
		}

		if c.Text != "" && s.Text == c.Text {
			return s
		}

		if first == nil {
			first = s
		}
	}

	return first
}

func parallel(items []string, fn func(string)) {
	work := make(chan string)

	var wg sync.WaitGroup

	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for it := range work {
				recovering(it, fn)
			}
		})
	}

	for _, it := range items {
		work <- it
	}

	close(work)
	wg.Wait()
}

// recovering runs fn on file, recording a panic rather than letting it end the
// process: it runs on a worker goroutine, which no caller's recovery covers,
// inside the language server and the MCP server too. That file's findings go
// without their candidates.
func recovering(file string, fn func(string)) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "candidate annotation panic", rec, cflog.String("file", file))
		}
	}()

	fn(file)
}

// annotator holds what one file's findings are annotated from.
type annotator struct {
	access              map[string]map[string]bool
	receiverRoles       bool
	unlimitedCandidates bool
	resolver            *resolve.Resolver
	pr                  *parser.ParseResult
	calls               []parser.CallSite
	callsByLine         map[uint32][]int
	baseSites           []parser.CallSite
	baseSitesBuilt      bool
	localDICache        map[string]string
	file                string
}

func (a *annotator) callsOnLine(line uint32) []int {
	if a.callsByLine == nil {
		a.callsByLine = make(map[uint32][]int, len(a.calls))
		for i := range a.calls {
			l := a.calls[i].Line
			a.callsByLine[l] = append(a.callsByLine[l], i)
		}
	}

	return a.callsByLine[line]
}

// baseReceiverCandidates constrains the original receiver using its first
// method, independently of the methods called on returned objects.
func (a *annotator) baseReceiverCandidates(call *parser.CallSite) []Candidate {
	base := *call
	if len(base.Chain) > 0 {
		if strings.HasPrefix(base.Chain[0], "$property:") {
			return nil
		}

		base.FuncName = parser.CallHopName(base.Chain[0])
		base.Chain = nil
	}

	if !a.baseSitesBuilt {
		sites := make([]parser.CallSite, 0, len(a.calls))
		for i := range a.calls {
			site := a.calls[i]
			if len(site.Chain) > 0 {
				if strings.HasPrefix(site.Chain[0], "$property:") {
					continue
				}

				site.FuncName = parser.CallHopName(site.Chain[0])
				site.Chain = nil
			}

			sites = append(sites, site)
		}

		a.baseSites = sites
		a.baseSitesBuilt = true
	}

	baseAnnotator := *a
	baseAnnotator.calls = a.baseSites
	baseAnnotator.callsByLine = nil

	return baseAnnotator.receiverCandidates(&base)
}

// annotate sets c's category and candidates.
func (a *annotator) annotate(c *Call, call *parser.CallSite) {
	c.Category = Category(c.Reason)
	c.MethodEvidence = a.methodEvidence(c)

	defs := a.resolver.Index.CountFunctions(call.FuncName)
	c.Definitions = &defs

	var cands []Candidate

	switch c.Category {
	case CategoryVariable, CategoryReturnType:
		if c.Category == CategoryVariable && a.receiverRoles {
			cands = a.baseReceiverCandidates(call)
		} else {
			cands = a.receiverCandidates(call)
		}
	case CategoryMethod:
		cands = a.methodCandidates(call, c.Reason)
	case CategoryObject:
		cands = a.objectCandidates(c.Reason)
	}

	c.CandidateCount = len(cands)
	if !a.unlimitedCandidates && len(cands) > maxCandidates {
		cands = cands[:maxCandidates]
	}

	c.Candidates = cands
}

// receiverMethods are the methods the function calls on the receiver of
// call, the evidence a candidate component must answer: every one of them.
// A member function of a built-in type says nothing about a component.
func (a *annotator) receiverMethods(call *parser.CallSite) []string {
	var out []string

	for i := range a.calls {
		c := &a.calls[i]
		if !strings.EqualFold(c.Variable, call.Variable) || !strings.EqualFold(c.Caller, call.Caller) || len(c.Chain) != len(call.Chain) {
			continue
		}

		if len(c.Chain) > 0 && !strings.EqualFold(c.Chain[len(c.Chain)-1], call.Chain[len(call.Chain)-1]) {
			continue
		}

		if resolve.IsMemberFunction(c.FuncName) && !strings.EqualFold(c.FuncName, call.FuncName) {
			continue
		}

		if !slices.ContainsFunc(out, func(s string) bool { return strings.EqualFold(s, c.FuncName) }) {
			out = append(out, c.FuncName)
		}
	}

	if len(out) == 0 {
		out = []string{call.FuncName}
	}

	return out
}

// receiverCandidates are the components that declare every method the
// function calls on the receiver, ranked by how well the receiver's name
// matches the component's and by nearness.
func (a *annotator) receiverCandidates(call *parser.CallSite) []Candidate {
	methods := a.receiverMethods(call)

	// The pool is the files declaring the rarest of the methods.
	rarest, fewest := "", -1

	for _, m := range methods {
		if n := a.resolver.Index.CountFunctions(m); n > 0 && (fewest < 0 || n < fewest) {
			rarest, fewest = m, n
		}
	}

	if rarest == "" {
		return nil
	}

	seen := map[string]bool{}

	var out []Candidate

	name := receiverName(call)

	for _, def := range a.resolver.Index.Lookup(rarest) {
		if !def.URI.IsFile() {
			continue
		}

		path := fileuri.Path(def.URI)
		if seen[pathKey(path)] || !strings.EqualFold(filepath.Ext(path), ".cfc") || frameworkapi.IsStub(path) {
			continue
		}

		seen[pathKey(path)] = true

		if !a.answersAll(path, methods) {
			continue
		}

		basis := []string{"declares " + describeMethods(methods)}

		affinity := nameAffinity(name, path)
		if affinity {
			basis = append(basis, "named like the receiver '"+name+"'")
		}

		out = append(out, Candidate{File: path, Basis: basis})
	}

	return rank(out, a.file, len(methods), func(c *Candidate) bool { return nameAffinity(name, c.File) })
}

// answersAll reports whether the component at path, with its extends chain,
// declares every method.
func (a *annotator) answersAll(path string, methods []string) bool {
	for _, m := range methods {
		if a.resolver.LookupFuncWithExtends(path, m) == nil {
			return false
		}
	}

	return true
}

// methodCandidates are the definitions of the method anywhere the index
// knows: for a method missing from a known component, the ones in its
// subclasses rank higher; for a bare call, the ones nearest the caller.
func (a *annotator) methodCandidates(call *parser.CallSite, reason string) []Candidate {
	known := ""
	if comp, ok := methodMissingFrom(reason); ok {
		known = a.resolver.ComponentPath(comp, filepath.Dir(a.file))
	}

	var out []Candidate

	name := missingMethodName(&Call{Function: call.FuncName, Reason: reason})
	for _, def := range a.resolver.Index.Lookup(name) {
		if !def.URI.IsFile() || frameworkapi.IsStub(fileuri.Path(def.URI)) {
			continue
		}

		path := fileuri.Path(def.URI)
		basis := []string{"declares " + def.Name}

		if known != "" && descendsFrom(a.resolver, path, known) {
			basis = append(basis, "extends "+filepath.Base(known))
		}

		if cfpath.SamePath(filepath.Dir(path), filepath.Dir(a.file)) {
			basis = append(basis, "beside the calling file")
		}

		out = append(out, Candidate{File: path, Line: def.Line, Basis: basis})
	}

	return rank(out, a.file, 1, func(c *Candidate) bool {
		return slices.ContainsFunc(c.Basis, func(b string) bool { return strings.HasPrefix(b, "extends ") })
	})
}

// objectCandidates are the files named like the last segment of a component
// path that names no file.
func (a *annotator) objectCandidates(reason string) []Candidate {
	last, ok := missingComponent(reason)
	if !ok {
		return nil
	}

	if i := strings.LastIndexByte(last, '.'); i >= 0 {
		last = last[i+1:]
	}

	if last == "" || strings.ContainsAny(last, "#$") {
		return nil
	}

	var out []Candidate

	for _, path := range a.resolver.Index.FindFilesByBasename(last) {
		if frameworkapi.IsStub(path) {
			continue
		}

		out = append(out, Candidate{File: path, Basis: []string{"file named " + last + ".cfc"}})
	}

	return rank(out, a.file, 1, func(*Candidate) bool { return false })
}

// rank orders candidates — preferred ones, then the nearest — and sets each
// one's confidence: high for a sole candidate that answers several methods or
// is preferred, medium for a sole candidate otherwise or the one preferred
// among several, low for the rest.
func rank(out []Candidate, from string, evidence int, preferred func(*Candidate) bool) []Candidate {
	if len(out) == 0 {
		return out
	}

	type ranked struct {
		cand Candidate
		pref bool
		dist int
	}

	fromParts := strings.Split(filepath.ToSlash(filepath.Dir(from)), "/")
	items := make([]ranked, len(out))
	preferredCount := 0

	for i := range out {
		pref := preferred(&out[i])
		if pref {
			preferredCount++
		}

		items[i] = ranked{
			cand: out[i],
			pref: pref,
			dist: distanceParts(fromParts, out[i].File),
		}
	}

	slices.SortStableFunc(items, func(x, y ranked) int {
		if x.pref != y.pref {
			if x.pref {
				return -1
			}

			return 1
		}

		if x.dist != y.dist {
			return x.dist - y.dist
		}

		return strings.Compare(x.cand.File, y.cand.File)
	})

	for i := range items {
		c := &items[i].cand

		switch {
		case len(items) == 1 && (evidence > 1 || items[i].pref):
			c.Confidence = ConfidenceHigh
		case len(items) == 1, preferredCount == 1 && items[i].pref:
			c.Confidence = ConfidenceMedium
		default:
			c.Confidence = ConfidenceLow
		}

		out[i] = *c
	}

	return out
}

// distance is how many directories separate two files.
func distance(a, b string) int {
	return distanceParts(strings.Split(filepath.ToSlash(filepath.Dir(a)), "/"), b)
}

func distanceParts(x []string, b string) int {
	y := strings.Split(filepath.ToSlash(filepath.Dir(b)), "/")

	common := 0
	for common < len(x) && common < len(y) && strings.EqualFold(x[common], y[common]) {
		common++
	}

	return len(x) + len(y) - 2*common
}

// receiverName is the receiver's last name: rc.contentBean is contentBean.
func receiverName(call *parser.CallSite) string {
	name := call.Variable
	if len(call.Chain) > 0 {
		name = parser.CallHopName(call.Chain[len(call.Chain)-1])
		name = strings.TrimPrefix(strings.TrimPrefix(name, "get"), "Get")
	}

	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}

	return strings.TrimSuffix(strings.TrimLeft(name, "_"), "[]")
}

// nameAffinity reports whether a receiver called name is named like the
// component at path: contentBean and contentBean.cfc, oUser and User.cfc,
// userService and UserService.cfc.
func nameAffinity(name, path string) bool {
	if name == "" {
		return false
	}

	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	n := strings.ToLower(name)

	if n == stem || n == stem+"bean" || stem == n+"bean" {
		return true
	}

	// Hungarian o: oUser.
	return len(name) > 1 && name[0] == 'o' && name[1] >= 'A' && name[1] <= 'Z' && n[1:] == stem
}

func describeMethods(methods []string) string {
	if len(methods) == 1 {
		return methods[0] + "()"
	}

	return strings.Join(methods, "(), ") + "()"
}

func descendsFrom(r *resolve.Resolver, path, ancestor string) bool {
	seen := map[string]bool{}

	for p := path; p != "" && !seen[p] && len(seen) < 16; {
		seen[p] = true

		if cfpath.SamePath(p, ancestor) {
			return p != path
		}

		ext, ok := r.Index.ExtendsForFile(uri.File(p))
		if !ok || ext == "" {
			return false
		}

		p = r.ComponentPath(ext, filepath.Dir(p))
	}

	return false
}

func pathKey(p string) string { return strings.ToLower(filepath.Clean(p)) }
