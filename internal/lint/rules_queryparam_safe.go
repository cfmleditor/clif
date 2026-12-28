package lint

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// safeVarAnalyzer decides whether a variable interpolated into SQL can only
// hold a value the code wrote itself, so CFQUERYPARAM_REQ and QUERYPARAM_REQ
// need not ask for a <cfqueryparam>. A variable qualifies when every write to
// it in its scope is safe:
//
//   - a string literal with no interpolation, a number, true or false, chr(n);
//   - a concatenation (&) or arithmetic (+ - * / %) of those and of other
//     variables that qualify (judged together, so `delim = delim & ","` does);
//   - ++, --, or an arithmetic compound assignment (+=, -=, *=, /=), whose
//     result is a number or an error, never text;
//   - the index of a <cfloop from= to=>, which is always a number.
//
// Anything else rules it out: a function parameter, a loop over a list, array,
// query or collection, any other tag attribute naming it (cfparam, cfquery
// name, returnvariable, ...), for-in, a member or index write (x.y = , x[1] =),
// setVariable, or an assignment the analysis cannot read. The analysis is
// flow-insensitive: it looks at every write in the scope, not just the ones
// before the query.
//
// The scope is the enclosing function for a local variable (var-declared,
// local.-scoped, or any write under localmode="modern"). A variables-scope
// name is judged across the whole file, and only in a .cfc that includes no
// other template, since a template including this one, or included by it,
// can write the same variables scope unseen.
type safeVarAnalyzer struct {
	fc     *FileContext
	result map[safeVarKey]bool

	// trusted, when set, reports whether a call (at a file offset) is a
	// QueryParamChecker.trustedFunctions call; a variable assigned one is safe.
	trusted func(expr string, off int) bool

	loopsOnce bool
	loops     []cfloopSpan

	// closed caches variablesScopeClosed, which scans the whole file.
	closedOnce, closed bool

	// sqlOnce/sqlSpans cache <cfquery> body spans for the whole file from fc.Tags.
	sqlOnce  bool
	sqlSpans [][2]int

	// cfTagOnce/cfTagSpans cache <cf...>/<\/cf...> angle-bracket spans for the whole file.
	cfTagOnce  bool
	cfTagSpans [][2]int

	// occ holds each scope's occurrences of a name, found by a pattern
	// compiled for that name: a name is looked at again from every query
	// that uses it and every variable assigned from it.
	occ map[occKey][][]int
}

type occKey struct {
	base, end int
	name      string
}

// cfloopSpan is one <cfloop>...</cfloop> in the file: the variable it binds
// (index=, or item=), what it iterates, and its body's bounds.
type cfloopSpan struct {
	index              string
	numeric            bool   // from= / to=: the index is a number
	list               string // list=, when that is what it iterates
	hasList            bool
	other              bool // array=, query=, collection=, file=, ...: values from elsewhere
	openStart          int
	bodyStart, bodyEnd int
}

type safeVarKey struct {
	fn   int // function span index, or -1 for the whole file
	name string
}

func newSafeVarAnalyzer(fc *FileContext) *safeVarAnalyzer {
	return &safeVarAnalyzer{fc: fc, result: make(map[safeVarKey]bool), occ: make(map[occKey][][]int)}
}

// parseScopedVarExpr matches `^(?:(local|variables)\s*\.\s*)?([a-z_][a-z0-9_]*)$`
// case-insensitively, returning the lowercased scope (or "") and name.
func parseScopedVarExpr(s string) (scope, name string, ok bool) {
	end1, ok := lex.ScanWord(s, 0)
	if !ok {
		return "", "", false
	}

	if end1 == len(s) {
		return "", strings.ToLower(s), true
	}

	first := strings.ToLower(s[:end1])
	if first != "local" && first != "variables" {
		return "", "", false
	}

	i := lex.SkipRegexpSpace(s, end1)
	if i >= len(s) || s[i] != '.' {
		return "", "", false
	}

	i = lex.SkipRegexpSpace(s, i+1)

	end2, ok := lex.ScanWord(s, i)
	if !ok || end2 != len(s) {
		return "", "", false
	}

	return first, strings.ToLower(s[i:end2]), true
}

// safe reports whether the interpolated expression expr, at file offset off,
// is a variable that can only hold values the code wrote itself.
func (a *safeVarAnalyzer) safe(expr string, off int) bool { return a.safeAt(expr, off, 0) }

// maxLoopSourceDepth bounds how far a list loop's source is followed (a list
// built from a variable that is itself a list loop's item, ...).
const maxLoopSourceDepth = 4

func (a *safeVarAnalyzer) safeAt(expr string, off, depth int) bool {
	prefix, name, ok := parseScopedVarExpr(strings.TrimSpace(expr))
	if !ok {
		return false
	}

	if prefix == "" && a.inSafeLoop(name, off, depth) {
		return true
	}

	fn := a.enclosingFunction(off)

	var (
		scopeStart, scopeEnd int
		key                  safeVarKey
	)

	// Comments blanked: a commented-out assignment is not one.
	src := a.fc.BlankedText()

	if fn >= 0 && prefix != "variables" && a.isLocal(fn, name, prefix) {
		span := a.fc.ParseResult().FunctionSpans()[fn]
		scopeStart, scopeEnd = span.Body, span.BodyEnd
		key = safeVarKey{fn: fn, name: name}
	} else {
		if prefix == "local" || !a.variablesScopeClosed() {
			return false
		}

		if fn >= 0 && prefix == "" && a.fc.functionScopes()[fn].params[name] {
			// A bare name that is a parameter reads the argument.
			return false
		}

		scopeStart, scopeEnd = 0, len(src)
		key = safeVarKey{fn: -1, name: name}
	}

	if v, ok := a.result[key]; ok {
		return v
	}

	sc := &safeVarScope{text: src[scopeStart:scopeEnd], local: key.fn >= 0, base: scopeStart, trusted: a.trusted, occ: a.occ, analyzer: a}
	v := sc.safeName(name, map[string]bool{})
	a.result[key] = v

	return v
}

// inSafeLoop reports whether a read of name at off is bound by the innermost
// <cfloop> around it that binds name, and that loop can only give it values
// the code wrote: a from=/to= counter, or an item of a list= that is a literal
// ("a,b,c") or a single #variable# that is itself safe. Its body must also
// write name only safely. Whatever else the function does with the name (a
// loop elsewhere reusing `i` over input, say), here it holds one of those.
func (a *safeVarAnalyzer) inSafeLoop(name string, off, depth int) bool {
	var inner *cfloopSpan

	loops := a.cfloops()
	for i := range loops {
		lp := &loops[i]
		if lp.index != name || off < lp.bodyStart || off >= lp.bodyEnd {
			continue
		}

		if inner == nil || lp.bodyEnd-lp.bodyStart < inner.bodyEnd-inner.bodyStart {
			inner = lp
		}
	}

	if inner == nil || !a.loopSourceSafe(inner, depth) {
		return false
	}

	src := a.fc.BlankedText()
	sc := &safeVarScope{text: src[inner.bodyStart:inner.bodyEnd], local: true, base: inner.bodyStart, trusted: a.trusted, occ: a.occ, analyzer: a}
	ok, _ := sc.writesSafe(name, map[string]bool{name: true})

	return ok
}

// singleHashExpr extracts `expr` from `^\s*#([^#]+)#\s*$`.
func singleHashExpr(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 3 || s[0] != '#' || s[len(s)-1] != '#' {
		return "", false
	}

	inner := s[1 : len(s)-1]
	if strings.IndexByte(inner, '#') >= 0 {
		return "", false
	}

	return inner, true
}

// loopSourceSafe reports whether every value lp binds is one the code wrote.
func (a *safeVarAnalyzer) loopSourceSafe(lp *cfloopSpan, depth int) bool {
	switch {
	case lp.other:
		return false
	case lp.numeric:
		return true
	case !lp.hasList:
		return false
	}

	if !strings.Contains(strings.ReplaceAll(lp.list, "##", ""), "#") {
		return true // a literal list
	}

	inner, ok := singleHashExpr(lp.list)

	return ok && depth < maxLoopSourceDepth && a.safeAt(inner, lp.openStart, depth+1)
}

// cfloops lists the file's <cfloop> blocks, pairing each opening tag with its
// closing one.
func (a *safeVarAnalyzer) cfloops() []cfloopSpan {
	if a.loopsOnce {
		return a.loops
	}

	a.loopsOnce = true

	var stack []cfloopSpan

	for _, tag := range a.fc.Tags("cfloop") {
		if !tag.Close {
			if strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>") {
				continue
			}

			idx, ok := tag.Attr("index")
			if !ok {
				idx, _ = tag.Attr("item")
			}

			_, from := tag.Attr("from")
			list, hasList := tag.Attr("list")

			other := false

			for _, attr := range []string{"array", "query", "collection", "file", "characters", "condition"} {
				if _, ok := tag.Attr(attr); ok {
					other = true
				}
			}

			stack = append(stack, cfloopSpan{
				index:     strings.ToLower(strings.TrimSpace(idx)),
				numeric:   from,
				list:      list,
				hasList:   hasList,
				other:     other,
				openStart: tag.Start,
				bodyStart: tag.End,
			})

			continue
		}

		if len(stack) == 0 {
			continue
		}

		lp := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		lp.bodyEnd = tag.Start
		a.loops = append(a.loops, lp)
	}

	return a.loops
}

// enclosingFunction returns the index of the innermost function whose body
// holds off, or -1.
func (a *safeVarAnalyzer) enclosingFunction(off int) int {
	best, bestLen := -1, 0

	spans := a.fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]
		if sp.Body < 0 || off < sp.Body || off >= sp.BodyEnd {
			continue
		}

		if l := sp.BodyEnd - sp.Body; best < 0 || l < bestLen {
			best, bestLen = i, l
		}
	}

	return best
}

// isLocal reports whether name, read with prefix in function fn, is the
// function's local variable.
func (a *safeVarAnalyzer) isLocal(fn int, name, prefix string) bool {
	fs := a.fc.functionScopes()[fn]
	if prefix == "" && fs.params[name] {
		return false
	}

	if prefix == "local" {
		return true
	}

	if _, ok := fs.vars[name]; ok {
		return true
	}

	return fs.localAssign[name] || fs.localModeModern
}

// variablesScopeClosed reports whether this file's variables scope can be
// judged from the file alone: a component that includes no template.
func (a *safeVarAnalyzer) variablesScopeClosed() bool {
	if !a.closedOnce {
		a.closedOnce = true
		a.closed = a.scopeClosed()
	}

	return a.closed
}

func (a *safeVarAnalyzer) scopeClosed() bool {
	if !strings.EqualFold(filepath.Ext(a.fc.Path), ".cfc") {
		return false
	}

	src := a.fc.Text()

	return parser.IndexFold(src, "cfinclude") < 0 && !hasScriptInclude(src)
}

// hasScriptInclude reports whether src contains a script `include "..."` /
// `include '...'` / `include(...)` statement.
func hasScriptInclude(src string) bool {
	for pos := 0; pos < len(src); {
		i := parser.IndexFoldFrom(src, "include", pos)
		if i < 0 {
			return false
		}

		pos = i + 1
		if i > 0 {
			c := src[i-1]
			if c != ';' && c != '{' && c != '}' && !lex.IsRegexpSpace(c) {
				continue
			}
		}

		j := lex.SkipRegexpSpace(src, i+len("include"))
		if j < len(src) && (src[j] == '"' || src[j] == '\'' || src[j] == '(') {
			return true
		}
	}

	return false
}

// safeVarScope judges the writes to variables within one scope's text.
type safeVarScope struct {
	text  string
	local bool
	// base is text's offset in the file; trusted is safeVarAnalyzer.trusted.
	base     int
	trusted  func(expr string, off int) bool
	analyzer *safeVarAnalyzer

	sqlOnce bool
	sql     [][2]int // <cfquery> bodies: SQL text, where nothing is written

	occ map[occKey][][]int // safeVarAnalyzer.occ; nil caches nothing
}

// sqlBodySpans returns all <cfquery>...</cfquery> body spans in the file,
// computed once from fc.Tags("cfquery").
func (a *safeVarAnalyzer) sqlBodySpans() [][2]int {
	if !a.sqlOnce {
		a.sqlOnce = true
		open := -1

		for _, tag := range a.fc.Tags("cfquery") {
			if !tag.Close {
				open = tag.End

				continue
			}

			if open >= 0 && tag.Start > open {
				a.sqlSpans = append(a.sqlSpans, [2]int{open, tag.Start})
			}

			open = -1
		}
	}

	return a.sqlSpans
}

// cfTagAngleSpans returns sorted, non-overlapping [start, end) file-offset
// spans where the most recent '<' or '>' before pos is a '<cf' or '</cf'.
func (a *safeVarAnalyzer) cfTagAngleSpans() [][2]int {
	if !a.cfTagOnce {
		a.cfTagOnce = true
		a.cfTagSpans = cfTagSpansOf(a.fc.Tags())
	}

	return a.cfTagSpans
}

// cfTagSpansOf is where each tag's text lies, from after its '<' to after its
// '>', as the parser ends a tag: a '>' in a quoted value is the value's.
func cfTagSpansOf(tags []parser.CFTag) [][2]int {
	spans := make([][2]int, len(tags))
	for i := range tags {
		spans[i] = [2]int{tags[i].Start + 1, tags[i].End}
	}

	return spans
}

func inSpanSet(spans [][2]int, pos int) (int, bool) {
	i := sort.Search(len(spans), func(k int) bool { return spans[k][1] > pos })
	if i < len(spans) && pos >= spans[i][0] {
		return spans[i][0], true
	}

	return 0, false
}

// occurrences returns where name occurs as a word in the scope's text.
func (s *safeVarScope) occurrences(name string) [][]int {
	k := occKey{base: s.base, end: s.base + len(s.text), name: name}
	if locs, ok := s.occ[k]; ok {
		return locs
	}

	locs := lex.WordOccurrences(s.text, name)
	if s.occ != nil {
		s.occ[k] = locs
	}

	return locs
}

// inSQLText reports whether pos is in a <cfquery> body's SQL text, outside
// any tag in it.
func (s *safeVarScope) inSQLText(pos int) bool {
	if s.analyzer != nil {
		if _, ok := inSpanSet(s.analyzer.sqlBodySpans(), s.base+pos); ok {
			return !s.inCFTag(pos)
		}

		return false
	}

	if !s.sqlOnce {
		s.sqlOnce = true
		open := -1

		for _, tag := range parser.CFTags(s.text, "cfquery") {
			if !tag.Close {
				open = tag.End

				continue
			}

			if open >= 0 && tag.Start > open {
				s.sql = append(s.sql, [2]int{open, tag.Start})
			}

			open = -1
		}
	}

	if _, ok := inSpanSet(s.sql, pos); ok {
		return !s.inCFTag(pos)
	}

	return false
}

// inCFTag reports whether pos is inside a CFML tag's angle brackets.
func (s *safeVarScope) inCFTag(pos int) bool {
	if s.analyzer != nil {
		start, ok := inSpanSet(s.analyzer.cfTagAngleSpans(), s.base+pos)

		return ok && start > s.base
	}

	return inCFTag(s.text, pos)
}

// inCFTag reports whether offset pos of t lies inside a CF tag.
func inCFTag(t string, pos int) bool {
	_, ok := inSpanSet(cfTagSpansOf(parser.CFTags(t)), pos)

	return ok
}

// safeName reports whether every write to name in the scope is safe,
// assuming the names in assumed are (the greatest fixpoint, so a variable
// built from itself, `d = d & ","`, qualifies when nothing else rules it out).
func (s *safeVarScope) safeName(name string, assumed map[string]bool) bool {
	if assumed[name] {
		return true
	}

	assumed[name] = true

	ok, writes := s.writesSafe(name, assumed)

	return ok && writes > 0
}

// writesSafe reports whether every write to name in the scope is safe, given
// assumed, and how many writes there are.
func (s *safeVarScope) writesSafe(name string, assumed map[string]bool) (ok bool, writes int) {
	for _, loc := range s.occurrences(name) {
		if s.inSQLText(loc[0]) {
			continue
		}

		kind, rhs := s.classifyOccurrence(loc[0], loc[1])

		switch kind {
		case occRead:
			continue
		case occSafeWrite:
			writes++
		case occUnsafeWrite:
			return false, writes
		case occAssign:
			writes++

			if !s.safeExpr(rhs, assumed, 0, loc[0]) {
				return false, writes
			}
		}
	}

	return true, writes
}

type occKind int

const (
	occRead occKind = iota
	occSafeWrite
	occUnsafeWrite
	occAssign // a write whose value is the returned expression
)

// endsWithSetVariableOpen reports whether s ends with `setvariable ( ` (case-insensitive).
func endsWithSetVariableOpen(s string) bool {
	s = lex.TrimRightRegexpSpace(s)
	if !strings.HasSuffix(s, "(") {
		return false
	}

	s = lex.TrimRightRegexpSpace(s[:len(s)-1])

	const kw = "setvariable"

	return len(s) >= len(kw) && strings.EqualFold(s[len(s)-len(kw):], kw)
}

// trailingAttrName returns the attribute name in `... name = ` at the end of s.
func trailingAttrName(s string) (string, bool) {
	s = lex.TrimRightRegexpSpace(s)
	if !strings.HasSuffix(s, "=") {
		return "", false
	}

	s = lex.TrimRightRegexpSpace(s[:len(s)-1])
	end := len(s)

	start := end
	for start > 0 && lex.IsWord(s[start-1]) {
		start--
	}

	// Match ([a-z_][a-z0-9_]*): skip any leading digits.
	for start < end && s[start] >= '0' && s[start] <= '9' {
		start++
	}

	if start == end {
		return "", false
	}

	return strings.ToLower(s[start:end]), true
}

// hasCFLoopFromAttr reports whether tag contains `\bfrom\s*=` (case-insensitive).
func hasCFLoopFromAttr(tag string) bool {
	for pos := 0; pos < len(tag); {
		i := parser.IndexFoldFrom(tag, "from", pos)
		if i < 0 {
			return false
		}

		pos = i + 1
		if !lex.AtWordBoundary(tag, i) {
			continue
		}

		j := lex.SkipRegexpSpace(tag, i+len("from"))
		if j < len(tag) && tag[j] == '=' {
			return true
		}
	}

	return false
}

// hasMemberWritePrefix reports whether s starts with one or more `.ident` or
// `[...]` member accesses followed by a non-equality assignment operator.
func hasMemberWritePrefix(s string) bool {
	i := 0
	segments := 0

	for {
		j := lex.SkipRegexpSpace(s, i)
		if j < len(s) && s[j] == '.' {
			k := lex.SkipRegexpSpace(s, j+1)

			end, ok := lex.ScanWord(s, k)
			if !ok {
				break
			}

			i = end
			segments++

			continue
		}

		if j < len(s) && s[j] == '[' {
			rel := strings.IndexByte(s[j+1:], ']')
			if rel < 0 {
				break
			}

			i = j + 1 + rel + 1
			segments++

			continue
		}

		break
	}

	if segments == 0 {
		return false
	}

	i = lex.SkipRegexpSpace(s, i)
	if i < len(s) {
		switch s[i] {
		case '&', '+', '-', '*', '/':
			i++
		}
	}

	return i < len(s) && s[i] == '=' && (i+1 == len(s) || s[i+1] != '=')
}

// hasForInPrefix reports whether s starts with `\s+in\b` (case-insensitive).
func hasForInPrefix(s string) bool {
	if s == "" || !lex.IsRegexpSpace(s[0]) {
		return false
	}

	i := lex.SkipRegexpSpace(s, 0)
	_, ok := lex.MatchWordFoldAt(s, i, "in")

	return ok
}

// classifyOccurrence classifies the occurrence of a name at text[start:end].
func (s *safeVarScope) classifyOccurrence(start, end int) (occKind, string) {
	t := s.text
	before := strings.TrimRight(t[:start], " \t")

	// Qualified by something: local./variables./arguments. write the
	// variable (or shadow it); any other qualifier is another struct's key.
	if strings.HasSuffix(before, ".") {
		q := strings.TrimRight(before[:len(before)-1], " \t")
		word := trailingWord(q)

		switch strings.ToLower(word) {
		case "local", "variables", "arguments":
		default:
			return occRead, ""
		}
	}

	// Inside quotes: a tag attribute or a string naming the variable.
	if start > 0 && (t[start-1] == '"' || t[start-1] == '\'') && end < len(t) && t[end] == t[start-1] {
		lead := t[:start-1]

		if endsWithSetVariableOpen(lead) {
			return occUnsafeWrite, ""
		}

		attr, ok := trailingAttrName(lead)
		if !ok {
			return occRead, ""
		}

		if attr == "index" {
			if tag, ok := enclosingCFLoopTag(t, start); ok && hasCFLoopFromAttr(tag) {
				return occSafeWrite, ""
			}
		}

		// Any other attribute naming it may bind it (cfparam name,
		// cfquery name, returnvariable, a list loop's index, ...).
		return occUnsafeWrite, ""
	}

	after := t[end:]

	if hasMemberWritePrefix(after) {
		return occUnsafeWrite, ""
	}

	if hasForInPrefix(after) {
		return occUnsafeWrite, ""
	}

	rest := strings.TrimLeft(after, " \t\r\n")
	inTag := s.inCFTag(start)

	switch {
	case strings.HasPrefix(rest, "++"), strings.HasPrefix(rest, "--"):
		return occSafeWrite, ""
	case strings.HasPrefix(rest, "+="), strings.HasPrefix(rest, "-="),
		strings.HasPrefix(rest, "*="), strings.HasPrefix(rest, "/="):
		return occSafeWrite, ""
	case strings.HasPrefix(rest, "&="):
		return occAssign, rhsAt(rest[2:], inTag)
	case strings.HasPrefix(rest, "=="):
		return occRead, ""
	case strings.HasPrefix(rest, "="):
		return occAssign, rhsAt(rest[1:], inTag)
	}

	return occRead, ""
}

func trailingWord(s string) string {
	i := len(s)
	for i > 0 && lex.IsWord(s[i-1]) {
		i--
	}

	return s[i:]
}

// enclosingCFLoopTag returns the text of the <cfloop ...> tag holding pos.
func enclosingCFLoopTag(t string, pos int) (string, bool) {
	lt := strings.LastIndexByte(t[:pos], '<')
	if lt < 0 || !lex.HasPrefixFold(t[lt:], "<cfloop") {
		return "", false
	}

	end := skipTag(t, lt)
	if end <= pos {
		return "", false
	}

	return t[lt:end], true
}

// rhsAt returns the assigned expression starting at s: up to a top-level
// `;`, `,`, a `)`/`]`/`}` closing an enclosing group, a line end that no
// operator continues, or, inTag, the tag's closing `>`. Outside a tag a `>`
// is a comparison operator, left in the expression for safeExpr to reject.
func rhsAt(s string, inTag bool) string {
	depth := 0

	for i := 0; i < len(s); i++ {
		if next := parser.SkipOpaque(s, i); next < 0 {
			return s // unbalanced: let the caller reject it
		} else if next > i {
			i = next - 1

			continue
		}

		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return s[:i]
			}

			depth--
		case ';', ',':
			if depth == 0 {
				return s[:i]
			}
		case '>':
			if inTag && depth == 0 {
				return strings.TrimSuffix(strings.TrimRight(s[:i], " \t"), "/")
			}
		case '\n':
			if depth == 0 && !continuesOnNextLine(s[:i], s[i+1:]) {
				return s[:i]
			}
		}
	}

	return s
}

func continuesOnNextLine(head, tail string) bool {
	h := strings.TrimRight(head, " \t\r")
	if h == "" {
		return true
	}

	if strings.ContainsRune("&+-*/(,", rune(h[len(h)-1])) {
		return true
	}

	n := strings.TrimLeft(tail, " \t\r\n")

	return n != "" && strings.ContainsRune("&+-*/.?:", rune(n[0]))
}

// isNumLiteral reports whether s matches `^\d+(?:\.\d+)?$`.
func isNumLiteral(s string) bool {
	if s == "" {
		return false
	}

	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}

	if i == 0 {
		return false
	}

	if i == len(s) {
		return true
	}

	if s[i] != '.' {
		return false
	}

	j := i + 1
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}

	return j > i+1 && j == len(s)
}

// isChrCall reports whether s matches `(?i)^chr\s*\(\s*\d+\s*\)$`.
func isChrCall(s string) bool {
	if !lex.HasPrefixFold(s, "chr") {
		return false
	}

	i := lex.SkipRegexpSpace(s, 3)
	if i >= len(s) || s[i] != '(' {
		return false
	}

	i = lex.SkipRegexpSpace(s, i+1)

	d := i
	for d < len(s) && s[d] >= '0' && s[d] <= '9' {
		d++
	}

	if d == i {
		return false
	}

	i = lex.SkipRegexpSpace(s, d)

	return i+1 == len(s) && s[i] == ')'
}

// safeExpr reports whether expr evaluates to a value built only from
// literals and safe variables.
//
// at is where the assignment is, relative to the scope, so a trusted call in
// it is typed at that line.
func (s *safeVarScope) safeExpr(expr string, assumed map[string]bool, depth, at int) bool {
	if depth > 8 {
		return false
	}

	operands, ok := splitOperands(strings.TrimSpace(expr))
	if !ok || len(operands) == 0 {
		return false
	}

	for i, op := range operands {
		op = codeText(op)

		switch {
		case op == "" && i == 0:
			// Unary minus or plus.
		case op == "":
			return false
		case len(op) >= 2 && (op[0] == '"' || op[0] == '\'') && parser.CFMLStringEnd(op, 0) == len(op):
			if strings.Contains(strings.ReplaceAll(op, "##", ""), "#") {
				return false
			}
		case isNumLiteral(op), strings.EqualFold(op, "true"), strings.EqualFold(op, "false"):
		case isChrCall(op):
		case op[0] == '(' && op[len(op)-1] == ')':
			if !s.safeExpr(op[1:len(op)-1], assumed, depth+1, at) {
				return false
			}
		default:
			scope, name, ok := parseScopedVarExpr(op)
			if !ok {
				if safeBuiltinValue(op) || (s.trusted != nil && s.trusted(op, s.base+at)) {
					continue
				}

				return false
			}

			// A local scope judges its own variables; a variables.-qualified
			// operand there is another variable it cannot see all of.
			if s.local && scope == "variables" {
				return false
			}

			if !s.safeName(name, assumed) {
				return false
			}
		}
	}

	return true
}

// splitOperands splits expr at top-level & + - * / % operators. ok is false
// when quotes or brackets do not balance.
func splitOperands(expr string) ([]string, bool) {
	var (
		out   []string
		depth int
		last  int
	)

	for i := 0; i < len(expr); i++ {
		if next := parser.SkipOpaque(expr, i); next < 0 {
			return nil, false
		} else if next > i {
			i = next - 1

			continue
		}

		switch expr[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
			if depth < 0 {
				return nil, false
			}
		case '&', '+', '-', '*', '/', '%':
			if depth == 0 {
				out = append(out, expr[last:i])
				last = i + 1
			}
		}
	}

	if depth != 0 {
		return nil, false
	}

	return append(out, expr[last:]), true
}

// valueBuiltins are built-in functions whose result is a number, a date or a
// boolean whatever their arguments: interpolated, they cannot carry text.
var valueBuiltins = map[string]bool{
	"abs": true, "arraylen": true, "ceiling": true, "compare": true, "comparenocase": true,
	"createdate": true, "createdatetime": true, "createodbcdate": true, "createodbcdatetime": true,
	"createodbctime": true, "createtime": true, "createtimespan": true, "dateadd": true,
	"datecompare": true, "datediff": true, "datepart": true, "day": true, "dayofweek": true,
	"dayofyear": true, "daysinmonth": true, "daysinyear": true, "find": true, "findnocase": true,
	"fix": true, "gettickcount": true, "hour": true, "int": true, "isnumeric": true, "len": true,
	"listfind": true, "listfindnocase": true, "listlen": true, "minute": true, "month": true,
	"now": true, "parsedatetime": true, "quarter": true, "rand": true, "randrange": true,
	"round": true, "second": true, "sgn": true, "structcount": true, "val": true, "week": true,
	"year": true,
}

// maskBuiltins are formatting functions that copy their mask's other
// characters into the result: safe only with a literal mask, keyed by the
// mask's argument position (absent, the default mask applies).
var maskBuiltins = map[string]int{
	"dateformat": 1, "datetimeformat": 1, "lsdateformat": 1, "lsdatetimeformat": 1,
	"lsnumberformat": 1, "lstimeformat": 1, "numberformat": 1, "timeformat": 1,
}

// isQueryCountExpr reports whether expr matches
// `(?i)^[a-z_]\w*\s*\.\s*(?:recordcount|currentrow)$`.
func isQueryCountExpr(expr string) bool {
	end, ok := lex.ScanWord(expr, 0)
	if !ok {
		return false
	}

	i := lex.SkipRegexpSpace(expr, end)
	if i >= len(expr) || expr[i] != '.' {
		return false
	}

	rest := expr[lex.SkipRegexpSpace(expr, i+1):]

	return strings.EqualFold(rest, "recordcount") || strings.EqualFold(rest, "currentrow")
}

// parseBuiltinCallHead matches `^([A-Za-z_]\w*)\s*\(` and returns the
// lowercased function name and offset of `(`.
func parseBuiltinCallHead(expr string) (string, int, bool) {
	end, ok := lex.ScanWord(expr, 0)
	if !ok {
		return "", 0, false
	}

	lparen := lex.SkipRegexpSpace(expr, end)
	if lparen >= len(expr) || expr[lparen] != '(' {
		return "", 0, false
	}

	return strings.ToLower(expr[:end]), lparen, true
}

// safeBuiltinValue reports whether expr is a call to a built-in that can only
// produce a number, a date or a boolean (or a formatted one, with a literal
// mask), or a query's recordCount / currentRow.
func safeBuiltinValue(expr string) bool {
	expr = strings.TrimSpace(expr)

	if isQueryCountExpr(expr) {
		return true
	}

	name, lparen, ok := parseBuiltinCallHead(expr)
	if !ok || !closesAtEnd(expr, lparen) {
		return false
	}

	if valueBuiltins[name] {
		return true
	}

	pos, ok := maskBuiltins[name]
	if !ok {
		return false
	}

	args := splitArgs(expr[lparen+1 : len(expr)-1])
	if len(args) <= pos {
		return true
	}

	mask := strings.TrimSpace(args[pos])

	return len(mask) >= 2 && (mask[0] == '"' || mask[0] == '\'') && parser.CFMLStringEnd(mask, 0) == len(mask) &&
		!strings.Contains(strings.ReplaceAll(mask, "##", ""), "#")
}

// splitArgs is a call's arguments, each without the comments and space around
// it: one after a comment (`queryExecute( // note`) lost its name.
func splitArgs(s string) []string {
	out := splitAtCommas(s)
	for i := range out {
		out[i] = codeText(out[i])
	}

	return out
}

// codeText is s without the comments and space around it.
func codeText(s string) string {
	s = strings.TrimSpace(s[codeStart(s):])
	end := 0

	for i := 0; i < len(s); {
		next := parser.SkipOpaque(s, i)

		switch {
		case next < 0:
			// A string left open: the rest is in it. Reading on would look
			// for its end again from every quote after it.
			return s
		case next > i && (s[i] == '/' || s[i] == '<'):
		case next > i:
			end = next
		default:
			next = i + 1

			if !lex.IsRegexpSpace(s[i]) {
				end = next
			}
		}

		i = next
	}

	return s[:end]
}

// codeStart is where the comments and space s starts with end.
func codeStart(s string) int {
	for i := 0; i < len(s); {
		next := i + 1
		if !lex.IsRegexpSpace(s[i]) {
			if next = skipComment(s, i); next == i {
				return i
			}
		}

		i = next
	}

	return len(s)
}

// valueText is what a value says after the comments and space before it. What
// follows it is not looked for: a value may run to the end of a broken file,
// and there may be many.
func valueText(s string) string { return strings.TrimSpace(s[codeStart(s):]) }

// skipComment is where the comment opening at s[i] ends, or i.
func skipComment(s string, i int) int {
	if s[i] != '/' && s[i] != '<' {
		return i
	}

	return parser.SkipOpaque(s, i)
}

// splitAtCommas splits a call's argument text at top-level commas, as written.
func splitAtCommas(s string) []string {
	var (
		out   []string
		depth int
		last  int
	)

	for i := 0; i < len(s); {
		if next := parser.SkipOpaque(s, i); next > i {
			i = next

			continue
		}

		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[last:i])
				last = i + 1
			}
		}

		i++
	}

	if strings.TrimSpace(s[last:]) != "" || len(out) > 0 {
		out = append(out, s[last:])
	}

	return out
}
