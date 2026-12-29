// The script form of a loop's condition, a string that is an expression.

package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// maxConditionTag is how far before a condition its `loop` is looked for.
const maxConditionTag = 512

// IsLoopCondition reports whether the string literal at src[at:] is the
// condition of a loop, `loop condition="i lt 3" {`,
// `cfloop( condition = "i lt 3" ) {` or `<cfloop condition="i lt 3">`: an
// expression, with hashes or without.
func IsLoopCondition(src string, at int) bool {
	i := trimSpaceBack(src, at)
	if i == 0 || src[i-1] != '=' && src[i-1] != ':' {
		return false
	}

	i = trimSpaceBack(src, i-1)

	name := i - len("condition")
	if name <= 0 || !strings.EqualFold(src[name:i], "condition") || lex.IsWord(src[name-1]) {
		return false
	}

	return inLoopTag(src[max(0, name-maxConditionTag):name])
}

// inLoopTag reports whether before, which ends in the attributes of a tag or
// the arguments of a call, ends in a loop's. It reads backwards from that end,
// known to be code: before may begin inside a string or a comment, where a read
// from its start would take code for text.
func inLoopTag(before string) bool {
	depth := 0
	next := byte(0) // what follows the word being read, white space aside

	for i := len(before) - 1; i >= 0; i-- {
		c := before[i]

		switch {
		case lex.IsRegexpSpace(c):
			continue
		case lex.IsQuote(c):
			open := strings.LastIndexByte(before[:i], c)
			if open < 0 {
				return false
			}

			i = open
		case c == ')' || c == ']':
			depth++
		case c == '(' || c == '[':
			if depth == 0 {
				word, prev := wordBefore(before, trimSpaceBack(before, i))

				return c == '(' && isLoopTagName(word) && prev != '.'
			}

			depth--
		case depth == 0 && (c == ';' || c == '{' || c == '}'):
			return false
		case lex.IsWord(c):
			word, prev := wordBefore(before, i+1)
			i -= len(word) - 1

			// An attribute follows the tag's name: `loop = 1` is a value, and
			// so is the `loop` of `index=loop`.
			if depth == 0 && isLoopTagName(word) && (next == 0 || lex.IsIdent(next)) && prev != '.' && prev != '=' && prev != ':' {
				return true
			}

			c = before[i]
		}

		next = c
	}

	return false
}

// wordBefore is the word that ends at end of s, and the byte before it, white
// space aside; 0 at the start of s.
func wordBefore(s string, end int) (word string, prev byte) {
	start := end
	for start > 0 && lex.IsWord(s[start-1]) {
		start--
	}

	if at := trimSpaceBack(s, start); at > 0 {
		prev = s[at-1]
	}

	return s[start:end], prev
}

func isLoopTagName(word string) bool {
	return strings.EqualFold(word, "loop") || strings.EqualFold(word, "cfloop") || strings.EqualFold(word, "cfwhile")
}

// trimSpaceBack is where the space before src[at:] begins.
func trimSpaceBack(src string, at int) int {
	for at > 0 && lex.IsRegexpSpace(src[at-1]) {
		at--
	}

	return at
}
