package parser

import "strings"

// TagAttrAt is the CF tag in the page that holds offset at, and the attribute
// whose name does ("" when no name does).
func TagAttrAt(content string, at int) (tag, attr string) {
	tags := CFTags(content)

	for i := range tags {
		t := &tags[i]
		if at >= t.End || t.Close {
			continue
		}

		if at < t.Start {
			break
		}

		scan := newAttrScanner(t.text, cfAttrs)

		for {
			a, more := scan.next()
			if !more || a.nameStart > at-t.Start {
				return t.Name, ""
			}

			if at-t.Start < a.nameEnd {
				return t.Name, t.text[a.nameStart:a.nameEnd]
			}
		}
	}

	return "", ""
}

// ScriptTagAt is the script form of a tag that the word at offset at belongs
// to: `lock name="l" timeout=5 { … }`, `transaction { … }`, `include "x";` or
// `cfhttp( url=u )`. The tag's name is as written, without a cf prefix it was
// not given, and attr is the word when it names an attribute ("" when it is the
// tag's own name). Both are "" outside script, and for any other word.
func ScriptTagAt(content string, at int) (tag, attr string) {
	for _, r := range ClassifyRegions(content) {
		if r.Kind != RegionScript || at < r.Offset || at >= r.Offset+len(r.Text) {
			continue
		}

		// The token after the word says what it is: two more are read.
		src := r.Text
		at -= r.Offset
		toks := make([]Token, 0, at/4+4)
		sc := NewScriptScanner(src)
		word := -1

		for t := sc.NextSkipComments(); t.Kind != TokEOF; t = sc.NextSkipComments() {
			toks = append(toks, t)

			if word < 0 && t.Offset+len(t.Value) > at {
				word = len(toks) - 1
			}

			if word >= 0 && len(toks) > word+2 {
				break
			}
		}

		if word < 0 || toks[word].Kind != TokIdent || toks[word].Offset > at {
			return "", ""
		}

		return scriptTagOf(src, toks, word)
	}

	return "", ""
}

// scriptTagOf is ScriptTagAt for the word toks[i] of src.
func scriptTagOf(src string, toks []Token, i int) (tag, attr string) {
	kind := func(at int) TokenKind {
		if at < 0 || at >= len(toks) {
			return TokEOF
		}

		return toks[at].Kind
	}

	if startsScriptStatement(src, toks, i) {
		switch kind(i + 1) {
		case TokLBrace, TokString:
			return toks[i].Value, ""
		case TokIdent:
			if kind(i+2) == TokEquals {
				return toks[i].Value, ""
			}
		default:
		}
	}

	if next := kind(i + 1); next != TokEquals && next != TokColon || kind(i-1) == TokDot {
		return "", ""
	}

	// Back over the attributes before it, their values' brackets closed.
	depth := 0

	for j := i - 1; j >= 0; j-- {
		switch toks[j].Kind {
		case TokRParen, TokRBracket, TokRBrace:
			depth++
		case TokLParen, TokLBracket, TokLBrace:
			depth--
			if depth >= 0 {
				// A block, not a struct given as a value: the tag it is the
				// body of ends there.
				if depth == 0 && toks[j].Kind == TokLBrace && kind(j-1) != TokEquals && kind(j-1) != TokColon {
					return "", ""
				}

				continue
			}

			if toks[j].Kind == TokLParen && kind(j-1) == TokIdent && kind(j-2) != TokDot && len(toks[j-1].Value) > 2 && strings.EqualFold(toks[j-1].Value[:2], "cf") {
				return toks[j-1].Value, toks[i].Value
			}

			return "", ""
		case TokSemicolon:
			if depth == 0 {
				return "", ""
			}
		case TokIdent:
			if depth == 0 && kind(j+1) == TokIdent && kind(j+2) == TokEquals &&
				startsAttributes(classify(toks[j].Value), classify(toks[j+1].Value)) && startsScriptStatement(src, toks, j) {
				return toks[j].Value, toks[i].Value
			}
		default:
		}
	}

	return "", ""
}

// startsScriptStatement reports whether a statement can begin at toks[i]: at
// the start, after a ";", a brace, a ")" or a ":", or on a new line that does
// not go on with the last one's value.
func startsScriptStatement(src string, toks []Token, i int) bool {
	if i == 0 {
		return true
	}

	prev := toks[i-1]

	switch prev.Kind {
	case TokSemicolon, TokLBrace, TokRBrace, TokRParen:
		return true
	case TokEquals, TokComma, TokDot, TokColon, TokLParen, TokLBracket:
		return false
	default:
		return strings.Contains(src[prev.Offset+len(prev.Value):toks[i].Offset], "\n")
	}
}
