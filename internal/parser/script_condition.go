// The script form of a loop's condition, a string that is an expression.

package parser

import (
	"slices"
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

	before := src[max(0, name-maxConditionTag):name]

	sc := NewSourceScanner(before)

	var toks []Token

	for t := sc.NextSkipComments(); t.Kind != TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	depth := 0

	for j := range slices.Backward(toks) {
		switch toks[j].Kind {
		case TokRParen, TokRBracket:
			depth++
		case TokLParen:
			if depth > 0 {
				depth--

				continue
			}

			return j > 0 && toks[j-1].Kind == TokIdent &&
				(j < 2 || toks[j-2].Kind != TokDot) &&
				isLoopTagName(toks[j-1].Value)
		case TokLBracket:
			if depth > 0 {
				depth--
			} else {
				return false
			}
		case TokSemicolon, TokLBrace, TokRBrace:
			if depth == 0 {
				return false
			}
		case TokIdent:
			if depth != 0 || !isLoopTagName(toks[j].Value) {
				continue
			}

			if j > 0 && (toks[j-1].Kind == TokDot || toks[j-1].Kind == TokEquals || toks[j-1].Kind == TokColon) {
				continue
			}

			// Statement-form loop (`loop label="x" condition="i lt 3"` or `<cfloop condition="...">`):
			// the loop keyword is immediately followed by an attribute identifier or precedes `condition`.
			if j == len(toks)-1 || toks[j+1].Kind == TokIdent {
				return true
			}
		default:
		}
	}

	return false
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
