package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// CFMLStringEnd is the offset just past the string literal opening at s[i],
// reading its #...# expressions and the strings inside them, or -1 when it
// does not close. A doubled quote is an escape. Where the expressions cannot be
// read (an unpaired #), the string ends at its own quote.
func CFMLStringEnd(s string, i int) int {
	sc := Scanner{src: s, pos: i}
	if sc.scanQuoted(0) {
		return sc.pos
	}

	if end := lex.ClosingQuote(s, i); end >= 0 {
		return end + 1
	}

	return -1
}

// HashExprEnd is the offset of the '#' closing the expression whose opening
// '#' is at s[open], or -1 when the text there does not read as one. Strings,
// comments and parentheses inside it are stepped over, so neither a '#' in a
// string nor one nested in an argument list closes it. An expression is read
// for at most hashAwareWindow bytes. multiline reports that one of its strings
// runs over a line end, which in prose or SQL text is usually an apostrophe
// read as a quote.
func HashExprEnd(s string, open int) (end int, multiline bool) {
	sc := Scanner{src: s[:min(len(s), open+hashAwareWindow)], pos: open + 1}
	depth := 0

	for sc.pos < len(sc.src) {
		switch sc.src[sc.pos] {
		case '#':
			if depth == 0 {
				return sc.pos, multiline
			}
		case '(':
			depth++
		case ')':
			depth = max(depth-1, 0)
		case '"', '\'':
			next := CFMLStringEnd(sc.src, sc.pos)
			if next < 0 {
				return -1, false
			}

			multiline = multiline || strings.Contains(sc.src[sc.pos:next], "\n")
			sc.pos = next

			continue
		case '<':
			if strings.HasPrefix(sc.src[sc.pos:], "<!---") {
				sc.pos = SkipCFMLComment(sc.src, sc.pos)

				continue
			}
		}

		sc.pos++
	}

	return -1, false
}

// SkipOpaque is the offset just past the string or comment opening at s[i], i
// when neither opens there, or -1 for a string that does not close. A comment
// left open runs to the end of s; a // comment stops at its line end.
func SkipOpaque(s string, i int) int {
	switch s[i] {
	case '"', '\'':
		return CFMLStringEnd(s, i)
	case '<':
		if strings.HasPrefix(s[i:], "<!---") {
			return SkipCFMLComment(s, i)
		}
	case '/':
		switch {
		case strings.HasPrefix(s[i:], "//"):
			if end := strings.IndexAny(s[i:], "\r\n"); end >= 0 {
				return i + end
			}

			return len(s)
		case strings.HasPrefix(s[i:], "/*"):
			if end := strings.Index(s[i+2:], "*/"); end >= 0 {
				return i + 2 + end + 2
			}

			return len(s)
		}
	}

	return i
}

// ClosingParen is the offset of the ')' matching the '(' at s[open], or -1.
// Parentheses in strings and comments do not count.
func ClosingParen(s string, open int) int {
	depth := 0

	for i := open; i < len(s); {
		next := SkipOpaque(s, i)

		switch {
		case next < 0:
			return -1
		case next > i:
			i = next

			continue
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
			if depth == 0 {
				return i
			}
		}

		i++
	}

	return -1
}

// TextHashExprEnd is the offset of the '#' closing the `#expr#` opening at
// s[open], in text where a '#' may be a stray, or -1 when there is none.
//
// That is the next '#', unless it lies in a string the expression opens, as in
// `#helper(value="#arguments.x#")#`; then the whole expression is read. A
// quote that does not follow an operator or an opening bracket is taken for
// the text's own (`$('#a')`), so a stray '#' pairs with the next.
func TextHashExprEnd(s string, open int) int {
	next := strings.IndexByte(s[open+1:], '#')
	if next < 0 {
		return -1
	}

	next += open + 1

	if splitsString(s[open+1 : next]) {
		if end, multiline := HashExprEnd(s, open); end >= 0 && !multiline && !crossesMarkup(s[open+1:end]) {
			return end
		}
	}

	return next
}

// crossesMarkup reports whether expr runs over a comment's end or a CF tag,
// which means its opening '#' was not one: it sat in a comment, say.
func crossesMarkup(expr string) bool {
	return strings.Contains(expr, "--->") || IndexFold(expr, "<cf") >= 0 || IndexFold(expr, "</cf") >= 0
}

// splitsString reports whether expr ends inside a string that an expression
// could have opened: one after an operator, a comma or an opening bracket.
func splitsString(expr string) bool {
	var quote, before byte

	opened := false

	for i := range len(expr) {
		switch c := expr[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote, opened = c, strings.IndexByte("([{,=&?:+", before) >= 0
		case !lex.IsRegexpSpace(c):
			before = c
		}
	}

	return quote != 0 && opened
}
