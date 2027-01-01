package refs

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// mayUse reports what the text of content allows of name (lowercased): that it
// is called there (call), and that it is used without a call (other: named in
// an attribute or a string, or passed on as a value). A file that allows
// neither is not parsed for the name's uses, which most files that only
// mention it are otherwise.
//
// The name stands as a whole word, followed by what can follow it in one: `(`,
// or a comment before that; the quote that ends a name given as a string; or
// the end of an argument or of a statement.
func mayUse(content, name string) (call, other bool) {
	for from := 0; from < len(content) && (!call || !other); {
		i := lex.IndexFold(content[from:], name)
		if i < 0 {
			break
		}

		start := from + i
		end := start + len(name)
		from = start + 1

		if start > 0 && lex.IsIdent(content[start-1]) {
			continue
		}

		before := content[:start]
		if isMethodAttr(before) {
			other = true

			continue
		}

		// The end of the line may be the end of the statement, and a comment
		// may stand before either.
		next := lex.SkipSpace(content, end)
		if next == len(content) || content[next] == '/' || strings.IndexByte(content[end:next], '\n') >= 0 {
			other = other || mayStandAsValue(before)
		}

		if next == len(content) {
			break
		}

		switch content[next] {
		case '(', '/', '<':
			call = call || !isDeclared(before)
		case '"', '\'':
			other = other || !isDeclared(before)
		case ')', ',', ';', ']', '}', '>', '?', ':':
			other = other || mayStandAsValue(before)
		}
	}

	return call, other
}

// mayStandAsValue reports whether a word after before can be a whole argument,
// or what is assigned or returned.
func mayStandAsValue(before string) bool {
	trimmed := trimSpaceRight(before)

	return trimmed != "" && strings.IndexByte(".(,=:[?", trimmed[len(trimmed)-1]) >= 0 || endsInWord(trimmed, "return") || endsInWord(trimmed, "cfreturn")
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
