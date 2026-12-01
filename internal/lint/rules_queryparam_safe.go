package lint

import (
	"path/filepath"
	"regexp"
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

var safeVarExprRe = regexp.MustCompile(`(?i)^(?:(local|variables)\s*\.\s*)?([a-z_][a-z0-9_]*)$`)

// safe reports whether the interpolated expression expr, at file offset off,
// is a variable that can only hold values the code wrote itself.
func (a *safeVarAnalyzer) safe(expr string, off int) bool { return a.safeAt(expr, off, 0) }

// maxLoopSourceDepth bounds how far a list loop's source is followed (a list
// built from a variable that is itself a list loop's item, ...).
const maxLoopSourceDepth = 4

func (a *safeVarAnalyzer) safeAt(expr string, off, depth int) bool {
	m := safeVarExprRe.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return false
	}

	prefix, name := strings.ToLower(m[1]), strings.ToLower(m[2])

	if prefix == "" && a.inSafeLoop(name, off, depth) {
		return true
	}

	fn := a.enclosingFunction(off)

	var (
		scopeStart, scopeEnd int
		key                  safeVarKey
	)

	src := a.fc.Text()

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

	sc := &safeVarScope{text: src[scopeStart:scopeEnd], local: key.fn >= 0, base: scopeStart, trusted: a.trusted, occ: a.occ}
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

	src := a.fc.Text()
	sc := &safeVarScope{text: src[inner.bodyStart:inner.bodyEnd], local: true, base: inner.bodyStart, trusted: a.trusted, occ: a.occ}
	ok, _ := sc.writesSafe(name, map[string]bool{name: true})

	return ok
}

var hashExprOnlyRe = regexp.MustCompile(`^\s*#([^#]+)#\s*$`)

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

	m := hashExprOnlyRe.FindStringSubmatch(lp.list)

	return m != nil && depth < maxLoopSourceDepth && a.safeAt(m[1], lp.openStart, depth+1)
}

// cfloops lists the file's <cfloop> blocks, pairing each opening tag with its
// closing one.
func (a *safeVarAnalyzer) cfloops() []cfloopSpan {
	if a.loopsOnce {
		return a.loops
	}

	a.loopsOnce = true

	var stack []cfloopSpan

	for _, tag := range parser.CFTags(a.fc.Text(), "cfloop") {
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

	return parser.IndexFold(src, "cfinclude") < 0 && !scriptIncludeRe.MatchString(src)
}

var scriptIncludeRe = regexp.MustCompile(`(?i)(?:^|[;{}\s])include\s*["'(]`)

// safeVarScope judges the writes to variables within one scope's text.
type safeVarScope struct {
	text  string
	local bool
	// base is text's offset in the file; trusted is safeVarAnalyzer.trusted.
	base    int
	trusted func(expr string, off int) bool

	sqlOnce bool
	sql     [][2]int // <cfquery> bodies: SQL text, where nothing is written

	occ map[occKey][][]int // safeVarAnalyzer.occ; nil caches nothing
}

// occurrences returns where name occurs as a word in the scope's text, and
// false when no pattern can be made for it.
func (s *safeVarScope) occurrences(name string) ([][]int, bool) {
	k := occKey{base: s.base, end: s.base + len(s.text), name: name}
	if locs, ok := s.occ[k]; ok {
		return locs, true
	}

	re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
	if err != nil {
		return nil, false
	}

	locs := re.FindAllStringIndex(s.text, -1)
	if s.occ != nil {
		s.occ[k] = locs
	}

	return locs, true
}

// inSQLText reports whether pos is in a <cfquery> body's SQL text, outside
// any tag in it.
func (s *safeVarScope) inSQLText(pos int) bool {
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

	for _, r := range s.sql {
		if pos >= r[0] && pos < r[1] {
			return !inCFTag(s.text, pos)
		}
	}

	return false
}

// inCFTag reports whether pos is inside a CFML tag's angle brackets.
func inCFTag(t string, pos int) bool {
	lt := strings.LastIndexByte(t[:pos], '<')
	if lt < 0 || lt < strings.LastIndexByte(t[:pos], '>') {
		return false
	}

	rest := t[lt+1:]

	return lex.HasPrefixFold(rest, "cf") || lex.HasPrefixFold(rest, "/cf")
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
	locs, ok := s.occurrences(name)
	if !ok {
		return false, 0
	}

	for _, loc := range locs {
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

var (
	attrBeforeRe     = regexp.MustCompile(`(?i)([a-z_][a-z0-9_]*)\s*=\s*$`)
	setVariableRe    = regexp.MustCompile(`(?i)setvariable\s*\(\s*$`)
	memberWriteRe    = regexp.MustCompile(`^(?:\s*\.\s*[A-Za-z_]\w*|\s*\[[^\]]*\])+\s*(?:[&+\-*/]?=)(?:[^=]|$)`)
	forInAfterRe     = regexp.MustCompile(`(?i)^\s+in\b`)
	cfloopFromAttrRe = regexp.MustCompile(`(?i)\bfrom\s*=`)
)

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

		if setVariableRe.MatchString(lead) {
			return occUnsafeWrite, ""
		}

		am := attrBeforeRe.FindStringSubmatch(lead)
		if am == nil {
			return occRead, ""
		}

		attr := strings.ToLower(am[1])
		if attr == "index" {
			if tag, ok := enclosingCFLoopTag(t, start); ok && cfloopFromAttrRe.MatchString(tag) {
				return occSafeWrite, ""
			}
		}

		// Any other attribute naming it may bind it (cfparam name,
		// cfquery name, returnvariable, a list loop's index, ...).
		return occUnsafeWrite, ""
	}

	after := t[end:]

	if memberWriteRe.MatchString(after) {
		return occUnsafeWrite, ""
	}

	if forInAfterRe.MatchString(after) {
		return occUnsafeWrite, ""
	}

	rest := strings.TrimLeft(after, " \t\r\n")
	inTag := inCFTag(t, start)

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
	for i > 0 && isIdentChar(s[i-1]) {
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
		c := s[i]

		switch c {
		case '"', '\'':
			j := skipQuoted(s, i)
			if j < 0 {
				return s // unbalanced: let the caller reject it
			}

			i = j - 1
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

// skipQuoted returns the index just past the string literal opened at s[i],
// or -1 when it does not close.
func skipQuoted(s string, i int) int {
	q := s[i]

	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			continue
		}

		if j+1 < len(s) && s[j+1] == q {
			j++

			continue
		}

		return j + 1
	}

	return -1
}

var (
	numLiteralRe = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
	chrCallRe    = regexp.MustCompile(`(?i)^chr\s*\(\s*\d+\s*\)$`)
	operandVarRe = regexp.MustCompile(`(?i)^(?:(local|variables)\s*\.\s*)?([a-z_][a-z0-9_]*)$`)
)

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
		op = strings.TrimSpace(op)

		switch {
		case op == "" && i == 0:
			// Unary minus or plus.
		case op == "":
			return false
		case len(op) >= 2 && (op[0] == '"' || op[0] == '\'') && skipQuoted(op, 0) == len(op):
			if strings.Contains(strings.ReplaceAll(op, "##", ""), "#") {
				return false
			}
		case numLiteralRe.MatchString(op), strings.EqualFold(op, "true"), strings.EqualFold(op, "false"):
		case chrCallRe.MatchString(op):
		case op[0] == '(' && op[len(op)-1] == ')':
			if !s.safeExpr(op[1:len(op)-1], assumed, depth+1, at) {
				return false
			}
		default:
			m := operandVarRe.FindStringSubmatch(op)
			if m == nil {
				if safeBuiltinValue(op) || (s.trusted != nil && s.trusted(op, s.base+at)) {
					continue
				}

				return false
			}

			// A local scope judges its own variables; a variables.-qualified
			// operand there is another variable it cannot see all of.
			if s.local && strings.EqualFold(m[1], "variables") {
				return false
			}

			if !s.safeName(strings.ToLower(m[2]), assumed) {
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
		switch c := expr[i]; c {
		case '"', '\'':
			j := skipQuoted(expr, i)
			if j < 0 {
				return nil, false
			}

			i = j - 1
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

var (
	builtinCallHeadRe = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\(`)
	queryCountRe      = regexp.MustCompile(`(?i)^[a-z_]\w*\s*\.\s*(?:recordcount|currentrow)$`)
)

// safeBuiltinValue reports whether expr is a call to a built-in that can only
// produce a number, a date or a boolean (or a formatted one, with a literal
// mask), or a query's recordCount / currentRow.
func safeBuiltinValue(expr string) bool {
	expr = strings.TrimSpace(expr)

	if queryCountRe.MatchString(expr) {
		return true
	}

	m := builtinCallHeadRe.FindStringSubmatchIndex(expr)
	if m == nil || !closesAtEnd(expr, m[1]-1) {
		return false
	}

	name := strings.ToLower(expr[m[2]:m[3]])
	if valueBuiltins[name] {
		return true
	}

	pos, ok := maskBuiltins[name]
	if !ok {
		return false
	}

	args := splitArgs(expr[m[1] : len(expr)-1])
	if len(args) <= pos {
		return true
	}

	mask := strings.TrimSpace(args[pos])

	return len(mask) >= 2 && (mask[0] == '"' || mask[0] == '\'') && skipQuoted(mask, 0) == len(mask) &&
		!strings.Contains(strings.ReplaceAll(mask, "##", ""), "#")
}

// splitArgs splits a call's argument text at top-level commas.
func splitArgs(s string) []string {
	var (
		out   []string
		depth int
		last  int
	)

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			if j := skipQuoted(s, i); j > 0 {
				i = j - 1
			}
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
	}

	if strings.TrimSpace(s[last:]) != "" || len(out) > 0 {
		out = append(out, s[last:])
	}

	return out
}
