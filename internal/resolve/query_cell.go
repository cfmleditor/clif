package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"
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
	local := "local." + root
	matches := func(s string) bool { return strings.EqualFold(s, root) || strings.EqualFold(s, local) }
	as := pr.Assignments()

	for _, i := range slices.Backward(assignmentsNaming(pr, root)) {
		a := &as[i]
		if a.Line < scope.Start {
			break
		}

		if a.Line > int(c.Line) || a.At >= int(c.StartByte) {
			continue
		}

		if a.Op == parser.AssignAttribute && a.HasLiteral && matches(a.Literal) {
			return (a.Tag == "query" || a.Tag == "cfquery") && a.Target == "name"
		}

		if matches(a.Target) {
			return false
		}
	}

	return false
}

// cfqueryNamedOutput returns native.query when the latest assignment to
// variable before call in the enclosing scope is a synchronous <cfquery name="...">.
func cfqueryNamedOutput(pr *parser.ParseResult, variable string, line uint32, call *parser.CallSite) string {
	if pr == nil || call == nil || !call.HasSpan {
		return ""
	}

	name := strings.TrimPrefix(strings.ToLower(variable), "local.")
	if !isIdent(name) {
		return ""
	}

	scope := pr.FuncScopeAt(int(line))
	local := "local." + name
	matches := func(s string) bool { return strings.EqualFold(s, name) || strings.EqualFold(s, local) }
	as := pr.Assignments()

	for _, i := range slices.Backward(assignmentsNaming(pr, name)) {
		a := &as[i]
		if a.Line < scope.Start {
			break
		}

		if a.Line > int(line) || a.At >= int(call.StartByte) {
			continue
		}

		if a.Op == parser.AssignAttribute && a.HasLiteral && matches(a.Literal) {
			if (a.Tag == "cfquery" || a.Tag == "query") && a.Target == "name" && cfqueryTagIsSynchronousQuery(pr.Content, a.At) {
				return nativetype.Type("query")
			}

			return ""
		}

		if matches(a.Target) {
			return ""
		}
	}

	return ""
}

// cfqueryTagIsSynchronousQuery checks that the query whose name stands at at
// does not declare dbtype="hql", async, listener, or a non-query returnType.
func cfqueryTagIsSynchronousQuery(content string, at int) bool {
	if at < 0 || at >= len(content) {
		return false
	}

	end := strings.IndexByte(content[at:], '>')
	if end < 0 {
		return false
	}

	// Attributes may be written before the name as well as after it.
	start := strings.LastIndexByte(content[:at], '<')
	if start < 0 || !lex.HasPrefixFold(content[start:], "<cfquery") {
		start = strings.LastIndexAny(content[:at], ";{}>") + 1
	}

	tag := strings.ToLower(content[start : at+end])
	if strings.Contains(tag, "listener") || strings.Contains(tag, "async") || strings.Contains(tag, "hql") || strings.Contains(tag, "returntype") {
		return false
	}

	return true
}
