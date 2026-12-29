// The script form of a loop's condition, a string that is an expression.

package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// maxConditionTag is how far before a condition its `loop` is looked for.
const maxConditionTag = 512

// IsLoopCondition reports whether the string literal at src[at:] is the
// condition of a loop written in script, `loop condition="i lt 3" {` or
// `cfloop( condition = "i lt 3" ) {`: an expression, with hashes or without.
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

	before := src[max(0, name-maxConditionTag):name]
	if cut := strings.LastIndexAny(before, ";{}"); cut >= 0 {
		before = before[cut+1:]
	}

	for end := len(before) - 1; end >= len("loop"); end-- {
		if lex.IsWord(before[end]) || !strings.EqualFold(before[end-len("loop"):end], "loop") {
			continue
		}

		start := end - len("loop")
		if start >= 2 && lex.HasPrefixFold(before[start-2:], "cf") {
			start -= 2
		}

		if start > 0 && (lex.IsWord(before[start-1]) || before[start-1] == '.') {
			continue
		}

		// An attribute or the ( follows the tag's name: `loop = 1` is a value.
		rest := strings.TrimLeft(before[end:], " \t\r\n")

		return rest == "" || rest[0] == '(' || lex.IsIdent(rest[0])
	}

	return false
}

// trimSpaceBack is where the space before src[at:] begins.
func trimSpaceBack(src string, at int) int {
	for at > 0 && lex.IsRegexpSpace(src[at-1]) {
		at--
	}

	return at
}
