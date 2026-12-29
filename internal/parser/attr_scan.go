// One reader for a tag's attributes, in the two ways a value is written.

package parser

import (
	"strings"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/lex"
)

// attrMode is how a tag's attribute values are read.
type attrMode uint8

const (
	// cfAttrs is a CF tag's, a custom tag's included: a doubled quote is an
	// escaped one ("a""b" is a"b), and a #...# is an expression, whose own
	// strings do not end the value ("#f("x")#").
	cfAttrs attrMode = iota
	// htmlAttrs is markup's: a value ends at its closing quote.
	htmlAttrs
	// markupAttrs is markup in a CFML page: a value ends at its closing
	// quote unless a #...# holds it, a '#' may be a stray (href="#"), and a
	// CF tag may stand among the attributes (<input <cfif a>checked</cfif>>).
	markupAttrs
)

// tagAttr is one attribute an attrScanner read: where its name and its value
// stand in the text, the value without its quotes.
type tagAttr struct {
	nameStart, nameEnd int
	valStart, valEnd   int
}

// attrScanner reads a tag's attributes in order. Its text is the tag from
// its '<' and name, or its attributes alone; it stops at the tag's '>'.
// Judged against the tree-sitter grammar over the corpus, this is the reading
// five separate readers each got wrong in a way of its own
// (.ai/docs/archive/SCANNER-CONSOLIDATION.md, section 7).
type attrScanner struct {
	s    string
	i    int
	mode attrMode
	// embedded counts the CF tags open among a markup tag's attributes, and
	// gt is one past the '>' that ended the tag, 0 when none has.
	embedded, gt int
	// limit, when set, is how many bytes outside quoted values and comments
	// are read past from before the tag is given up; skipped counts those
	// inside them.
	limit, from, skipped int
}

func newAttrScanner(s string, mode attrMode) attrScanner {
	i := 0
	if i < len(s) && s[i] == '<' {
		i++
		if i < len(s) && s[i] == '/' {
			i++
		}

		for i < len(s) && isTagNameByte(s[i]) {
			i++
		}
	}

	return attrScanner{s: s, i: i, mode: mode}
}

// skipNonAttr steps over what may stand among a markup tag's attributes and
// is none of them: a nested CF tag's '<' or '>', or a bare #...#. It reports
// false, and stays put, at anything else.
func (a *attrScanner) skipNonAttr() bool {
	switch s := a.s; {
	case opensCFTag(s[a.i:]):
		a.embedded++
		a.i++
	case s[a.i] == '>' && a.embedded > 0:
		a.embedded--
		a.i++
	case s[a.i] == '#':
		a.i = skipMarkupExpr(s, a.i)
	default:
		return false
	}

	return true
}

// next is the next attribute with a value, false at the tag's end. An
// attribute with no value (`<input checked>`) is passed over.
func (a *attrScanner) next() (tagAttr, bool) {
	s := a.s

	for a.i < len(s) {
		if a.limit > 0 && a.i-a.from-a.skipped > a.limit {
			a.i = len(s)

			break
		}

		c := s[a.i]

		switch {
		case c == '<' && a.mode != htmlAttrs && strings.HasPrefix(s[a.i:], "<!---"):
			end := SkipCFMLComment(s, a.i)
			a.skipped += end - a.i
			a.i = end

			continue
		case a.mode == markupAttrs && a.skipNonAttr():
			continue
		case c == '>':
			a.gt = a.i + 1
			a.i = len(s)

			return tagAttr{}, false
		case lex.IsQuote(c):
			// A value with no name before it: step over it whole.
			if end := quotedValueEnd(s, a.i, a.mode); end >= 0 {
				a.skipped += end + 1 - a.i
				a.i = end + 1
			} else {
				a.i = len(s)
			}

			continue
		case !isTagNameByte(c):
			a.i++

			continue
		}

		start := a.i
		for a.i < len(s) && isTagNameByte(s[a.i]) {
			a.i++
		}

		attr := tagAttr{nameStart: start, nameEnd: a.i}

		j := a.i
		for j < len(s) && lex.IsRegexpSpace(s[j]) {
			j++
		}

		if j >= len(s) || s[j] != '=' {
			continue
		}

		j++
		for j < len(s) && lex.IsRegexpSpace(s[j]) {
			j++
		}

		if j >= len(s) {
			a.i = j

			return tagAttr{}, false
		}

		if lex.IsQuote(s[j]) {
			end := quotedValueEnd(s, j, a.mode)
			if end < 0 {
				// A value whose quote never closes ends the reading. In
				// markup the rest is still read as the value: what it
				// prints is printed all the same.
				a.i = len(s)

				if a.mode != markupAttrs || a.embedded > 0 {
					return tagAttr{}, false
				}

				end = len(s)
			}

			attr.valStart, attr.valEnd = j+1, end
			a.i = min(len(s), end+1)
			a.skipped += a.i - j

			if a.embedded > 0 {
				continue
			}

			return attr, true
		}

		k := unquotedValueEnd(s, j, a.mode)

		a.i = k

		if k > j && a.embedded == 0 {
			attr.valStart, attr.valEnd = j, k

			return attr, true
		}
	}

	return tagAttr{}, false
}

// unquotedValueEnd is the offset past the unquoted value starting at k. In
// markup a #...# and a string in it are read whole, so a CF tag's
// expression (<cfset x=f(a," ")>) does not leave a quote unpaired, and a CF
// tag ends the value.
func unquotedValueEnd(s string, k int, mode attrMode) int {
	var read exprState

	for k < len(s) && !endsUnquotedValue(s, k) {
		switch {
		case mode == cfAttrs && s[k] == '#':
			// `to=#count( rows, 1 )#` is one value, spaces and all.
			if end := hashExprEnd(s, k, 0); end > k {
				k = end
			}

			k++
		case mode != markupAttrs:
			k++
		case opensCFTag(s[k:]):
			return k
		case s[k] == '#':
			k = skipMarkupExpr(s, k)

			read.add('#')
		case lex.IsQuote(s[k]) && read.stringMayOpen():
			// A quote with no closing one is a character: data-x=it's.
			read.add(s[k])

			if end := quotedValueEnd(s, k, mode); end >= 0 {
				k = end + 1
			} else {
				k++
			}
		default:
			read.add(s[k])
			k++
		}
	}

	return k
}

// endsUnquotedValue reports whether s[k] ends an unquoted value: a space, the
// tag's '>', or the '/' of its "/>".
func endsUnquotedValue(s string, k int) bool {
	switch s[k] {
	case '>':
		return true
	case '/':
		return k+1 == len(s) || s[k+1] == '>'
	default:
		return lex.IsRegexpSpace(s[k])
	}
}

// quotedValueEnd is the offset of the quote closing the value s opens at
// open, or -1 when it never closes.
func quotedValueEnd(s string, open int, mode attrMode) int {
	q := s[open]

	for i := open + 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == q:
			if mode == cfAttrs && i+1 < len(s) && s[i+1] == q {
				i++ // "" is an escaped quote

				continue
			}

			return i
		case c == '#' && mode == markupAttrs:
			if i+1 < len(s) && s[i+1] == '#' {
				i++

				continue
			}

			if end := markupExprEnd(s, i, q); end > i {
				i = end
			}
		case c == '#' && mode == cfAttrs:
			if i+1 < len(s) && s[i+1] == '#' {
				i++ // ## is a literal #

				continue
			}

			if end := hashExprEnd(s, i, q); end > i {
				i = end
			}
		}
	}

	return -1
}

// hashExprEnd is the offset of the '#' closing the expression opening at
// open, inside a value quoted with q, or -1 when it does not close as an
// expression. A string in it may use q itself; q after a name, a ) or a ]
// is the value's closing quote, which ends the reading as no expression, so
// a stray # (`color="#fff"`) reads as text.
func hashExprEnd(s string, open int, q byte) int {
	prev := byte('#')

	// No further than the hash window: with many '#' that close nothing, each
	// read to the end of a long line, the cost was the square of its length.
	s = s[:min(len(s), open+hashAwareWindow)]

	for i := open + 1; i < len(s); i++ {
		c := s[i]

		switch {
		case c == '#':
			return i
		case lex.IsQuote(c):
			if c == q && (isIdentPart(prev) || prev == ')' || prev == ']') {
				return -1
			}

			end := strings.IndexByte(s[i+1:], c)
			for end >= 0 && i+2+end < len(s) && s[i+2+end] == c {
				// A doubled quote inside the string escapes it.
				next := strings.IndexByte(s[i+3+end:], c)
				if next < 0 {
					return -1
				}

				end += 2 + next
			}

			if end < 0 {
				return -1
			}

			i += 1 + end
			prev = c
		default:
			if !lex.IsRegexpSpace(c) {
				prev = c
			}
		}
	}

	return -1
}

// tagAttrValue is the value of attr in s, a tag or its attributes, read in
// mode, the first time it is given; ok is false when it is not.
func tagAttrValue(s, attr string, mode attrMode) (start, end int, ok bool) {
	sc := newAttrScanner(s, mode)

	for {
		a, more := sc.next()
		if !more {
			return 0, 0, false
		}

		if strings.EqualFold(s[a.nameStart:a.nameEnd], attr) {
			return a.valStart, a.valEnd, true
		}
	}
}

// tagAttrMap is every attribute of s with a value, read in mode, by name
// lowercased; a name given twice keeps its first value, as the grammar does.
func tagAttrMap(s string, mode attrMode) map[string]string {
	out := map[string]string{}
	sc := newAttrScanner(s, mode)

	for {
		a, more := sc.next()
		if !more {
			return out
		}

		name := strings.ToLower(s[a.nameStart:a.nameEnd])
		if _, seen := out[name]; !seen {
			out[name] = s[a.valStart:a.valEnd]
		}
	}
}

// opensCFTag reports whether a CF tag, opening or closing, starts s.
func opensCFTag(s string) bool {
	return lex.HasPrefixFold(s, "<cf") || lex.HasPrefixFold(s, "</cf")
}

// skipMarkupExpr is the offset past what the '#' at s[i] opens outside a
// quoted value: "##", an expression, or the '#' alone when it is a stray.
func skipMarkupExpr(s string, i int) int {
	if i+1 < len(s) && s[i+1] == '#' {
		return i + 2
	}

	if end := markupExprEnd(s, i, 0); end > i {
		return end + 1
	}

	return i + 1
}

// markupExprEnd is the offset of the '#' closing the expression opening at
// s[open] in markup, inside a value quoted with q (0 for none), or -1 when
// that '#' is a stray. A stray taken for an expression swallows the tags up to
// the next '#', and whatever they would have been reported for, so this errs
// towards a stray.
func markupExprEnd(s string, open int, q byte) int {
	if q != 0 && open+1 < len(s) && s[open+1] == q {
		return -1 // href="#"
	}

	end := TextHashExprEnd(s, open)
	if end < 0 {
		return -1
	}

	expr := s[open+1 : end]
	if !couldBeExpr(expr, q == 0) {
		return -1
	}

	if q == 0 {
		// Not over an element: <a href=#>text</a> #x#
		if strings.Contains(expr, "</") || crossesMarkup(expr) {
			return -1
		}

		return end
	}

	// A q between the two is a string's only where a string may open;
	// anywhere else it closed the value.
	if at := strings.IndexByte(expr, q); at >= 0 && !stringMayOpen(expr[:at]) {
		return -1
	}

	return end
}

// couldBeExpr reports whether expr, the text between two '#', could be a CFML
// expression: it starts as one does, its brackets balance, its strings close,
// and no tag or comment starts outside them. An unquoted value's also holds no
// '>' or '=' outside brackets, which there end the tag and start a value.
func couldBeExpr(expr string, unquoted bool) bool {
	if t := strings.TrimLeft(expr, " \t\r\n\f\v"); t == "" || !startsExpr(t[0]) {
		return false
	}

	var quote byte

	depth := 0

	for i := range len(expr) {
		switch c := expr[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case lex.IsQuote(c):
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case (c == '>' || c == '=') && unquoted && depth == 0:
			return false
		case c == '<' && i+1 < len(expr) && (lex.IsWordStart(expr[i+1]) || expr[i+1] == '/' || expr[i+1] == '!'):
			return false
		}
	}

	return quote == 0 && depth == 0
}

func startsExpr(c byte) bool {
	return lex.IsWord(c) || lex.IsQuote(c) || c >= utf8.RuneSelf || strings.IndexByte("$([{-!", c) >= 0
}

// exprState is what deciding whether a string may open needs of the text of an
// expression before it, its strings left out.
type exprState struct {
	depth   int  // brackets left open
	last    byte // the last byte that is not a space
	ternary bool // a '?' was seen
}

func (e *exprState) add(c byte) {
	switch c {
	case '(', '[', '{':
		e.depth++
	case ')', ']', '}':
		e.depth--
	case '?':
		e.ternary = true
	}

	if !lex.IsRegexpSpace(c) {
		e.last = c
	}
}

// stringMayOpen reports whether the expression may go on with a string: after
// an opening bracket or a joining operator, or inside brackets after a ',' or
// '='. A value's own text often ends with one of the last two
// (href="page#tab="), which is why they need a bracket.
func (e *exprState) stringMayOpen() bool {
	switch e.last {
	case '(', '[', '{', '&', '+', '?':
		return true
	case ',', '=':
		return e.depth > 0
	case ':':
		return e.depth > 0 || e.ternary
	default:
		return false
	}
}

// stringMayOpen is exprState's answer for the whole of expr.
func stringMayOpen(expr string) bool {
	var (
		read  exprState
		quote byte
	)

	for i := range len(expr) {
		switch c := expr[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case lex.IsQuote(c):
			quote = c
			read.add(c)
		default:
			read.add(c)
		}
	}

	return read.stringMayOpen()
}

// MarkupAttr is one attribute of a markup tag: its name, and where its value
// stands in the text, without its quotes. Quote is 0 for an unquoted value.
type MarkupAttr struct {
	Name             string
	ValStart, ValEnd int
	Quote            byte
}

// ReadMarkupTag reads a tag of a CFML page's markup from s[from], the end of
// its name, passing attr (which may be nil) each attribute that has a value.
// It returns the offset of the '>' ending the tag, or -1 when none does.
func ReadMarkupTag(s string, from int, attr func(MarkupAttr)) int {
	return readMarkupTag(attrScanner{s: s, i: from, mode: markupAttrs}, attr)
}

// ReadMarkupTagWithin is ReadMarkupTag, giving up on a tag with more than
// limit bytes outside its quoted values and comments: -1, as for one that
// never ends. Inline data in a value does not count, so only broken markup
// reaches the limit, and reading it costs no more than the limit each time.
func ReadMarkupTagWithin(s string, from, limit int) int {
	return readMarkupTag(attrScanner{s: s, i: from, mode: markupAttrs, from: from, limit: limit}, nil)
}

func readMarkupTag(a attrScanner, attr func(MarkupAttr)) int {
	s := a.s

	for {
		t, ok := a.next()
		if !ok {
			return a.gt - 1
		}

		if attr == nil {
			continue
		}

		m := MarkupAttr{Name: s[t.nameStart:t.nameEnd], ValStart: t.valStart, ValEnd: t.valEnd}
		if before := s[t.valStart-1]; lex.IsQuote(before) {
			m.Quote = before
		}

		attr(m)
	}
}
