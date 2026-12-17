package lint

import (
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
	vars    map[string]taintedVar // request-scope taint (url/form/cookie/cgi)
	argVars map[string]taintedVar // function-argument taint (arguments.<name> / param)
	params  map[string]map[string]bool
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
		vars:    map[string]taintedVar{},
		argVars: map[string]taintedVar{},
		params:  map[string]map[string]bool{},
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

			if fnName != "" {
				if argSrc := rhsArgSource(rhs, fnName, a.Line, m.params[fnName], m.argVars); argSrc != "" {
					prev, exists := m.argVars[key]
					if !exists || prev.source != argSrc {
						m.argVars[key] = taintedVar{
							source: argSrc,
							line:   a.Line,
						}
						changed = true
					}
				}
			}
		}

		if !changed {
			break
		}
	}

	return m
}

func rhsArgSource(rhs, fnName string, line int, fnParams map[string]bool, argVars map[string]taintedVar) string {
	for _, ident := range extractIdentRefs(rhs) {
		lower := strings.ToLower(ident)
		if rest, ok := strings.CutPrefix(lower, "arguments."); ok && rest != "" {
			return ident
		}

		if !strings.Contains(lower, ".") && fnParams[lower] {
			return "arguments." + ident
		}

		if tv, ok := lookupTaintedVar(argVars, fnName, ident, line); ok {
			return tv.source
		}
	}

	return ""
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

	fnParams := tm.params[fnName]

	for _, ident := range extractIdentRefs(expr) {
		lower := strings.ToLower(ident)
		if rest, ok := strings.CutPrefix(lower, "arguments."); ok && rest != "" {
			return ident, access
		}

		if !strings.Contains(lower, ".") && fnParams[lower] {
			return "arguments." + ident, access
		}

		if tv, ok := lookupTaintedVar(tm.argVars, fnName, ident, useLine); ok {
			return ident + " (from " + tv.source + ")", access
		}
	}

	return "", ""
}
