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
