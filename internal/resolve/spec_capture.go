package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// A describe-local placeholder is captured by both beforeEach and it. The
// ordinary ref for the constructor is visible only inside the setup closure.
// Require sibling callbacks and one unconditional construction in the setup.
func (r *Resolver) capturedSpecLocal(name string, pr *parser.ParseResult, call *parser.CallSite) string {
	if call == nil || !call.HasSpan || strings.ContainsAny(name, ".[") || (!strings.EqualFold(pr.Extends, "wheels.WheelsTest") && !strings.EqualFold(pr.Extends, "testbox.system.BaseSpec")) {
		return ""
	}

	spans := r.closuresOf(pr)
	enclosing := func(offset int) *closureSpan {
		var best *closureSpan

		for i := range spans {
			s := &spans[i]
			if offset >= s.from && offset < s.to && (best == nil || s.from > best.from) {
				best = s
			}
		}

		return best
	}
	isCallback := func(s *closureSpan, fn string) bool {
		if s == nil || slices.Contains(s.params, strings.ToLower(name)) {
			return false
		}

		p := pr.InnermostCallAround(s.functionFrom, s.to)

		return p != nil && !p.Resolved && len(p.Chain) == 0 && strings.EqualFold(p.FuncName, fn)
	}

	test := enclosing(int(call.StartByte))
	if isCallback(test, "expect") {
		test = enclosing(test.functionFrom)
	}

	if !isCallback(test, "it") {
		return ""
	}

	suite := enclosing(test.functionFrom)
	if !isCallback(suite, "describe") {
		return ""
	}

	var decl, setup *parser.Assignment

	for _, a := range writesTo(pr.Assignments(), name, writeRule{compound: true, scopes: []string{"local", "arguments"}}) {
		if a.At < suite.from || a.At >= suite.to {
			continue
		}

		if !strings.EqualFold(a.Target, name) {
			return ""
		}

		switch {
		case decl == nil && a.Local && a.HasLiteral && a.Literal == "" && enclosing(a.At) == suite:
			decl = a
		case decl != nil && setup == nil && !a.Local && a.StartsStatement() && a.Operator == "=":
			setup = a
		default:
			return ""
		}
	}

	if setup == nil {
		return ""
	}

	hook := enclosing(setup.At)
	if !isCallback(hook, "beforeEach") || enclosing(hook.functionFrom) != suite || hook.to > test.functionFrom {
		return ""
	}

	if setup.At <= hook.from || setup.Value[1] >= hook.to || setup.Value[1] <= setup.At {
		return ""
	}

	before := strings.TrimSpace(pr.Content[hook.from+1 : setup.At])

	after := strings.TrimSpace(pr.Content[setup.Value[1] : hook.to-1])
	if before != "" || (after != "" && after != ";") {
		return ""
	}

	rhs := setup.ValueText(pr.Content)

	match := newComponent(rhs)
	if match == nil || strings.Contains(match[1], "#") {
		return ""
	}

	args := allTokens(rhs[len(match[0])-1:])
	if len(args) == 0 || producerGroupEnd(args, 0, parser.TokLParen, parser.TokRParen) != len(args)-1 {
		return ""
	}

	return match[1]
}
