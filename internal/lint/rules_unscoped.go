package lint

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

// The rules on a name used without its scope where the file shows which it has.
// IMPLICIT_SCOPE reports only a name nothing in the file sets, and
// MISSING_VAR only a write. Each kind has a rule of its own, since a project
// may want `arguments.` written out and not `local.`, and each is opt-in: most
// code leaves some of these out.
const (
	unscopedArgument = "UNSCOPED_ARGUMENT"
	unscopedVariable = "UNSCOPED_VARIABLE"
	unscopedColumn   = "UNSCOPED_QUERY_COLUMN"
	unscopedLocal    = "UNSCOPED_LOCAL"
)

func init() {
	for _, code := range []string{unscopedArgument, unscopedVariable, unscopedColumn, unscopedLocal} {
		DefaultRegistry.Register(Rule{
			Code:            code,
			DefaultSeverity: "INFO",
			OptIn:           true,
			Check:           func(fc *FileContext) []report.Issue { return checkUnscoped(fc, code) },
		})
	}
}

// unscopedUse is a use of a name without its scope.
type unscopedUse struct {
	identUse

	code     string
	scope    string // what it should be written with: a scope, or a query
	funcName string
}

func checkUnscoped(fc *FileContext, code string) []report.Issue {
	var out []report.Issue

	uses := fc.unscopedUses()
	for i := range uses {
		u := &uses[i]
		if u.code == code {
			msg := unscopedNoun[code] + " " + u.name + " is used without its scope: write " + u.scope + "." + u.name + "."
			out = append(out, issueInFunc(fc, u.offset, msg, u.name, u.funcName))
		}
	}

	return out
}

var unscopedNoun = map[string]string{
	unscopedArgument: "Argument", unscopedVariable: "Variable", unscopedColumn: "Query column", unscopedLocal: "Local variable",
}

// unscopedUses are the names the file uses without their scope, each once in a
// function, or in the page, for each scope it has.
func (fc *FileContext) unscopedUses() []unscopedUse {
	fc.unscopedOnce.Do(func() { fc.unscoped = findUnscopedUses(fc) })

	return fc.unscoped
}

// sharedVars are the names the component, or the page, keeps in its variables
// scope: its properties and what it sets or reads there, and those of the
// components it extends.
func sharedVars(fc *FileContext) map[string]bool {
	vars := componentVars(fc)

	if fc.Resolver == nil || fc.Resolver.FS == nil || !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return vars
	}

	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}
	from, extends := fc.Path, fc.ParseResult().Extends

	for range maxAncestorDepth {
		extends = strings.TrimSpace(extends)
		if isBuiltinBaseComponent(extends) {
			break
		}

		parent := fc.Resolver.ComponentPath(extends, filepath.Dir(from))

		key := strings.ToLower(filepath.Clean(parent))
		if parent == "" || visited[key] {
			break
		}

		visited[key] = true

		facts, ok := initFactsOf(fc.Resolver, "shared", parent, ownSharedVars)
		if !ok {
			break
		}

		addNames(vars, facts.names)

		from, extends = parent, facts.extends
	}

	return vars
}

// componentVars is collectComponentVars with the names a component's body sets
// unscoped: `instance = {}` outside any function is variables.instance.
func componentVars(fc *FileContext) map[string]bool {
	vars := collectComponentVars(fc)
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		return vars
	}

	f := unscopedFinder{text: fc.Text(), attributes: attributeSpans(fc)}
	bodies := fc.functionBodies()

	for _, w := range analyzeCFMScope(fc).bareWrites {
		if f.ownCode(w, bodies) && f.unqualified(w) {
			vars[strings.ToLower(w.name)] = true
		}
	}

	return vars
}

// ownSharedVars is componentVars without the component's functions,
// which `variables.save()` names too.
func ownSharedVars(fc *FileContext) map[string]bool {
	vars := componentVars(fc)

	funcs := fc.ParseResult().Funcs
	for i := range funcs {
		delete(vars, strings.ToLower(funcs[i].Name))
	}

	return vars
}

// unscopedFinder reads the uses of a file.
type unscopedFinder struct {
	text string
	// attributes are attributeSpans', for a component.
	attributes [][2]int

	loops queryLoopSet
	// shared are the names of the variables scope: a component's properties and
	// what its functions share, and what a page sets.
	shared map[string]bool
	// other are the names that something other than a query supplies: functions,
	// and what the pages including this one, or included by it, set.
	other map[string]bool
	out   []unscopedUse
}

func findUnscopedUses(fc *FileContext) []unscopedUse {
	f := unscopedFinder{text: fc.Text(), loops: queryLoops(fc), shared: sharedVars(fc), other: map[string]bool{}}
	page := analyzeCFMScope(fc)
	bodies := fc.functionBodies()
	isPage := !strings.EqualFold(filepath.Ext(fc.Path), ".cfc")

	if !isPage {
		f.attributes = attributeSpans(fc)
	} else {
		for _, w := range page.bareWrites {
			if !bodies.inBody(w.offset) {
				f.shared[strings.ToLower(w.name)] = true
			}
		}
	}

	extraWrites := slices.Concat(callerWrites(fc), fileIncludedWrites(fc))
	for _, w := range extraWrites {
		f.other[strings.ToLower(w.name)] = true
	}

	maps.Copy(f.other, includerWrites(fc))

	// A function's name is no variable, though its component holds it there.
	funcs := fc.ParseResult().Funcs
	for i := range funcs {
		low := strings.ToLower(funcs[i].Name)
		delete(f.shared, low)

		f.other[low] = true
	}

	scopes := fc.functionScopes()
	for _, a := range scopes {
		for _, u := range a.bareReads {
			f.use(u, a, false)
		}

		for _, u := range a.bareWrites {
			f.use(u, a, true)
		}
	}

	// The expressions in tags, which a function's own scan leaves out, and the
	// page's.
	queryReads := readQueryBodies(fc)

	// The page's own code knows none of the names its functions declare.
	outer := &funcScopeAnalysis{bareWrites: slices.Concat(page.bareWrites, extraWrites)}

	for _, u := range page.bareReads {
		if at := bodies.around(u.offset); at >= 0 {
			f.use(u, scopes[at], false)
		} else {
			f.outside(u, outer, bodies, false)
		}
	}

	for _, u := range queryReads {
		if at := bodies.around(u.offset); at >= 0 {
			f.use(u, scopes[at], false)
		} else {
			f.outside(u, outer, bodies, false)
		}
	}

	// A page's writes are left out: `<cfset x = 1>` is how one declares x.
	if !isPage {
		for _, u := range page.bareWrites {
			if f.unqualified(u) {
				f.outside(u, outer, bodies, true)
			}
		}
	}

	slices.SortStableFunc(f.out, func(x, y unscopedUse) int { return cmp.Compare(x.offset, y.offset) })

	return firstOfEach(f.out)
}

// outside files the use u of code in no function, a page's or a component's
// body. A function's parameter list is neither.
func (f *unscopedFinder) outside(u identUse, page *funcScopeAnalysis, bodies *spanIndex, write bool) {
	if f.ownCode(u, bodies) {
		f.use(u, page, write)
	}
}

// ownCode reports whether u is code of the page's or component's own body.
func (f *unscopedFinder) ownCode(u identUse, bodies *spanIndex) bool {
	return bodies.nameAt(u.offset) == "" && !offsetInAnyRange(u.offset, f.attributes)
}

// unqualified reports whether the name u stands alone at its offset: a page's
// writes hold `variables.x = 1` as one of x, and an attribute naming x.
func (f *unscopedFinder) unqualified(u identUse) bool {
	before := strings.TrimRight(f.text[:u.offset], " \t")

	return lex.HasPrefixFold(f.text[u.offset:], u.name) && !strings.HasSuffix(before, ".")
}

// attributeSpans are the byte ranges of a script component's attributes, its
// properties', whose `name=` sets no variable, and of its `static { … }`, which
// sets the static scope.
func attributeSpans(fc *FileContext) [][2]int {
	var out [][2]int

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		toks := fc.tokens.of(r.Text)

		for i := 0; i < len(toks); i++ {
			prev, next := tokAt(toks, i-1), tokAt(toks, i+1)
			if toks[i].Kind != parser.TokIdent || prev.Kind == parser.TokDot {
				continue
			}

			end := i

			switch strings.ToLower(toks[i].Value) {
			case "component", "interface":
				if len(out) == 0 {
					end = nextOfKind(toks, i, parser.TokLBrace)
				}
			case "static":
				if next.Kind == parser.TokLBrace {
					end = blockEnd(toks, i+1)
				}
			case "property":
				if i == 0 || prev.Kind == parser.TokSemicolon || prev.Kind == parser.TokLBrace || prev.Kind == parser.TokRBrace {
					end = nextOfKind(toks, i, parser.TokSemicolon)
				}
			}

			if end > i {
				out = append(out, [2]int{r.Offset + toks[i].Offset, r.Offset + toks[end].Offset})
				i = end
			}
		}
	}

	return out
}

// nextOfKind is the index of the first token of kind from i on, or i.
func nextOfKind(toks []parser.Token, i int, kind parser.TokenKind) int {
	for j := i; j < len(toks); j++ {
		if toks[j].Kind == kind {
			return j
		}
	}

	return i
}

// blockEnd is the index of the `}` that closes the `{` at i, or i.
func blockEnd(toks []parser.Token, i int) int {
	depth := 0

	for j := i; j < len(toks); j++ {
		switch toks[j].Kind {
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			depth--
			if depth == 0 {
				return j
			}
		default:
		}
	}

	return i
}

// use files the use u, in what a reads, when it is known which scope it has.
// The order is the one the engine looks a name up in.
func (f *unscopedFinder) use(u identUse, a *funcScopeAnalysis, write bool) {
	low := strings.ToLower(u.name)
	_, declared := a.vars[low]
	local := declared || a.localAssign[low]

	switch {
	case a.catchVars[low], f.loops.over(u.offset, low): // `rs.id` is the column written out
	case local && a.params[low]: // either: ARG_VAR_CONFLICT's
	case local:
		if !write {
			f.add(u, a, unscopedLocal, "local")
		}
	case a.params[low], a.argAssign[low]:
		f.add(u, a, unscopedArgument, "arguments")
	case a.localModeModern:
	default:
		query, known := f.loops.query(u.offset, low)

		switch {
		case query == "" || !known && write:
			if f.shared[low] {
				f.add(u, a, unscopedVariable, "variables")
			}
		case write:
		case known || f.onlyAColumn(u, low, a):
			f.add(u, a, unscopedColumn, query)
		}
	}
}

// onlyAColumn reports whether the read u, in a query loop whose columns are not
// known, can be nothing but one: nothing else in sight sets the name, and it is
// not read as a struct is.
func (f *unscopedFinder) onlyAColumn(u identUse, low string, a *funcScopeAnalysis) bool {
	if f.shared[low] || f.other[low] || slices.ContainsFunc(a.bareWrites, func(w identUse) bool { return strings.EqualFold(w.name, low) }) {
		return false
	}

	rest := f.text[lex.SkipSpace(f.text, u.offset+len(u.name)):]

	return rest == "" || strings.IndexByte(".[(", rest[0]) < 0
}

func (f *unscopedFinder) add(u identUse, a *funcScopeAnalysis, code, scope string) {
	f.out = append(f.out, unscopedUse{identUse: u, code: code, scope: scope, funcName: a.funcName})
}

// firstOfEach is uses, in order, without the later ones of a name in the same
// function and scope.
func firstOfEach(uses []unscopedUse) []unscopedUse {
	seen := map[unscopedUse]bool{}

	return slices.DeleteFunc(uses, func(u unscopedUse) bool {
		u.name, u.offset = strings.ToLower(u.name), 0
		again := seen[u]
		seen[u] = true

		return again
	})
}

// over reports whether a loop around offset is over the query called name.
func (qs queryLoopSet) over(offset int, name string) bool {
	return slices.ContainsFunc(qs, func(q queryLoop) bool {
		return offset >= q.span[0] && offset < q.span[1] && strings.EqualFold(q.query, name)
	})
}

// query is the query a read of name at offset may be a column of, "" for none,
// and whether its columns are known, so that it is one. The innermost loop's
// comes first.
func (qs queryLoopSet) query(offset int, name string) (query string, known bool) {
	start := -1

	for i := range qs {
		q := &qs[i]
		if offset < q.span[0] || offset >= q.span[1] || q.span[0] <= start || !isDottedName(q.query) {
			continue
		}

		if is := q.columns[name] || queryLoopProperties[name]; is || q.columns == nil {
			start, query, known = q.span[0], q.query, is
		}
	}

	return query, known
}

// isDottedName reports whether s is a name, `rs` or `local.rs`.
func isDottedName(s string) bool {
	for i := range len(s) {
		if !lex.IsIdent(s[i]) && s[i] != '.' {
			return false
		}
	}

	return s != ""
}

// readQueryBodies returns the reads in the #...# of queries and mails, which
// are evaluated without a <cfoutput>.
func readQueryBodies(fc *FileContext) []identUse {
	a := &funcScopeAnalysis{
		tokens:      &fc.tokens,
		params:      map[string]bool{},
		vars:        map[string]int{},
		localAssign: map[string]bool{},
		argAssign:   map[string]bool{},
		catchVars:   map[string]bool{},
		argScoped:   map[string]bool{},
	}

	text := fc.BlankedText()
	open := -1

	for _, tag := range fc.Tags("cfquery", "cfmail") {
		if !tag.Close {
			open = tag.End
		} else if open >= 0 {
			scanHashExprsInRange(text[open:tag.Start], open, a)
			open = -1
		}
	}

	return a.bareReads
}
