package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestBox discovers the suite before beforeAll runs. A bean ID initialized
// by that hook can reach the deferred spec, never the discovery code.
func (r *Resolver) specBeanReturn(pr *parser.ParseResult, c *parser.CallSite, expression, dir string) string {
	if pr == nil || !c.HasSpan || !strings.EqualFold(pr.Extends, "testbox.system.BaseSpec") || !strings.EqualFold(c.Caller, "run") {
		return ""
	}

	tokens := allTokens(expression)
	if len(tokens) != 4 || tokens[1].Kind != parser.TokLParen || tokens[2].Kind != parser.TokIdent || tokens[3].Kind != parser.TokRParen {
		return ""
	}

	name := strings.ToLower(tokens[2].Value)
	if argumentOf(pr, c.Caller, name) != nil || !r.deferredBeanRead(pr, int(c.StartByte), name) {
		return ""
	}

	writes := writesTo(pr.Assignments(), name, writeRule{compound: true, scopes: []string{"variables", "local", "arguments"}})
	if len(writes) != 1 || writes[0].Local || !writes[0].HasLiteral || !isIdent(writes[0].Literal) {
		return ""
	}

	hook := sameFileFunction(pr, "beforeAll")
	if hook == nil || len(hook.Arguments) != 0 {
		return ""
	}

	plan := r.producerFor(hook)
	if plan == nil {
		return ""
	}

	for i := range plan.body {
		node := &plan.body[i]

		if node.kind != "set" {
			return ""
		}

		if node.target == name || node.target == "variables."+name {
			return r.registeredSpecBean(writes[0].Literal, dir)
		}
	}

	return ""
}

func (r *Resolver) deferredBeanRead(pr *parser.ParseResult, at int, name string) bool {
	if hasWrittenFunc(pr, "it") || at < 0 || at >= len(pr.Content) {
		return false
	}

	found := false

	spans := r.closuresOf(pr)
	// A local iterator named it inside a sibling callback cannot replace
	// the TestBox registration function in this suite.
	for _, write := range writesTo(pr.Assignments(), "it", writeRule{qualified: true, compound: true}) {
		if !write.Local || !slices.ContainsFunc(spans, func(span closureSpan) bool {
			return write.At > span.from && write.At < span.to && (at < span.from || at >= span.to)
		}) {
			return false
		}
	}

	for i := range spans {
		s := &spans[i]
		if at <= s.from || at >= s.to {
			continue
		}

		if slices.Contains(s.params, name) || slices.Contains(s.params, "it") {
			return false
		}

		p := pr.InnermostCallAround(s.functionFrom, s.to)
		if p == nil || p.Variable != "" || len(p.Chain) != 0 || !strings.EqualFold(p.FuncName, "it") || !p.HasSpan || int(p.StartByte) >= s.functionFrom {
			continue
		}

		args := allTokens(pr.Content[p.StartByte:s.functionFrom])
		if len(args) == 4 && args[1].Kind == parser.TokLParen && args[2].Kind == parser.TokString && args[3].Kind == parser.TokComma {
			found = true
		}

		if len(args) == 8 && args[1].Kind == parser.TokLParen &&
			strings.EqualFold(args[2].Value, "title") && args[3].Kind == parser.TokEquals && args[4].Kind == parser.TokString &&
			args[5].Kind == parser.TokComma && strings.EqualFold(args[6].Value, "body") && args[7].Kind == parser.TokEquals {
			found = true
		}
	}

	return found
}

// A literal registration must identify one available component. The
// generic getBean("$1") fallback alone does not establish an ID.
func (r *Resolver) registeredSpecBean(id, dir string) string {
	expr := `getBean("` + id + `")`
	target := ""

	for i := range r.Resolvers {
		rule := &r.Resolvers[i]

		m, ok := rule.Matcher.(*parser.LiteralCall)
		if !ok || m.Form != parser.IDLiteral || !strings.EqualFold(m.Func, "getBean") || !strings.EqualFold(m.Literal, id) {
			continue
		}

		if _, matched := m.Match(expr); !matched || rule.NoFollow || strings.Contains(rule.Resolve, "|") {
			return ""
		}

		path := r.ComponentPath(rule.Resolve, dir)
		if path == "" || target != "" && target != path {
			return ""
		}

		target = path
	}

	if target == "" || !samePath(target, r.ComponentPath(parser.ResolveCallHop(expr, r.Resolvers), dir)) {
		return ""
	}

	return target
}
