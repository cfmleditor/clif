package lint

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
)

// trustedCalls exempts an interpolated call whose function the project trusts
// to return SQL-safe text: a helper that escapes or validates what it is given
// and builds a clause from it. QueryParamChecker.trustedFunctions lists them:
//
//   - "path.to.Component.method" trusts that method of that component;
//   - "path.to.Component.*" trusts every method of it;
//   - "name", with no dot, trusts an unqualified call to a function of that
//     name (a built-in such as dateFormat, or a UDF).
//
// A qualified call is matched by the component its receiver resolves to
// through the workspace resolver (the answer `clif explain` gives), not by
// the receiver's name, so a variable that merely shares a helper's name is not
// trusted. With no resolver attached, only unqualified entries apply.
//
// The whole interpolation must be the one call: `#helper.m(x)#` is trusted,
// `#helper.m(x).y()#` or `#helper.m(x) & y#` is not. What the call is given
// is the helper's to make safe; trusting it is the project's judgement.
type trustedCalls struct {
	fc      *FileContext
	bare    map[string]bool            // unqualified function names
	methods map[string]map[string]bool // component dot-path -> methods ("*" for all)

	parsed *parser.ParseResult
	cache  map[trustedKey]string
}

type trustedKey struct {
	receiver string
	line     int
}

func newTrustedCalls(fc *FileContext, entries []string) *trustedCalls {
	if len(entries) == 0 {
		return nil
	}

	t := &trustedCalls{
		fc:      fc,
		bare:    make(map[string]bool),
		methods: make(map[string]map[string]bool),
		cache:   make(map[trustedKey]string),
	}

	for _, e := range entries {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}

		comp, method, ok := strings.CutLast(e, ".")
		if !ok {
			t.bare[e] = true

			continue
		}

		if t.methods[comp] == nil {
			t.methods[comp] = make(map[string]bool)
		}

		t.methods[comp][method] = true
	}

	return t
}

// parseDottedCallHead matches `ident ( . ident )* (` at the start of expr,
// returning the lowercased dot-joined callee and the offset of `(`.
func parseDottedCallHead(expr string) (string, int, bool) {
	end, ok := lex.ScanWord(expr, 0)
	if !ok {
		return "", 0, false
	}

	var b strings.Builder
	b.WriteString(strings.ToLower(expr[:end]))

	i := end

	for {
		j := lex.SkipRegexpSpace(expr, i)
		if j >= len(expr) || expr[j] != '.' {
			i = j

			break
		}

		k := lex.SkipRegexpSpace(expr, j+1)

		nextEnd, ok := lex.ScanWord(expr, k)
		if !ok {
			return "", 0, false
		}

		b.WriteByte('.')
		b.WriteString(strings.ToLower(expr[k:nextEnd]))

		i = nextEnd
	}

	if i >= len(expr) || expr[i] != '(' {
		return "", 0, false
	}

	return b.String(), i, true
}

// trusted reports whether expr, at file offset off, is a single call to a
// trusted function.
func (t *trustedCalls) trusted(expr string, off int) bool {
	expr = strings.TrimSpace(expr)

	callee, lparen, ok := parseDottedCallHead(expr)
	if !ok || !closesAtEnd(expr, lparen) {
		return false
	}

	receiver, method, qualified := strings.CutLast(callee, ".")
	if !qualified {
		return t.bare[callee]
	}

	if len(t.methods) == 0 || t.fc.Resolver == nil {
		return false
	}

	line, _ := t.fc.Pos1(off)
	comp := strings.ToLower(t.componentOf(receiver, line-1))

	methods := t.methods[comp]

	return comp != "" && (methods[method] || methods["*"])
}

// componentOf asks the workspace resolver what receiver holds at line (0-based).
func (t *trustedCalls) componentOf(receiver string, line int) string {
	key := trustedKey{receiver: receiver, line: line}
	if c, ok := t.cache[key]; ok {
		return c
	}

	if t.parsed == nil {
		t.parsed = t.fc.Resolver.ParseFile(t.fc.Path, t.fc.Text(), resolve.BatchSpec())
	}

	c := t.fc.Resolver.ComponentOf(receiver, conv.Uint32(line), t.parsed, filepath.Dir(t.fc.Path))
	t.cache[key] = c

	return c
}

// closesAtEnd reports whether the parenthesis at s[open] is closed by the
// last character of s, skipping string literals.
func closesAtEnd(s string, open int) bool {
	depth := 0

	for i := open; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			j := skipQuoted(s, i)
			if j < 0 {
				return false
			}

			i = j - 1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i == len(s)-1
			}
		}
	}

	return false
}
