package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// An optional callback may be protected by an early return at function
// entry. Only accept a direct call after the guard, with no intervening
// reference to the receiver or deferred callback boundary.
func callbackExit(pr *parser.ParseResult, c *parser.CallSite) bool {
	if pr == nil || !c.HasSpan || c.Caller == "" || len(c.Chain) != 0 || int(c.StartByte) > len(pr.Content) {
		return false
	}

	scope, field, ok := strings.Cut(strings.ToLower(c.Variable), ".")
	if !ok || (scope != "arguments" && scope != "variables") || !isIdent(field) {
		return false
	}

	at, ok := receiverWrittenBefore(pr.Content, int(c.StartByte), c.Variable)
	if !ok {
		return false
	}

	spans := pr.FunctionSpans()
	for i := range spans {
		s := &spans[i]
		if s.Params < 0 || s.Body < 0 || s.Body >= at || s.BodyEnd <= at || s.Name != c.Caller {
			continue
		}

		prefix := pr.Content[s.Body:at]
		if len(prefix) > 4096 || !mentions(prefix, "structKeyExists") {
			return false
		}

		check := `!structKeyExists(` + c.Variable + `,"` + c.FuncName + `")){return;}`
		body := wheelsTokens(prefix)

		rest, found := strings.CutPrefix(body, wheelsTokens("if("+check))
		if !found {
			rest, found = strings.CutPrefix(body, wheelsTokens("if(!isObject("+c.Variable+")||"+check))
		}

		if !found || hasWrittenFunc(pr, "structKeyExists") || hasWrittenFunc(pr, "isObject") || strings.Contains(rest, "#") {
			return false
		}

		return callbackSetup(rest, scope, field)
	}

	return false
}

func callbackSetup(rest, scope, field string) bool {
	depth := 0

	for token := range strings.SplitSeq(rest, "\t") {
		switch token {
		case scope, field, "function", "=>", ">", "case", "default":
			return false
		case "{":
			depth++
		case "}":
			depth--
			if depth < 0 {
				return false
			}
		}
	}

	return depth == 0 && (rest == "" || strings.HasSuffix(rest, ";\t") || strings.HasSuffix(rest, "}\t"))
}
