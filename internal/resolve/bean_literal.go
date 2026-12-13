package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Follow a single literal ID to a registered bean, preserving the ordinary
// resolver precedence for direct calls.
func (r *Resolver) literalBeanReturn(pr *parser.ParseResult, c *parser.CallSite, expression, dir string) string {
	if pr == nil || !c.HasSpan || c.Caller == "" || int(c.StartByte) >= len(pr.Content) {
		return ""
	}

	tokens := allTokens(expression)
	if len(tokens) != 4 || tokens[1].Kind != parser.TokLParen || tokens[2].Kind != parser.TokIdent || tokens[3].Kind != parser.TokRParen {
		return ""
	}

	name := strings.ToLower(tokens[2].Value)
	if argumentOf(pr, c.Caller, name) != nil {
		return ""
	}

	write := singleBeanWrite(pr, name)
	if write == nil {
		return ""
	}

	if !r.beanWriteReaches(pr, c, write, name) && (write.Local || !r.specBeanSetup(pr, c, name)) {
		return ""
	}

	return r.registeredLiteralBean(write.Literal, dir)
}

// Include declarations and loop bindings, even though they have no RHS.
// A second possible binding prevents substitution.
func singleBeanWrite(pr *parser.ParseResult, name string) *parser.Assignment {
	var found *parser.Assignment

	rule := writeRule{scopes: []string{"variables", "local", "arguments"}}

	writes := pr.Assignments()
	for i := range writes {
		w := &writes[i]
		if w.Op == parser.AssignAttribute || !rule.takesTarget(targetSteps(w.Target), []string{name}) {
			continue
		}

		if found != nil || !assignsName(w, pr.Content, name) || !w.HasLiteral || !isIdent(w.Literal) {
			return nil
		}

		found = w
	}

	return found
}

// The write must be an unconditional statement in the same function or
// callback as the read. In particular, source order across closures does
// not imply execution order.
func (r *Resolver) beanWriteReaches(pr *parser.ParseResult, c *parser.CallSite, w *parser.Assignment, name string) bool {
	at := int(c.StartByte)
	if w.Value[1] >= at || w.Value[1] <= w.At {
		return false
	}

	start := -1

	funcs := pr.FunctionSpans()
	for i := range funcs {
		f := &funcs[i]
		if f.Params >= 0 && f.Body > start && at >= f.Body && at < f.BodyEnd {
			start = f.Body
		}
	}

	spans := r.closuresOf(pr)
	for i := range spans {
		span := &spans[i]
		if at <= span.from || at >= span.to {
			continue
		}

		if slices.Contains(span.params, name) {
			return false
		}

		start = max(start, span.from+1)
	}

	if start < 0 || w.Statement < start {
		return false
	}

	prefix := scriptTokens(pr.Content[start:w.Value[1]])
	// Use the same token bound as scriptProducerMethodsFrom.
	if len(prefix) >= 4096 {
		return false
	}

	plan := scriptProducerMethod(nil, prefix)
	for i := range plan.body {
		node := &plan.body[i]
		if node.kind != "set" {
			return false
		}

		if node.target == name || node.target == "local."+name || node.target == "variables."+name {
			return true
		}
	}

	return false
}

// A literal registration must identify one available component. The
// generic getBean("$1") fallback alone does not establish an ID.
func (r *Resolver) registeredLiteralBean(id, dir string) string {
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
