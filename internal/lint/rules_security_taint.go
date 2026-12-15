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
	vars map[string]taintedVar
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

func buildFileTaintMap(fc *FileContext) *fileTaintMap {
	m := &fileTaintMap{vars: map[string]taintedVar{}}

	pr := fc.ParseResult()
	if pr == nil {
		return m
	}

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

			src, xssSafe, pathSafe := rhsTaintSource(rhs, fnName, a.Line, m.vars)
			if src == "" {
				continue
			}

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

		if !changed {
			break
		}
	}

	return m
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
