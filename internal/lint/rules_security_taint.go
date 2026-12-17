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
			if rhs == "" || hasSafeWrapper(rhs, universalTaintSanitizers) {
				continue
			}

			if src, xssSafe, pathSafe := rhsTaintSource(rhs, fnName, a.Line, m.vars); src != "" {
				if hasSafeWrapper(rhs, xssSafeWrappers) {
					xssSafe = true
				}

				if hasSafeWrapper(rhs, pathSafeWrappers) {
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
func buildArgEvents(pr *parser.ParseResult, m *fileTaintMap, assigns []parser.Assignment) {
	ordered := slices.Clone(assigns)
	slices.SortStableFunc(ordered, func(x, y parser.Assignment) int { return x.Line - y.Line })

	for i := range ordered {
		a := &ordered[i]
		if a.Op != parser.AssignSet {
			continue
		}

		varName := normalizeTaintVarName(a.Target)
		if varName == "" {
			continue
		}

		fnName := strings.ToLower(pr.FuncScopeAt(a.Line).Name)
		if fnName == "" {
			continue
		}

		rhs := strings.TrimSpace(a.ValueText(pr.Content))
		if rhs == "" {
			continue
		}

		src := ""
		if !hasSafeWrapper(rhs, universalTaintSanitizers) {
			src = rhsArgSource(rhs, fnName, a.Line, m)
		}

		key := fnName + "\x00" + varName
		m.argEvents[key] = append(m.argEvents[key], argEvent{line: a.Line, tainted: src != "", source: src})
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

// argIdentSource reports the function argument ident carries at useLine, and
// whether it got there through a local variable rather than being the argument
// itself. A parameter name stays tainted until a local assignment to that name
// overwrites it with something clean.
func argIdentSource(m *fileTaintMap, fnName, ident string, useLine int) (src string, viaVar bool) {
	lower := strings.ToLower(ident)
	if rest, ok := strings.CutPrefix(lower, "arguments."); ok && rest != "" {
		return ident, false
	}

	lower = strings.TrimPrefix(lower, "local.")
	lower = strings.TrimPrefix(lower, "variables.")

	events := m.argEvents[fnName+"\x00"+lower]

	var last *argEvent

	for i := len(events) - 1; i >= 0; i-- {
		if events[i].line <= useLine {
			last = &events[i]

			break
		}
	}

	if !strings.Contains(lower, ".") && m.params[fnName][lower] {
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

	for _, ident := range extractIdentRefs(rhs) {
		if tv, ok := lookupTaintedVar(vars, fnName, ident, line); ok {
			return tv.source, tv.xssSafe, tv.pathSafe
		}
	}

	return "", false, false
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
