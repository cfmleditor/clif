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

	d := destructuringWalk{toks: toks, base: baseOffset, onDecl: func(name string, offset int) {
		addDestructuredVar(a, name, offset)
	}}

	return d.walk(i+1, 0)
}

// destructuringWrite records the variables an array pattern with no `var`
// writes, `[ first, ...rest ] = list`, and returns the index of its closing
// bracket, or -1 when the bracket at toks[i] opens no pattern of plain names.
func destructuringWrite(text string, toks []parser.Token, i, baseOffset int, a *funcScopeAnalysis) int {
	if i > 0 {
		switch toks[i-1].Kind {
		case parser.TokSemicolon, parser.TokLBrace, parser.TokRBrace:
		default:
			if !parser.NewlineEndsStatement(text, toks[i-1], toks[i]) {
				return -1
			}
		}
	}

	end := i + 1
	for ; tokAt(toks, end).Kind != parser.TokRBracket; end++ {
		if k := tokAt(toks, end).Kind; k != parser.TokIdent && k != parser.TokComma && k != parser.TokDot {
			return -1
		}
	}

	if tokAt(toks, end+1).Kind != parser.TokEquals || tokAt(toks, end+2).Kind == parser.TokEquals {
		return -1
	}

	for j := i + 1; j < end; j++ {
		if toks[j].Kind != parser.TokIdent || toks[j-1].Kind == parser.TokDot && toks[j-2].Kind == parser.TokIdent {
			continue // or the `first` of `local.first`
		}

		if low := strings.ToLower(toks[j].Value); low == "local" && j+2 < end && toks[j+1].Kind == parser.TokDot && toks[j+2].Kind == parser.TokIdent {
			a.localAssign[strings.ToLower(toks[j+2].Value)] = true
		} else if !reservedName(low) {
			a.bareWrites = append(a.bareWrites, identUse{name: toks[j].Value, offset: baseOffset + toks[j].Offset})
		}
	}

	return end
}

// destructuringWalk reads a destructuring declaration's tokens: onDecl gets
// every identifier it binds and onDefault, which may be nil, the tokens
// [from, to) of each default value.
type destructuringWalk struct {
	toks      []parser.Token
	base      int
	onDecl    func(name string, offset int)
	onDefault func(from, to int)
}

// walk reads the pattern (`{ a, b: alias, c = 1, ...rest }` or
// `[ first, ...tail ]`) opening at idx, and returns the index of its closing
// delimiter. Like the parser, it reads patterns no more than 8 deep.
func (d *destructuringWalk) walk(idx, depth int) int {
	toks, baseOffset, onDecl := d.toks, d.base, d.onDecl
	if idx >= len(toks) {
		return idx
	}

	openKind := toks[idx].Kind

	closeKind := parser.TokRBrace
	if openKind == parser.TokLBracket {
		closeKind = parser.TokRBracket
	}

	if depth >= 8 {
		return d.skipDefault(idx+1, closeKind)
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
			i = d.walk(i, depth+1) + 1

			if tokAt(toks, i).Kind == parser.TokEquals {
				i = d.skipDefault(i+1, closeKind)
			}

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
				i = d.walk(i+2, depth+1) + 1
			default:
				i += 2
			}

			if tokAt(toks, i).Kind == parser.TokEquals {
				i = d.skipDefault(i+1, closeKind)
			}

			continue
		}

		if tok.Kind == parser.TokIdent {
			onDecl(tok.Value, baseOffset+tok.Offset)
		}

		i++

		if tokAt(toks, i).Kind == parser.TokEquals {
			i = d.skipDefault(i+1, closeKind)
		}
	}

	return len(toks) - 1
}

// skipDefault returns the index of the ',' or closer ending the default value
// that starts at i, and reports the value's tokens.
func (d *destructuringWalk) skipDefault(i int, closeKind parser.TokenKind) int {
	toks, from := d.toks, i
	depth := 0

	for i < len(toks) {
		k := toks[i].Kind
		if depth == 0 && (k == parser.TokComma || k == closeKind) {
			break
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

	if d.onDefault != nil && from < i {
		d.onDefault(from, i)
	}

	return i
}
