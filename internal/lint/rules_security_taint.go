package lint

import (
	"slices"
	"strings"
	"sync"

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
	argOnce   sync.Once
}

// buildArgs fills argEvents on first use. Only the SSRF rules read it, and
// only for a file with a dynamic cfhttp URL, so the rest pay nothing for it.
func (m *fileTaintMap) buildArgs(fc *FileContext) {
	m.argOnce.Do(func() {
		pr := fc.ParseResult()
		if pr == nil {
			return
		}

		// The syntax tree is only worth building for a file where an overwrite
		// would otherwise clear an argument's taint.
		spans := sync.OnceValue(func() certainSpans { return findCertainSpans(fc) })
		buildArgEvents(pr, m, pr.Assignments(), spans)
	})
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
			if !addsValue(a) {
				continue
			}

			varName := normalizeTaintVarName(a.Target)
			if varName == "" {
				continue
			}

			fnName := strings.ToLower(pr.FuncScopeAt(a.Line).Name)
			key := fnName + "\x00" + varName

			rhs := valueText(a.ValueText(pr.Content))
			if rhs == "" {
				continue
			}

			// Only the sanitised calls are safe, not whatever sits beside them.
			live := maskSafeWrapperCalls(codeOfExpr(unsanitised(rhs)), universalTaintSanitizers)

			if src, xssSafe, pathSafe := rhsTaintSource(live, fnName, a.Line, m.vars); src != "" {
				if s, safe, _ := rhsTaintSource(maskSafeWrapperCalls(live, xssSafeWrappers), fnName, a.Line, m.vars); s == "" || safe {
					xssSafe = true
				}

				if s, _, safe := rhsTaintSource(maskSafeWrapperCalls(live, pathSafeWrappers), fnName, a.Line, m.vars); s == "" || safe {
					pathSafe = true
				}

				prev, exists := m.vars[key]

				// An append keeps what was there: taint starts where it did,
				// and is safe for a sink only if both parts are.
				if exists && a.Op == parser.AssignCompound {
					// The source named is an unsafe one where there is one.
					if (!prev.xssSafe || xssSafe) && (!prev.pathSafe || pathSafe) {
						src = prev.source
					}

					xssSafe, pathSafe = xssSafe && prev.xssSafe, pathSafe && prev.pathSafe
					a = &parser.Assignment{Line: prev.line, Op: a.Op}
				}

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
func buildArgEvents(pr *parser.ParseResult, m *fileTaintMap, assigns []parser.Assignment, spans func() certainSpans) {
	ordered := slices.Clone(assigns)
	slices.SortStableFunc(ordered, func(x, y parser.Assignment) int { return x.Line - y.Line })

	// hostFixed marks a variable last set to a URL whose host is written out:
	// what is appended to it cannot change where it points.
	hostFixed := map[string]bool{}
	appends := slices.ContainsFunc(ordered, func(a parser.Assignment) bool { return a.Operator == "&=" })

	for i := range ordered {
		a := &ordered[i]
		if !addsValue(a) {
			continue
		}

		key, fnName := argEventKey(pr, a)
		if key == "" {
			continue
		}

		rhs := valueText(a.ValueText(pr.Content))
		if rhs == "" {
			continue
		}

		if a.Op == parser.AssignSet {
			// A fixed host written on only some paths fixes nothing.
			if !urlPrefixLocksHost(rhs, false) {
				hostFixed[key] = false
			} else if appends && spans().contains(a.At) {
				hostFixed[key] = true
			}
		} else if hostFixed[key] {
			continue
		}

		src := ""
		if a.Op != parser.AssignSet || !urlPrefixLocksHost(rhs, false) {
			src = rhsArgSource(unsanitised(rhs), fnName, a.Line, m)
		}

		// A clean value only matters where there is taint for it to clear.
		if src == "" && (!m.mayHoldArg(key, fnName) || !clearsTaint(m, fnName, a, rhs) || !spans().contains(a.At)) {
			continue
		}

		m.argEvents[key] = append(m.argEvents[key], argEvent{line: a.Line, tainted: src != "", source: src})
	}
}

// mayHoldArg reports whether the variable named by key can be carrying a
// function argument: it was assigned one, or it is a parameter's own name.
func (m *fileTaintMap) mayHoldArg(key, fnName string) bool {
	if len(m.argEvents[key]) > 0 {
		return true
	}

	_, name, _ := strings.Cut(key, "\x00")

	// `arguments.x` is an argument whether or not x is declared.
	return strings.HasPrefix(name, "arguments.") || m.params[fnName][name]
}

// addsValue reports whether the assignment can put a value into its target:
// `=`, or `&=`, which appends and so never clears.
func addsValue(a *parser.Assignment) bool {
	return a.Op == parser.AssignSet || (a.Op == parser.AssignCompound && a.Operator == "&=")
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
	trimmed := parser.JoinCalls(strings.TrimSpace(expr))
	if !lex.HasPrefixFold(trimmed, "javacast(") || parser.ClosingParen(trimmed, len("javacast")) != len(trimmed)-1 {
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
	s := parser.JoinCalls(strings.TrimSpace(rhs))

	if lex.HasPrefixFold(s, "iif(") && parser.ClosingParen(s, len("iif")) == len(s)-1 {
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
	if !ok || parser.ClosingParen(cond, len(name)) != len(cond)-1 {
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

	// The result is safe for a sink only if every tainted reference is. The
	// source named is an unsafe one where there is one.
	for _, ident := range extractIdentRefs(rhs) {
		tv, ok := lookupTaintedVar(vars, fnName, ident, line)
		if !ok {
			continue
		}

		if src == "" {
			src, xssSafe, pathSafe = tv.source, tv.xssSafe, tv.pathSafe

			continue
		}

		if (xssSafe && !tv.xssSafe) || (pathSafe && !tv.pathSafe) {
			src = tv.source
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
// function names followed by `(`. It reads tag attribute values too, where a
// `//` is text, so it steps over strings only, not comments.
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

// findTaintedAttr is findTaintedRef for the value of a tag's attribute, where
// only what #...# holds is code: `template="form.cfm"` names a file.
func findTaintedAttr(fc *FileContext, offset int, val string, kind taintSinkKind) string {
	return findTaintedRef(fc, offset, codeOfText(val), kind)
}

// codeOfExpr returns expr with the text of its string literals blanked, and
// what they interpolate kept, at the same offsets: `"form.cfm?x=#a#"` reads a
// and nothing called form.
func codeOfExpr(expr string) string {
	var buf []byte

	sc := parser.NewSourceScanner(expr)

	for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
		if tok.Kind != parser.TokString {
			continue
		}

		if buf == nil {
			buf = []byte(expr)
		}

		// A plain word names nothing but a key, `form["name"]`, which is
		// worth keeping for the message.
		if isPlainWord(unquoteCFMLString(tok.Value)) {
			continue
		}

		blankBytes(buf[tok.Offset : tok.Offset+len(tok.Value)])
		forEachStringHashExpr(tok, func(inner string, off int) {
			copy(buf[tok.Offset+off:], codeOfExpr(inner))
		})
	}

	if buf == nil {
		return expr
	}

	return string(buf)
}

// codeOfText is codeOfExpr for text that is not quoted, an attribute's value.
func codeOfText(text string) string {
	buf := []byte(text)
	blankBytes(buf)

	for i := 0; i < len(text); i++ {
		if text[i] != '#' {
			continue
		}

		if i+1 < len(text) && text[i+1] == '#' {
			i++

			continue
		}

		end := hashExprEnd(text, i+1)
		if end < 0 {
			break
		}

		copy(buf[i+1:], codeOfExpr(text[i+1:end]))
		i = end
	}

	return string(buf)
}

func isPlainWord(s string) bool {
	for i := range len(s) {
		if !lex.IsWord(s[i]) {
			return false
		}
	}

	return s != ""
}

func blankBytes(b []byte) {
	for i := range b {
		b[i] = ' '
	}
}

// findTaintedRef returns either a direct untrusted scope reference in expr
// (e.g. "url.name") or a tainted local variable in the enclosing scope
// (e.g. "q (tainted by url.q)"), returning "" if expr is clean or sanitized
// for kind. A string's text is not code; only what it interpolates is.
func findTaintedRef(fc *FileContext, offset int, expr string, kind taintSinkKind) string {
	return findTaintedCode(fc, offset, codeOfExpr(expr), kind)
}

// findTaintedCode is findTaintedRef where a string's text is code too, as it is
// to evaluate("url.x").
func findTaintedCode(fc *FileContext, offset int, expr string, kind taintSinkKind) string {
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

	tm.buildArgs(fc)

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
