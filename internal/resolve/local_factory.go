package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// localFactory recognises a captured arrow function with a single direct
// construction as its entire body. A later write, parameter shadow, or
// assignment in a sibling closure leaves the result unknown.
func (r *Resolver) localFactory(pr *parser.ParseResult, method string, line uint32) string {
	if pr == nil || method == "" {
		return ""
	}

	scope, ok := enclosingScope(pr, line)
	if !ok {
		return ""
	}

	a, _, ok := lastAssignmentTo(pr.Assignments(), pr.Content, method, scope.Start, int(line))
	if !ok || !a.Local {
		return ""
	}

	rhs := a.ValueText(pr.Content)
	if !strings.Contains(rhs, "=>") {
		return ""
	}

	var owner *closureSpan

	spans := r.closuresOf(pr)
	for i := range spans {
		s := &spans[i]
		if s.from < a.At && a.At < s.to && (owner == nil || s.from > owner.from) {
			owner = s
		}

		if s.start <= int(line) && int(line) <= s.end && slices.Contains(s.params, strings.ToLower(method)) {
			return ""
		}
	}

	if owner == nil || int(line) >= owner.end {
		return ""
	}

	for _, write := range writesTo(pr.Assignments(), method, writeRule{compound: true, scopes: []string{"local"}}) {
		if write.At > owner.from && write.At < owner.to && write.At != a.At {
			return ""
		}
	}

	tokens := allTokens(rhs)
	if len(tokens) < 10 || tokens[0].Kind != parser.TokLParen {
		return ""
	}

	end := producerGroupEnd(tokens, 0, parser.TokLParen, parser.TokRParen)
	if end < 1 || end+5 >= len(tokens) || tokens[end+1].Kind != parser.TokEquals || tokens[end+2].Kind != parser.TokGT || tokens[end+3].Kind != parser.TokLBrace || !isWord(tokens[end+4], "return") || tokens[len(tokens)-1].Kind != parser.TokRBrace {
		return ""
	}

	expr := strings.TrimSpace(rhs[tokens[end+5].Offset:tokens[len(tokens)-1].Offset])

	expr = strings.TrimSpace(strings.TrimSuffix(expr, ";"))
	if m := createdComponent(expr); m != nil && strings.TrimSpace(expr[len(m[0]):]) == ")" && isElementBase(m[1]) {
		return m[1]
	}

	if m := newComponent(expr); m != nil && isElementBase(m[1]) {
		args := allTokens(expr[len(m[0])-1:])
		if len(args) > 0 && producerGroupEnd(args, 0, parser.TokLParen, parser.TokRParen) == len(args)-1 {
			return m[1]
		}
	}

	return ""
}
