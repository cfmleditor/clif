package lint

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

type taintSinkKind uint8

const (
	taintGeneric taintSinkKind = iota
	taintXSS
	taintPath
)

type taintedVar struct {
	source   string // original untrusted ref (e.g. "url.name")
	line     int    // 0-based line where tainted
	xssSafe  bool
	pathSafe bool
}

// fileTaintMap stores intra-procedural tainted variables keyed by
// `funcName + "\x00" + lowerVarName`.
type fileTaintMap struct {
	vars map[string]taintedVar // request-scope taint (url/form/cookie/cgi)
	// argEvents records, per function-local variable, each assignment in source
	// order and whether it left the variable derived from a function argument.
	// The latest event at or before a use decides, so a later literal or
	// sanitised reassignment (or a local redeclaration of a parameter's name)
	// clears the taint.
	argEvents map[string][]argEvent
	params    map[string]map[string]bool
}

type argEvent struct {
	line    int
	tainted bool
	source  string
}

var universalTaintSanitizers = []string{
	"val", "int", "len", "isnumeric", "isboolean", "isvalid",
	"abs", "round", "ceiling", "floor", "fix",
}

func (fc *FileContext) taintMap() *fileTaintMap {
	fc.taintOnce.Do(func() {
		fc.taint = buildFileTaintMap(fc)
	})

	return fc.taint
}

func collectFuncParams(pr *parser.ParseResult, params map[string]map[string]bool) {
	for i := range pr.Funcs {
		fn := &pr.Funcs[i]

		fnKey := strings.ToLower(fn.Name)
		if fnKey == "" || len(fn.Arguments) == 0 {
			continue
		}

		pSet := params[fnKey]
		if pSet == nil {
			pSet = make(map[string]bool, len(fn.Arguments))
			params[fnKey] = pSet
		}

		for j := range fn.Arguments {
			if fn.Arguments[j].Name != "" {
				pSet[strings.ToLower(fn.Arguments[j].Name)] = true
			}
		}
	}
}

func buildFileTaintMap(fc *FileContext) *fileTaintMap {
	m := &fileTaintMap{
		vars:      map[string]taintedVar{},
		argEvents: map[string][]argEvent{},
		params:    map[string]map[string]bool{},
	}

	pr := fc.ParseResult()
	if pr == nil {
		return m
	}

	collectFuncParams(pr, m.params)

	assigns := pr.Assignments()
	if len(assigns) == 0 {
		return m
	}

	// Up to 3 passes propagate multi-hop chains (`a = url.q; b = trim(a); c = b`)
	// in O(N) time without any unbounded loop.
	for range 3 {
		changed := false

		for i := range assigns {
			a := &assigns[i]
			if a.Op != parser.AssignSet {
				continue
			}

			varName := normalizeTaintVarName(a.Target)
			if varName == "" {
				continue
			}

			fnName := strings.ToLower(pr.FuncScopeAt(a.Line).Name)
			key := fnName + "\x00" + varName

			rhs := strings.TrimSpace(a.ValueText(pr.Content))
			if rhs == "" {
				continue
			}

			// Only the sanitised calls are safe, not whatever sits beside them.
			live := unsanitised(rhs)

			if src, xssSafe, pathSafe := rhsTaintSource(live, fnName, a.Line, m.vars); src != "" {
				if s, safe, _ := rhsTaintSource(maskSafeWrapperCalls(live, xssSafeWrappers), fnName, a.Line, m.vars); s == "" || safe {
					xssSafe = true
				}

				if s, _, safe := rhsTaintSource(maskSafeWrapperCalls(live, pathSafeWrappers), fnName, a.Line, m.vars); s == "" || safe {
					pathSafe = true
				}

				prev, exists := m.vars[key]
				if !exists || prev.source != src || prev.xssSafe != xssSafe || prev.pathSafe != pathSafe {
					m.vars[key] = taintedVar{
						source:   src,
						line:     a.Line,
						xssSafe:  xssSafe,
						pathSafe: pathSafe,
					}
					changed = true
				}
			}
		}

		if !changed {
			break
		}
	}

	buildArgEvents(pr, m, assigns)

	return m
}

// buildArgEvents walks the assignments in source order and records, for each
// function-local variable, whether it holds a function argument after the
// assignment. A single ordered pass is enough: each right-hand side sees only
// the events before it.
//
// Taint is cleared only when that is plain to see (see clearsTaint). Anything
// else leaves the variable as it was, so a form this scan cannot read
// (`u = u.trim()`) over-reports instead of missing a flow.
func buildArgEvents(pr *parser.ParseResult, m *fileTaintMap, assigns []parser.Assignment) {
	ordered := slices.Clone(assigns)
	slices.SortStableFunc(ordered, func(x, y parser.Assignment) int { return x.Line - y.Line })

	lineStarts := lineStartOffsets(pr.Content)
	nests := map[string]*nestScanner{}

	for i := range ordered {
		a := &ordered[i]
		if a.Op != parser.AssignSet {
			continue
		}

		key, fnName := argEventKey(pr, a)
		if key == "" {
			continue
		}

		rhs := strings.TrimSpace(a.ValueText(pr.Content))
		if rhs == "" {
			continue
		}

		src := ""
		if !urlPrefixLocksHost(rhs, false) {
			src = rhsArgSource(unsanitised(rhs), fnName, a.Line, m)
		}

		if src == "" {
			if !clearsTaint(m, fnName, a, rhs) {
				continue
			}

			sc := nests[fnName]
			if sc == nil {
				fn := pr.FuncScopeAt(a.Line)
				sc = newNestScanner(pr.Content, lineStarts, fn.Start)
				nests[fnName] = sc
			}

			// A tag write is its own statement; a script one must not be the
			// body of a braceless if, else or loop.
			if sc.conditionalAt(a.Statement) || (a.Tag == "" && !sc.atStatementStart()) {
				continue
			}
		}

		m.argEvents[key] = append(m.argEvents[key], argEvent{line: a.Line, tainted: src != "", source: src})
	}
}

// clearsTaint reports whether the assignment plainly replaces the variable with
// a safe value: a plain `=` of a string with no interpolation, of a URL whose
// host is fixed, or of a single sanitiser call. A `variables.x` write never
// clears a parameter named x, which bare `x` still reads.
func clearsTaint(m *fileTaintMap, fnName string, a *parser.Assignment, rhs string) bool {
	if a.Operator != "=" && a.Operator != "" {
		return false
	}

	target := strings.ToLower(strings.TrimSpace(a.Target))
	if name, ok := strings.CutPrefix(target, "variables."); ok && m.params[fnName][name] {
		return false
	}

	return urlPrefixLocksHost(rhs, false) ||
		onlyLiterals(unsanitised(rhs))
}

// unsanitised returns what is left of rhs once every part a sanitiser, a
// numeric cast or a type check makes safe is removed.
func unsanitised(rhs string) string {
	return maskSafeWrapperCalls(maskTypedJavaCast(dropValidatedBranch(rhs)), universalTaintSanitizers)
}

// maskTypedJavaCast blanks `javaCast("int", x)` and the other casts whose
// result is a number or a boolean.
func maskTypedJavaCast(expr string) string {
	trimmed := strings.TrimSpace(expr)
	if !lex.HasPrefixFold(trimmed, "javacast(") || findMatchingParen(trimmed, len("javacast")) != len(trimmed)-1 {
		return expr
	}

	args := splitArgs(trimmed[len("javacast(") : len(trimmed)-1])
	if len(args) != 2 {
		return expr
	}

	kind, ok := unquoteSimpleLiteral(args[0])
	if !ok {
		return expr
	}

	switch strings.ToLower(kind) {
	case "int", "long", "double", "float", "short", "byte", "boolean", "bigdecimal":
		return ""
	}

	return expr
}

// onlyLiterals reports whether expr is made of nothing but strings without
// interpolation, numbers, booleans and the operators joining them. The empty
// expression, what is left of a lone sanitiser call, qualifies.
func onlyLiterals(expr string) bool {
	for i := 0; i < len(expr); {
		c := expr[i]

		switch {
		case c == '"' || c == '\'':
			end := strings.IndexByte(expr[i+1:], c)
			if end < 0 || strings.Contains(expr[i+1:i+1+end], "#") {
				return false
			}

			i += end + 2
		case lex.IsIdent(c):
			j := i
			for j < len(expr) && (lex.IsIdent(expr[j]) || expr[j] == '.') {
				j++
			}

			if !isLiteralWord(expr[i:j]) {
				return false
			}

			i = j
		case strings.IndexByte(" \t\r\n&+-*/().;", c) >= 0:
			i++
		default:
			return false
		}
	}

	return true
}

func isLiteralWord(word string) bool {
	if word[0] >= '0' && word[0] <= '9' {
		return true
	}

	switch strings.ToLower(word) {
	case "true", "false", "yes", "no":
		return true
	}

	return false
}

// dropValidatedBranch reduces `isNumeric(x) ? x : y` and
// `iif(isNumeric(x), x, y)` to `y`: the first branch is x only when x passed
// the check. The branch must be the very reference that was checked.
func dropValidatedBranch(rhs string) string {
	s := strings.TrimSpace(rhs)

	if lex.HasPrefixFold(s, "iif(") && findMatchingParen(s, len("iif")) == len(s)-1 {
		args := splitArgs(s[len("iif(") : len(s)-1])
		if len(args) == 3 && validates(args[0], args[1]) {
			return args[2]
		}

		return rhs
	}

	cond, branches, ok := strings.Cut(s, "?")
	if !ok {
		return rhs
	}

	then, otherwise, ok := strings.Cut(branches, ":")
	if ok && validates(cond, then) {
		return otherwise
	}

	return rhs
}

// validates reports whether cond is a single type check of exactly ref.
func validates(cond, ref string) bool {
	cond = strings.TrimSpace(cond)

	name, rest, ok := strings.Cut(cond, "(")
	if !ok || findMatchingParen(cond, len(name)) != len(cond)-1 {
		return false
	}

	args := splitArgs(rest[:len(rest)-1])

	var checked string

	switch strings.ToLower(strings.TrimSpace(name)) {
	case "isnumeric", "isboolean":
		if len(args) != 1 {
			return false
		}

		checked = args[0]
	case "isvalid":
		if len(args) != 2 {
			return false
		}

		kind, _ := unquoteSimpleLiteral(args[0])

		switch strings.ToLower(kind) {
		case "integer", "numeric", "boolean", "uuid", "guid", "date", "float":
			checked = args[1]
		default:
			return false
		}
	default:
		return false
	}

	return strings.EqualFold(strings.TrimSpace(checked), strings.TrimSpace(ref))
}

// argEventKey names the variable an assignment writes, within its function.
// `arguments.x` is kept apart from the bare `x` and `local.x`.
func argEventKey(pr *parser.ParseResult, a *parser.Assignment) (key, fnName string) {
	fnName = strings.ToLower(pr.FuncScopeAt(a.Line).Name)
	if fnName == "" {
		return "", ""
	}

	target := strings.ToLower(strings.TrimSpace(a.Target))
	if rest, ok := strings.CutPrefix(target, "arguments."); ok && rest != "" && !strings.ContainsAny(rest, ".[]() \t\r\n") {
		return fnName + "\x00arguments." + rest, fnName
	}

	varName := normalizeTaintVarName(a.Target)
	if varName == "" {
		return "", ""
	}

	return fnName + "\x00" + varName, fnName
}

func lineStartOffsets(content string) []int {
	starts := []int{0}

	for i := range len(content) {
		if content[i] == '\n' {
			starts = append(starts, i+1)
		}
	}

	return starts
}

// nestScanner walks a function's text once, in order, tracking how deeply the
// position is inside script braces and conditional or looping CFML tags, so an
// assignment can be told apart from one that always runs.
type nestScanner struct {
	content string
	pos     int
	brace   int
	tags    int
	base    int // brace depth of the function body itself
	started bool
	last    byte   // last significant byte passed, outside comments
	newline bool   // a line ended since last
	word    string // the identifier last ends, lowercased; "" otherwise
	parens  []bool // for each open paren, whether it follows if, for or while
	control bool   // the last `)` closed such a paren
}

// atStatementStart reports whether the text before the current position ends a
// statement or opens a block. A line end ends a statement too, unless the line
// stops on a braceless if, else or loop header or part way through an
// expression.
func (sc *nestScanner) atStatementStart() bool {
	switch sc.last {
	case 0, ';', '{', '}', '>':
		return true
	}

	if !sc.newline {
		return false
	}

	switch c := sc.last; {
	case c == ')':
		return !sc.control
	case c == ']' || c == '"' || c == '\'':
		return true
	case lex.IsIdent(c):
		return sc.word != "else" && sc.word != "do"
	}

	return false
}

func newNestScanner(content string, lineStarts []int, startLine int) *nestScanner {
	pos := 0
	if startLine >= 0 && startLine < len(lineStarts) {
		pos = lineStarts[startLine]
	}

	return &nestScanner{content: content, pos: pos}
}

var nestingTags = map[string]bool{
	"cfif": true, "cfloop": true, "cfswitch": true, "cftry": true,
	"cfcatch": true, "cffinally": true, "cfwhile": true, "cfcase": true,
	"cfdefaultcase": true,
}

// conditionalAt advances to offset at (never backwards) and reports whether
// that point sits inside a block that might not run.
func (sc *nestScanner) conditionalAt(at int) bool {
	c := sc.content
	end := min(at, len(c))

	for sc.pos < end {
		ch := c[sc.pos]

		switch {
		case strings.HasPrefix(c[sc.pos:], "<!---"):
			if idx := strings.Index(c[sc.pos+5:], "--->"); idx >= 0 {
				sc.pos += 5 + idx + 4
			} else {
				sc.pos = len(c)
			}
		case strings.HasPrefix(c[sc.pos:], "//"), strings.HasPrefix(c[sc.pos:], "/*"):
			sc.skipJSComment()
		case ch == '"' || ch == '\'':
			// A quote opening an expression may run over several lines; an
			// apostrophe in tag text may not.
			multiline := strings.IndexByte("=(,&+[{:?", sc.last) >= 0
			sc.mark(ch, "")
			sc.skipQuoted(ch, multiline)
		case ch == '{':
			sc.mark(ch, "")
			sc.brace++
			sc.pos++

			if !sc.started {
				sc.started = true
				sc.base = sc.brace
			}
		case ch == '}':
			sc.mark(ch, "")
			sc.brace--
			sc.pos++
		case ch == '<':
			sc.mark(ch, "")
			sc.tag()
		case lex.IsIdent(ch):
			j := sc.pos
			for j < len(c) && lex.IsIdent(c[j]) {
				j++
			}

			sc.mark(c[j-1], strings.ToLower(c[sc.pos:j]))
			sc.pos = j
		case ch == '\n':
			sc.newline = true
			sc.pos++
		case ch == ' ' || ch == '\t' || ch == '\r':
			sc.pos++
		default:
			sc.paren(ch)
			sc.mark(ch, "")
			sc.pos++
		}
	}

	return sc.brace > sc.base || sc.tags > 0
}

func (sc *nestScanner) mark(last byte, word string) {
	sc.last, sc.word, sc.newline = last, word, false
}

// paren tracks whether each parenthesis belongs to an if, for or while header.
// It runs before mark, so word is still the one ahead of the parenthesis.
func (sc *nestScanner) paren(ch byte) {
	switch ch {
	case '(':
		sc.parens = append(sc.parens, sc.word == "if" || sc.word == "for" || sc.word == "while")
	case ')':
		sc.control = false
		if n := len(sc.parens); n > 0 {
			sc.control, sc.parens = sc.parens[n-1], sc.parens[:n-1]
		}
	}
}

func (sc *nestScanner) skipJSComment() {
	c := sc.content
	if c[sc.pos+1] == '/' {
		for sc.pos < len(c) && c[sc.pos] != '\n' {
			sc.pos++
		}

		return
	}

	if idx := strings.Index(c[sc.pos+2:], "*/"); idx >= 0 {
		sc.pos += 2 + idx + 2

		return
	}

	sc.pos = len(c)
}

// skipQuoted steps over a string literal. Unless multiline, it stops at the
// line end so an apostrophe in tag-region text cannot swallow the rest of the
// file.
func (sc *nestScanner) skipQuoted(q byte, multiline bool) {
	c := sc.content
	sc.pos++

	for sc.pos < len(c) && (multiline || c[sc.pos] != '\n') {
		if c[sc.pos] == q {
			if sc.pos+1 < len(c) && c[sc.pos+1] == q {
				sc.pos += 2

				continue
			}

			sc.pos++

			return
		}

		sc.pos++
	}
}

func (sc *nestScanner) tag() {
	c := sc.content
	i := sc.pos + 1
	closing := i < len(c) && c[i] == '/'

	if closing {
		i++
	}

	start := i
	for i < len(c) && lex.IsIdent(c[i]) {
		i++
	}

	sc.pos++

	name := strings.ToLower(c[start:i])
	if name == "cffunction" && !closing {
		// A tag function's body is not wrapped in braces.
		sc.started = true
		sc.base = sc.brace
	}

	if !nestingTags[name] {
		return
	}

	if closing {
		sc.tags = max(sc.tags-1, 0)
	} else {
		sc.tags++
	}
}

func rhsArgSource(rhs, fnName string, line int, m *fileTaintMap) string {
	for _, ident := range extractIdentRefs(rhs) {
		if src, _ := argIdentSource(m, fnName, ident, line); src != "" {
			return src
		}
	}

	return ""
}

// lastArgEvent returns the latest event for key at or before useLine.
func (m *fileTaintMap) lastArgEvent(key string, useLine int) *argEvent {
	events := m.argEvents[key]

	for i := len(events) - 1; i >= 0; i-- {
		if events[i].line <= useLine {
			return &events[i]
		}
	}

	return nil
}

// argIdentSource reports the function argument ident carries at useLine, and
// whether it got there through a local variable rather than being the argument
// itself. A bare parameter name stays tainted until a local assignment to that
// name overwrites it with something clean; `local.x` and `variables.x` are
// never the parameter, only a variable that may have been assigned from one.
func argIdentSource(m *fileTaintMap, fnName, ident string, useLine int) (src string, viaVar bool) {
	lower := strings.ToLower(ident)
	if rest, ok := strings.CutPrefix(lower, "arguments."); ok && rest != "" {
		if last := m.lastArgEvent(fnName+"\x00arguments."+rest, useLine); last != nil && !last.tainted {
			return "", false
		}

		return ident, false
	}

	bare := lower
	lower = strings.TrimPrefix(lower, "local.")
	lower = strings.TrimPrefix(lower, "variables.")
	last := m.lastArgEvent(fnName+"\x00"+lower, useLine)

	if bare == lower && !strings.Contains(lower, ".") && m.params[fnName][lower] {
		if last == nil {
			return "arguments." + ident, false
		}

		if !last.tainted {
			return "", false
		}

		return last.source, false
	}

	if last != nil && last.tainted {
		return last.source, true
	}

	return "", false
}

func normalizeTaintVarName(target string) string {
	s := strings.ToLower(strings.TrimSpace(target))
	s = strings.TrimPrefix(s, "local.")
	s = strings.TrimPrefix(s, "variables.")

	if s == "" || strings.ContainsAny(s, ".[]() \t\r\n") {
		return ""
	}

	return s
}

func rhsTaintSource(rhs, fnName string, line int, vars map[string]taintedVar) (src string, xssSafe, pathSafe bool) {
	if ref := findUntrustedScopeRef(rhs); ref != "" {
		return ref, false, false
	}

	if len(vars) == 0 {
		return "", false, false
	}

	// The first tainted reference names the source; the result is safe for a
	// sink only if every tainted reference is.
	for _, ident := range extractIdentRefs(rhs) {
		tv, ok := lookupTaintedVar(vars, fnName, ident, line)
		if !ok {
			continue
		}

		if src == "" {
			src, xssSafe, pathSafe = tv.source, tv.xssSafe, tv.pathSafe

			continue
		}

		xssSafe = xssSafe && tv.xssSafe
		pathSafe = pathSafe && tv.pathSafe
	}

	return src, xssSafe, pathSafe
}

func lookupTaintedVar(vars map[string]taintedVar, fnName, ident string, useLine int) (taintedVar, bool) {
	lower := strings.ToLower(ident)
	lower = strings.TrimPrefix(lower, "local.")
	lower = strings.TrimPrefix(lower, "variables.")

	if tv, ok := vars[fnName+"\x00"+lower]; ok && tv.line <= useLine {
		return tv, true
	}

	if fnName != "" {
		if tv, ok := vars["\x00"+lower]; ok && tv.line <= useLine {
			return tv, true
		}
	}

	return taintedVar{}, false
}

// extractIdentRefs returns simple variable references (`x`, `local.x`,
// `variables.x`) appearing in expr outside string literals and excluding
// function names followed by `(`.
func extractIdentRefs(expr string) []string {
	var out []string

	n := len(expr)
	i := 0

	for i < n {
		c := expr[i]
		if c == '"' || c == '\'' {
			q := c
			i++

			for i < n && expr[i] != q {
				i++
			}

			i++

			continue
		}

		if !lex.IsWordStart(c) {
			i++

			continue
		}

		start := i
		i++

		for i < n && (lex.IsIdent(expr[i]) || expr[i] == '.') {
			i++
		}

		// Skip function calls `foo(...)`.
		j := lex.SkipSpace(expr, i)
		if j < n && expr[j] == '(' {
			continue
		}

		out = append(out, expr[start:i])
	}

	return out
}

// findTaintedRef returns either a direct untrusted scope reference in expr
// (e.g. "url.name") or a tainted local variable in the enclosing scope
// (e.g. "q (tainted by url.q)"), returning "" if expr is clean or sanitized
// for kind.
func findTaintedRef(fc *FileContext, offset int, expr string, kind taintSinkKind) string {
	if ref := findUntrustedScopeRef(expr); ref != "" {
		return ref
	}

	tm := fc.taintMap()
	if tm == nil || len(tm.vars) == 0 {
		return ""
	}

	pr := fc.ParseResult()
	if pr == nil {
		return ""
	}

	useLine := fc.LineTable().LineOf(offset)
	fnName := strings.ToLower(pr.FuncScopeAt(useLine).Name)

	for _, ident := range extractIdentRefs(expr) {
		tv, ok := lookupTaintedVar(tm.vars, fnName, ident, useLine)
		if !ok {
			continue
		}

		if kind == taintXSS && tv.xssSafe {
			continue
		}

		if kind == taintPath && tv.pathSafe {
			continue
		}

		return ident + " (tainted by " + tv.source + ")"
	}

	return ""
}

// findArgTaintedRef returns an argument-derived reference in expr (direct
// `arguments.x`, bare declared parameter `x`, or a local variable derived from
// one) and the enclosing function's normalized access ("remote", "public",
// "private", "package"). Returns ("", "") outside a function or when expr is
// clean.
func findArgTaintedRef(fc *FileContext, offset int, expr string) (ref, access string) {
	pr := fc.ParseResult()
	if pr == nil {
		return "", ""
	}

	useLine := fc.LineTable().LineOf(offset)
	span := pr.FuncScopeAt(useLine)

	fnName := strings.ToLower(span.Name)
	if fnName == "" {
		return "", ""
	}

	access = strings.ToLower(strings.TrimSpace(span.Access))
	if access == "" {
		access = "public"
	}

	tm := fc.taintMap()
	if tm == nil {
		return "", ""
	}

	for _, ident := range extractIdentRefs(expr) {
		src, viaVar := argIdentSource(tm, fnName, ident, useLine)
		if src == "" {
			continue
		}

		if viaVar {
			return ident + " (from " + src + ")", access
		}

		return src, access
	}

	return "", ""
}
