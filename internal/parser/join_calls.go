package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// JoinCalls is expr without the white space between a called name and its
// opening parenthesis: `createObject ( "component", "x" )` is the call
// `createObject( "component", "x" )` is, and what reads an expression as text
// looks for the second. Strings are left alone, and so is a word that is an
// operator or a keyword, whose parenthesis opens a group.
func JoinCalls(expr string) string {
	if !spacedCall(expr) {
		return expr
	}

	var b strings.Builder

	b.Grow(len(expr))

	from := 0

	for i := 0; i < len(expr); i++ {
		c := expr[i]
		if c == '"' || c == '\'' {
			end := strings.IndexByte(expr[i+1:], c)
			if end < 0 {
				break
			}

			i += end + 1

			continue
		}

		if c != '(' {
			continue
		}

		name := lex.TrimRightRegexpSpace(expr[from:i])
		if len(name) == i-from || !endsInCalledName(name) {
			continue
		}

		b.WriteString(name)

		from = i
	}

	b.WriteString(expr[from:])

	return b.String()
}

// spacedCall reports whether expr has white space right before a "(".
func spacedCall(expr string) bool {
	for i := 1; i < len(expr); i++ {
		if expr[i] == '(' && isWhitespace(expr[i-1]) {
			return true
		}
	}

	return false
}

// endsInCalledName reports whether text ends in a name that a "(" after it
// calls.
func endsInCalledName(text string) bool {
	start := len(text)
	for start > 0 && lex.IsIdent(text[start-1]) {
		start--
	}

	word := text[start:]
	if word == "" || word[0] >= '0' && word[0] <= '9' {
		return false
	}

	if start > 0 && text[start-1] == '.' {
		return true
	}

	var buf foldScratch

	switch string(buf.lowerFold(word)) {
	case "and", "or", "not", "xor", "eqv", "imp", "is", "eq", "neq", "equal", "equals",
		"gt", "lt", "gte", "lte", "ge", "le", "than", "to", "greater", "less", "contains", "mod",
		"in", "new", "return", "if", "else", "for", "while", "switch", "catch", "case", "var", "function", "throw":
		return false
	default:
		return true
	}
}
