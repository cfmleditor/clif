package parser

import "strings"

// NamedArgument finds where the call whose arguments begin in text, at its
// first `(`, passes the argument name by its name: `( title="a" )` or
// `( title: "a" )`. It returns -1 when the call does not.
func NamedArgument(text, name string) int {
	var (
		sc     = NewScanner(text)
		depth  int
		named  = -1 // the argument's name, when all that is read of it is one
		starts bool // whether an argument may start here
	)

	for {
		t := sc.NextSkipComments()
		if t.Kind == TokEOF || depth == 0 && t.Kind != TokLParen {
			return -1
		}

		if named >= 0 && (t.Kind == TokEquals || t.Kind == TokColon) {
			return named
		}

		named = -1

		if starts && t.Kind == TokIdent && strings.EqualFold(t.Value, name) {
			named = t.Offset
		}

		starts = false

		switch t.Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
			starts = depth == 1
		case TokRParen, TokRBracket, TokRBrace:
			depth--
			if depth == 0 {
				return -1
			}
		case TokComma:
			starts = depth == 1
		default:
		}
	}
}
