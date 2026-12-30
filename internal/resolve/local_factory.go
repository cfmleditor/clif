package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// localFactory is what calling method, a function the enclosing function or
// closure holds in a variable of its own, returns: `var make = function(){
// return new User(); }` and then `make()`. Every path of its body must return
// a component known without the call's arguments. A second write to the
// variable, or a closure's parameter of the same name, leaves the result
// unknown.
func (r *Resolver) localFactory(pr *parser.ParseResult, method string, line uint32, caller, baseDir string, depth int) string {
	if pr == nil || method == "" {
		return ""
	}

	scope, ok := enclosingScope(pr, line)
	if !ok {
		return ""
	}

	a, _, ok := lastAssignmentNamed(pr, method, scope.Start, int(line))
	if !ok || !a.Local {
		return ""
	}

	rhs := a.ValueText(pr.Content)
	if !strings.Contains(rhs, "=>") && !strings.Contains(strings.ToLower(rhs), "function") {
		return ""
	}

	// The body reading its own function's result is read once more for each
	// call it finds in itself: `var f = () => f();`.
	if depth >= maxAssignedDepth {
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

	if owner != nil && int(line) >= owner.end {
		return ""
	}

	for _, write := range writesTo(pr.Assignments(), method, writeRule{compound: true, scopes: []string{"local"}}) {
		if write.At == a.At {
			continue
		}

		if owner != nil && write.At > owner.from && write.At < owner.to || owner == nil && write.Line >= scope.Start && write.Line <= scope.End {
			return ""
		}
	}

	return r.callbackReturns(producerTokens(rhs), a.Line, caller, pr, baseDir, depth, nil)
}
