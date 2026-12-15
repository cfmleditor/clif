package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

func neighborTokens(toks []parser.Token, i int) (prev2, prev, next parser.Token) {
	if i >= 2 {
		prev2 = toks[i-2]
	}

	if i >= 1 {
		prev = toks[i-1]
	}

	if i+1 < len(toks) {
		next = toks[i+1]
	}

	return prev2, prev, next
}

func addDestructuredVar(a *funcScopeAnalysis, name string, offset int) {
	low := strings.ToLower(name)
	if _, exists := a.vars[low]; !exists {
		a.vars[low] = offset
	}
}

// tryDestructuringScopeVar checks whether cur is a `var` starting a struct or
// array destructuring declaration; if so it records every bound local and
// returns the index of the closing delimiter (or -1 if not destructuring).
func tryDestructuringScopeVar(toks []parser.Token, i, baseOffset int, cur, next parser.Token, a *funcScopeAnalysis) int {
	if !strings.EqualFold(cur.Value, "var") || (next.Kind != parser.TokLBrace && next.Kind != parser.TokLBracket) {
		return -1
	}

	return walkDestructuringDecls(toks, i+1, baseOffset, func(name string, offset int) {
		addDestructuredVar(a, name, offset)
	})
}

// walkDestructuringDecls invokes onDecl for every bound identifier in a
// destructuring declaration (`var { a, b: alias, c = 1, ...rest } = x` or
// `var [ first, ...tail ] = arr`) starting at the opening `{` or `[` at idx,
// returning the index of the matching closing delimiter.
func walkDestructuringDecls(toks []parser.Token, idx, baseOffset int, onDecl func(name string, offset int)) int {
	if idx >= len(toks) {
		return idx
	}

	openKind := toks[idx].Kind

	closeKind := parser.TokRBrace
	if openKind == parser.TokLBracket {
		closeKind = parser.TokRBracket
	}

	i := idx + 1
	for i < len(toks) {
		tok := toks[i]
		if tok.Kind == closeKind {
			return i
		}

		if tok.Kind == parser.TokComma {
			i++

			continue
		}

		// Rest binding: `...rest`
		if tok.Kind == parser.TokDot && i+3 < len(toks) && toks[i+1].Kind == parser.TokDot && toks[i+2].Kind == parser.TokDot && toks[i+3].Kind == parser.TokIdent {
			onDecl(toks[i+3].Value, baseOffset+toks[i+3].Offset)
			i += 4

			continue
		}

		if openKind == parser.TokLBracket && (tok.Kind == parser.TokLBrace || tok.Kind == parser.TokLBracket) {
			i = walkDestructuringDecls(toks, i, baseOffset, onDecl) + 1

			continue
		}

		if tok.Kind != parser.TokIdent && tok.Kind != parser.TokString {
			i++

			continue
		}

		next := tokAt(toks, i+1)

		// Struct key:target rename or nested destructuring.
		if openKind == parser.TokLBrace && next.Kind == parser.TokColon {
			target := tokAt(toks, i+2)
			switch target.Kind {
			case parser.TokIdent:
				onDecl(target.Value, baseOffset+target.Offset)

				i += 3
			case parser.TokLBrace, parser.TokLBracket:
				i = walkDestructuringDecls(toks, i+2, baseOffset, onDecl) + 1
			default:
				i += 2
			}

			if tokAt(toks, i).Kind == parser.TokEquals {
				i = skipDestructuringDefaultToks(toks, i+1, closeKind)
			}

			continue
		}

		if tok.Kind == parser.TokIdent {
			onDecl(tok.Value, baseOffset+tok.Offset)
		}

		i++

		if tokAt(toks, i).Kind == parser.TokEquals {
			i = skipDestructuringDefaultToks(toks, i+1, closeKind)
		}
	}

	return len(toks) - 1
}

func skipDestructuringDefaultToks(toks []parser.Token, i int, closeKind parser.TokenKind) int {
	depth := 0

	for i < len(toks) {
		k := toks[i].Kind
		if depth == 0 && (k == parser.TokComma || k == closeKind) {
			return i
		}

		switch k {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth > 0 {
				depth--
			}
		default:
		}

		i++
	}

	return i
}
