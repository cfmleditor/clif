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

	tag, _, _ = scriptTagBefore(src, toks, i)
	if tag == "" {
		return "", ""
	}

	return tag, toks[i].Value
}

// scriptTagBefore is the tag written in script that an attribute standing at
// toks[i] would be one of, going back over the attributes before it, whose
// names are given: a tag called as a function (`cfhttp( url=u, …`, whose name
// is toks[at]), or a statement (`lock name="l" …`). It is "" where an attribute
// has no place.
func scriptTagBefore(src string, toks []Token, i int) (tag string, at int, given []string) {
	kind := func(at int) TokenKind {
		if at < 0 || at >= len(toks) {
			return TokEOF
		}

		return toks[at].Kind
	}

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
					return "", 0, nil
				}

				continue
			}

			if toks[j].Kind == TokLParen && kind(j-1) == TokIdent && kind(j-2) != TokDot && len(toks[j-1].Value) > 2 && strings.EqualFold(toks[j-1].Value[:2], "cf") {
				return toks[j-1].Value, j - 1, given
			}

			return "", 0, nil
		case TokSemicolon:
			if depth == 0 {
				return "", 0, nil
			}
		case TokIdent:
			if depth != 0 {
				continue
			}

			if next := kind(j + 1); j+1 < i && (next == TokEquals || next == TokColon) {
				given = append(given, toks[j].Value)
			}

			if kind(j+1) == TokIdent && kind(j+2) == TokEquals &&
				startsAttributes(classify(toks[j].Value), classify(toks[j+1].Value)) && startsScriptStatement(src, toks, j) {
				return toks[j].Value, j, given
			}
		default:
		}
	}

	return "", 0, nil
}

// ScriptTagAttr is where a cursor stands in a tag written in script.
type ScriptTagAttr struct {
	// Tag is the tag's name as written, `lock` or `cfhttp`.
	Tag string
	// Value is the attribute whose quoted value holds the cursor, or "" where
	// an attribute's name goes. The string of `include "x.cfm"` is its template.
	Value string
	// Given is the attributes the tag has besides the one being named.
	Given []string
	// Valued is whether an "=" already follows the name.
	Valued bool
}

// ScriptTagAttrAt is the tag written in script that has the cursor at offset at
// among its attributes, regions being the page's.
func ScriptTagAttrAt(regions []Region, at int) (ScriptTagAttr, bool) {
	for i := range regions {
		r := &regions[i]
		if r.Kind == RegionScript && at > r.Offset && at <= r.Offset+len(r.Text) {
			return scriptTagAttrIn(r.Text, at-r.Offset)
		}
	}

	return ScriptTagAttr{}, false
}

func scriptTagAttrIn(src string, at int) (ScriptTagAttr, bool) {
	// More of the tag's attributes may follow the cursor.
	const after = 64

	toks := make([]Token, 0, at/4+after)
	sc := NewScriptScanner(src)
	cur := -1 // the token at or after the cursor

	for t := sc.NextSkipComments(); t.Kind != TokEOF && (cur < 0 || len(toks) < cur+after); t = sc.NextSkipComments() {
		toks = append(toks, t)

		if cur < 0 && t.Offset+len(t.Value) >= at && (t.Offset >= at || t.Kind == TokIdent || t.Kind == TokString && t.Offset+len(t.Value) > at) {
			cur = len(toks) - 1
		}
	}

	if cur < 0 {
		cur = len(toks)
	}

	inside := cur < len(toks) && toks[cur].Offset < at

	if inside && toks[cur].Kind == TokString {
		// `include "x.cfm";` gives the template with no name.
		if cur > 0 && identEq(toks[cur-1].Value, "include") && toks[cur-1].Kind == TokIdent && startsScriptStatement(src, toks, cur-1) {
			return ScriptTagAttr{Tag: toks[cur-1].Value, Value: "template"}, true
		}

		if cur < 3 || toks[cur-1].Kind != TokEquals && toks[cur-1].Kind != TokColon || toks[cur-2].Kind != TokIdent {
			return ScriptTagAttr{}, false
		}

		tag, _, _ := scriptTagBefore(src, toks, cur-2)

		return ScriptTagAttr{Tag: tag, Value: toks[cur-2].Value}, tag != ""
	}

	next := cur
	if inside {
		next++
	}

	out := ScriptTagAttr{Valued: inside && next < len(toks) && (toks[next].Kind == TokEquals || toks[next].Kind == TokColon)}

	if cur == 0 || inComment(src, toks, cur, at) {
		return ScriptTagAttr{}, false
	}

	// What follows says it is no name: `svc.`, `f(`, or, with no name yet, the
	// "=" of a variable named like a tag, `query = …`.
	if next < len(toks) {
		switch toks[next].Kind {
		case TokDot, TokLParen:
			if inside {
				return ScriptTagAttr{}, false
			}
		case TokEquals, TokColon, TokAmpersand, TokPlus, TokMinus:
			if !inside {
				return ScriptTagAttr{}, false
			}
		default:
		}
	}

	prev := toks[cur-1]
	name := cur - 1

	switch {
	case prev.Kind == TokIdent && startsScriptStatement(src, toks, cur-1) && startsAttributes(classify(prev.Value), 0):
		out.Tag = prev.Value
	case prev.Kind == TokLParen || prev.Kind == TokComma || endsScriptValue(toks, cur-1):
		out.Tag, name, out.Given = scriptTagBefore(src, toks, cur)
	}

	if out.Tag == "" {
		return ScriptTagAttr{}, false
	}

	call := name+1 < len(toks) && toks[name+1].Kind == TokLParen

	// A line after the tag's, no further in, is the next statement.
	if !call && strings.Contains(src[prev.Offset+len(prev.Value):at], "\n") && indentOf(src, at) <= indentOf(src, toks[name].Offset) {
		return ScriptTagAttr{}, false
	}

	out.Given = append(out.Given, attrsAfter(toks, next)...)

	return out, true
}

// attrsAfter is the names given a value from toks[i] to the end of the tag.
func attrsAfter(toks []Token, i int) []string {
	var out []string

	for depth := 0; i < len(toks); i++ {
		switch toks[i].Kind {
		case TokLParen, TokLBracket:
			depth++
		case TokLBrace:
			if depth == 0 && (i == 0 || toks[i-1].Kind != TokEquals && toks[i-1].Kind != TokColon) {
				return out
			}

			depth++
		case TokRParen, TokRBracket, TokRBrace:
			depth--
			if depth < 0 {
				return out
			}
		case TokSemicolon:
			return out
		case TokIdent:
			if depth == 0 && i+1 < len(toks) && toks[i+1].Kind == TokEquals {
				out = append(out, toks[i].Value)
			}
		default:
		}
	}

	return out
}

// endsScriptValue reports whether toks[i] can end an attribute's value.
func endsScriptValue(toks []Token, i int) bool {
	switch toks[i].Kind {
	case TokString, TokNumber, TokRParen, TokRBracket, TokRBrace, TokHash:
		return true
	case TokIdent:
		return i > 0 && (toks[i-1].Kind == TokEquals || toks[i-1].Kind == TokDot)
	default:
		return false
	}
}

// inComment reports whether the cursor at offset at, before toks[cur], is in a
// comment the scan went over.
func inComment(src string, toks []Token, cur, at int) bool {
	if cur < len(toks) && toks[cur].Offset < at {
		return false
	}

	from := toks[cur-1].Offset + len(toks[cur-1].Value)

	return from > at || strings.TrimSpace(src[from:at]) != ""
}

func lineStartOf(src string, at int) int { return strings.LastIndexByte(src[:at], '\n') + 1 }

// indentOf is the width of the blanks the line holding offset at begins with,
// up to at.
func indentOf(src string, at int) int {
	line := src[lineStartOf(src, at):at]

	return len(line) - len(strings.TrimLeft(line, " \t"))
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
