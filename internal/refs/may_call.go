package refs

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// mayCall reports whether content may hold a call of name (lowercased): the
// name as a whole word, followed by what can follow it in one, `(`, the quote
// that ends a name given as a string (<cfinvoke method="save">,
// invoke(o, "save")) or a comment, and not declared there. A file without
// one is not parsed for the name's calls, which most files that only mention
// it are otherwise.
func mayCall(content, name string) bool {
	for from := 0; from < len(content); {
		i := lex.IndexFold(content[from:], name)
		if i < 0 {
			return false
		}

		start := from + i
		end := start + len(name)
		from = start + 1

		if start > 0 && lex.IsIdent(content[start-1]) {
			continue
		}

		before := content[:start]
		if isMethodAttr(before) || callFollows(content, end) && !isDeclared(before) {
			return true
		}
	}

	return false
}

// callFollows reports whether what is at end, past any whitespace, can follow
// a called name.
func callFollows(content string, end int) bool {
	i := lex.SkipSpace(content, end)

	return i < len(content) && strings.IndexByte("(\"'/<", content[i]) >= 0
}

// isMethodAttr reports whether before ends in `method=`: <cfinvoke method=save>
// needs no quotes.
func isMethodAttr(before string) bool {
	attr, ok := strings.CutSuffix(trimSpaceRight(before), "=")

	return ok && endsInWord(trimSpaceRight(attr), "method")
}

// isDeclared reports whether before ends in `function ` or `name="`, so that
// what follows is the name of a function or an argument declared.
func isDeclared(before string) bool {
	// On the same line: the word may end a comment on the line above a call.
	if trimmed := strings.TrimRight(before, " \t"); trimmed != before {
		return endsInWord(trimmed, "function")
	}

	unquoted := strings.TrimRight(before, "\"'")
	if unquoted == before {
		return false
	}

	attr, ok := strings.CutSuffix(trimSpaceRight(unquoted), "=")

	return ok && endsInWord(trimSpaceRight(attr), "name")
}

func trimSpaceRight(s string) string { return strings.TrimRight(s, " \t\r\n") }

// endsInWord reports whether s ends in word, ignoring case, as a whole word.
func endsInWord(s, word string) bool {
	at := len(s) - len(word)

	return at >= 0 && strings.EqualFold(s[at:], word) && (at == 0 || !lex.IsIdent(s[at-1]))
}
