package parser

// parseDestructuringVarDecl parses struct and array destructuring variable
// declarations:
//
//	var { a, b: alias, c = "default", user: { name }, ...rest } = obj;
//	var [ first, second = 0, ...tail ] = arr;
//
// Every bound identifier is recorded via declareVar so go-to-definition, local
// scope lookup, and variable-shadowing checks see destructured locals.
func (p *scriptParser) parseDestructuringVarDecl(openTok Token, scope Scope, depth int) {
	if depth >= 8 {
		return
	}

	closeKind := TokRBrace
	if openTok.Kind == TokLBracket {
		closeKind = TokRBracket
	}

	for {
		// A pattern still being typed ends at the ';' or the closer that is
		// not its own, left for the statement and block around it.
		if strayInPattern(p.sc.PeekSkipComments().Kind, closeKind) {
			return
		}

		tok := p.sc.NextSkipComments()
		if tok.Kind == TokEOF || tok.Kind == closeKind {
			return
		}

		if tok.Kind == TokComma {
			continue
		}

		// Rest binding: `...rest`
		if tok.Kind == TokDot && p.consumeRestDots() {
			if rest := p.sc.NextSkipComments(); rest.Kind == TokIdent {
				p.declareVar(rest, scope)
			}

			continue
		}

		// Nested array/struct destructuring in array position: `var [ [a, b], { c } ] = x`
		if openTok.Kind == TokLBracket && (tok.Kind == TokLBrace || tok.Kind == TokLBracket) {
			p.parseDestructuringVarDecl(tok, scope, depth+1)

			if p.sc.PeekSkipComments().Kind == TokEquals {
				p.sc.NextSkipComments()
				p.skipDestructuringDefault(closeKind)
			}

			continue
		}

		if tok.Kind != TokIdent && tok.Kind != TokString {
			continue
		}

		peek := p.sc.PeekSkipComments()

		// Struct key:target rename or nested pattern (`{ key: alias }` or `{ key: { nested } }`).
		if openTok.Kind == TokLBrace && peek.Kind == TokColon {
			p.sc.NextSkipComments() // consume ':'

			target := p.sc.NextSkipComments()
			switch target.Kind {
			case TokIdent:
				p.declareVar(target, scope)
			case TokLBrace, TokLBracket:
				p.parseDestructuringVarDecl(target, scope, depth+1)
			default:
			}

			if p.sc.PeekSkipComments().Kind == TokEquals {
				p.sc.NextSkipComments()
				p.skipDestructuringDefault(closeKind)
			}

			continue
		}

		if tok.Kind == TokIdent {
			p.declareVar(tok, scope)
		}

		if peek.Kind == TokEquals {
			p.sc.NextSkipComments() // consume '='
			p.skipDestructuringDefault(closeKind)
		}
	}
}

// strayInPattern reports whether k cannot stand in a destructuring pattern
// closed by closeKind.
func strayInPattern(k, closeKind TokenKind) bool {
	switch k {
	case TokSemicolon, TokRBrace, TokRBracket, TokRParen:
		return k != closeKind
	default:
		return false
	}
}

// skipDestructuringDefault consumes a default value up to the next top-level
// ',' or closing delimiter, recording the calls written in it as skipDefault
// does for an argument's.
func (p *scriptParser) skipDestructuringDefault(closeKind TokenKind) {
	depth := 0

	for {
		peek := p.sc.PeekSkipComments()
		if peek.Kind == TokEOF {
			return
		}

		if depth == 0 && (peek.Kind == TokComma || peek.Kind == closeKind || strayInPattern(peek.Kind, closeKind)) {
			return
		}

		tok := p.sc.NextSkipComments()
		switch tok.Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			if depth > 0 {
				depth--
			}
		case TokIdent:
			p.scanNestedCall(tok)
		case TokString:
			p.handleLiteralToken(tok)
		default:
		}
	}
}
