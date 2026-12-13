package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Only infer Object.getClass for an indexed column of a known query.
// An arbitrary CFC collection may have its own getClass implementation.
func queryCellClass(pr *parser.ParseResult, c *parser.CallSite) bool {
	if pr == nil || len(c.Chain) == 0 || !c.HasSpan || !strings.EqualFold(c.Chain[0], "$call:getClass()") {
		return false
	}

	root, key, ok := strings.Cut(strings.TrimSuffix(c.Variable, "[]"), ".")
	if !ok || !isIdent(root) || !isIdent(key) {
		return false
	}

	scope := pr.FuncScopeAt(int(c.Line))

	as := onLines(pr.Assignments(), scope.Start, int(c.Line))
	for i := len(as) - 1; i >= 0; i-- {
		a := &as[i]
		if a.At >= int(c.StartByte) {
			continue
		}

		matches := func(s string) bool { return strings.EqualFold(s, root) || strings.EqualFold(s, "local."+root) }
		if a.Op == parser.AssignAttribute && a.HasLiteral && matches(a.Literal) {
			return (a.Tag == "query" || a.Tag == "cfquery") && a.Target == "name"
		}

		if matches(a.Target) {
			return false
		}
	}

	return false
}
