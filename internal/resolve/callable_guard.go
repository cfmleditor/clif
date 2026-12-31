package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Accept only a positive check of the identical field followed immediately
// by its invocation. Anchor to a parsed call even inside #...# in markup.
func callableGuard(pr *parser.ParseResult, call *parser.CallSite, at int) string {
	before := strings.TrimSpace(pr.Content[:at])
	if !strings.HasSuffix(before, "?") && !strings.HasSuffix(before, "=") {
		return ""
	}

	field := call.Variable + "." + call.FuncName

	guards := pr.CallsNamed("isCustomFunction", "isClosure")
	for i := range guards {
		guard := &guards[i]
		if !guard.HasSpan || guard.OnThis() || guard.Variable != "" || guard.Component != "" || guard.Caller != call.Caller || len(guard.Chain) != 0 {
			continue
		}

		start, end := int(guard.StartByte), int(guard.EndByte)
		if end > at || start >= end || at-start > 1024 {
			continue
		}

		head, ok := strings.CutSuffix(strings.TrimSpace(pr.Content[:start]), "(")
		if !ok || wheelsTokens(pr.Content[start:end]) != wheelsTokens(guard.FuncName+"("+field+")") {
			continue
		}

		tail := strings.TrimSpace(pr.Content[end:at])
		if tail == "?" || hasWordSuffix(strings.TrimSpace(head), "if") && immediateCallbackAssignment(tail, field) {
			return pr.Content[start:end]
		}
	}

	return ""
}

// Only a plain target with a literal key can precede the RHS. A computed
// key, intervening statement or another condition could change the field.
func immediateCallbackAssignment(tail, field string) bool {
	normalized := wheelsTokens(tail)
	if strings.HasPrefix(tail, "||") {
		var ok bool

		normalized, ok = strings.CutPrefix(normalized, wheelsTokens("||isClosure("+field+")"))
		if !ok {
			return false
		}
	}

	t := producerTokens(normalized)

	return len(t) == 7 && t[0].Value == ")" && t[1].Value == "{" && t[2].Kind == parser.TokIdent && t[3].Value == "[" && t[4].Kind == parser.TokString && !strings.Contains(t[4].Value, "#") && t[5].Value == "]" && t[6].Value == "="
}
