package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestBox discovers the suite before beforeAll runs. A bean ID initialized
// by that hook can reach the deferred spec, never the discovery code.
func (r *Resolver) specBeanSetup(pr *parser.ParseResult, c *parser.CallSite, name string) bool {
	if !strings.EqualFold(pr.Extends, "testbox.system.BaseSpec") || !strings.EqualFold(c.Caller, "run") || !r.deferredBeanRead(pr, int(c.StartByte), name) {
		return false
	}

	hook := sameFileFunction(pr, "beforeAll")
	if hook == nil || len(hook.Arguments) != 0 {
		return false
	}

	plan := r.producerFor(hook)
	if plan == nil {
		return false
	}

	for i := range plan.body {
		node := &plan.body[i]

		if node.kind != "set" {
			return false
		}

		if node.target == name || node.target == "variables."+name {
			return true
		}
	}

	return false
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
