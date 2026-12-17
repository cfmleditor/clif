package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// scanScriptBody finds the markup in a <script> or <style> body. There `<` is
// an operator far more often than the start of a tag, so tags are looked for in
// only two places: inside each string literal, and in code where the tag is one
// the server runs (a CFML tag, or a custom tag with a prefix). Comments, both
// the language's and CFML's, and regular expression literals are stepped over
// so their quotes do not open strings. js is false for CSS, which has neither
// `//` comments nor regular expressions.
func scanScriptBody(body string, base int, js bool, want func(string) bool, out *[]markupTag) {
	// regexOK says a `/` here would open a regular expression, not divide.
	regexOK := true

	for i := 0; i < len(body); {
		c := body[i]
		rest := body[i:]

		switch {
		case strings.HasPrefix(rest, "<!---"):
			i = skipPast(body, i+5, "--->")
		case strings.HasPrefix(rest, "/*"):
			i = skipPast(body, i+2, "*/")
		case js && strings.HasPrefix(rest, "//"):
			i = skipPast(body, i+2, "\n")
		case c == '"' || c == '\'' || c == '`':
			from, text, next := jsConcatenation(body, i)
			scanMarkupTagsInChunk(text, base+from, want, out, true)

			i, regexOK = next, false
		case js && c == '/' && regexOK:
			i, regexOK = skipJSRegex(body, i), false
		case c == '<':
			if next, ok := scanServerTag(body, base, i, want, out); ok {
				// `<cfoutput>#w#</cfoutput> / 2` divides what the tags wrote.
				i, regexOK = next, !strings.HasPrefix(rest, "</")

				continue
			}

			i, regexOK = i+1, true
		case lex.IsIdent(c):
			j := i + 1
			for j < len(body) && lex.IsIdent(body[j]) {
				j++
			}

			switch body[i:j] {
			case "return", "typeof", "case", "delete", "void", "throw", "in", "of", "else", "do":
				regexOK = true
			default:
				regexOK = false
			}

			i = j
		case c == '#':
			i, regexOK = max(skipHashExpr(body, i), i+1), false
		case strings.HasPrefix(rest, "++") || strings.HasPrefix(rest, "--"):
			i, regexOK = i+2, false
		case c == ')' || c == ']':
			i, regexOK = i+1, false
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		default:
			i, regexOK = i+1, true
		}
	}
}

func skipPast(s string, from int, end string) int {
	if idx := strings.Index(s[from:], end); idx >= 0 {
		return from + idx + len(end)
	}

	return len(s)
}

// jsConcatenation reads the string literal at body[start] and every operand
// joined to it with `+`, so a tag split across literals is seen whole. It
// returns where the first literal's text begins, the text from there to the end
// of the last literal with the joining quotes and `+` blanked (offsets are
// kept), and where to carry on.
func jsConcatenation(body string, start int) (from int, text string, next int) {
	from, to, next := jsLiteral(body, start)

	var glue [][2]int

	for {
		at := skipJSSpace(body, next)
		if at >= len(body) || body[at] != '+' || strings.HasPrefix(body[at:], "++") || strings.HasPrefix(body[at:], "+=") {
			break
		}

		operand := skipJSSpace(body, at+1)
		for operand < len(body) && !isJSQuote(body[operand]) {
			end := skipJSOperand(body, operand)
			after := skipJSSpace(body, end)

			if end == operand || after >= len(body) || body[after] != '+' {
				break
			}

			operand = skipJSSpace(body, after+1)
		}

		if operand >= len(body) || !isJSQuote(body[operand]) {
			break
		}

		litFrom, litTo, litNext := jsLiteral(body, operand)
		glue = append(glue, [2]int{to, litFrom})
		to, next = litTo, litNext
	}

	if len(glue) == 0 {
		return from, body[from:to], next
	}

	joined := []byte(body[from:to])

	for _, g := range glue {
		for i := g[0]; i < g[1]; i++ {
			if isJSQuote(body[i]) || body[i] == '+' {
				joined[i-from] = ' '
			}
		}
	}

	return from, string(joined), next
}

func isJSQuote(c byte) bool { return c == '"' || c == '\'' || c == '`' }

func skipJSSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}

	return i
}

// skipJSOperand steps over a name, number, `#...#` expression, call or index
// standing between two `+`.
func skipJSOperand(s string, i int) int {
	for i < len(s) {
		switch c := s[i]; {
		case lex.IsIdent(c) || c == '.':
			i++
		case c == '#':
			end := skipHashExpr(s, i)
			if end == 0 {
				return i
			}

			i = end
		case c == '(' || c == '[':
			end := skipJSGroup(s, i)
			if end == 0 {
				return i
			}

			i = end
		default:
			return i
		}
	}

	return i
}

// skipJSGroup returns the offset past the bracket matching s[i], or 0 if it
// does not close on its line.
func skipJSGroup(s string, i int) int {
	depth := 0

	for ; i < len(s) && s[i] != '\n'; i++ {
		switch c := s[i]; {
		case isJSQuote(c):
			_, _, next := jsLiteral(s, i)
			i = next - 1
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}

	return 0
}

// skipHashExpr returns the offset past the CFML expression `#...#` at s[i], or
// 0 if there is none. Only a name followed by members, calls and indexes
// counts, so the `#` of a CSS selector (`$('#a')`) does not.
func skipHashExpr(s string, i int) int {
	j := i + 1
	if j >= len(s) || !lex.IsWordStart(s[j]) {
		return 0
	}

	for j < len(s) {
		switch c := s[j]; {
		case lex.IsIdent(c) || c == '.':
			j++
		case c == '(' || c == '[':
			end := skipJSGroup(s, j)
			if end == 0 {
				return 0
			}

			j = end
		case c == '#':
			return j + 1
		default:
			return 0
		}
	}

	return 0
}

// jsLiteral returns the bounds of the text of the string literal opening at
// body[start], and where to carry on. CFML runs first, so a quote inside a
// `#...#` expression or a CFML tag does not close it. Only a template literal
// may span lines, which also limits what a misread quote can swallow.
func jsLiteral(body string, start int) (from, to, next int) {
	q := body[start]

	for i := start + 1; i < len(body); i++ {
		switch {
		case body[i] == '\\':
			i++
		case body[i] == q:
			return start + 1, i, i + 1
		case body[i] == '#':
			if i+1 < len(body) && body[i+1] == '#' {
				i++
			} else if end := skipHashExpr(body, i); end > 0 {
				i = end - 1
			}
		case body[i] == '<':
			if end := skipCFMLTagInLine(body, i); end > 0 {
				i = end - 1
			}
		case body[i] == '\n' && q != '`':
			return start + 1, i, i
		}
	}

	return start + 1, len(body), len(body)
}

// skipCFMLTagInLine returns the offset past the CFML tag at s[lt] when it
// closes on the same line, else 0.
func skipCFMLTagInLine(s string, lt int) int {
	name, nameEnd, _, ok := markupTagName(s, lt)
	if !ok || !isCFMLTagAt(s, nameEnd, name) {
		return 0
	}

	line := s
	if nl := strings.IndexByte(s[lt:], '\n'); nl >= 0 {
		line = s[:lt+nl]
	}

	if end := findMarkupTagEnd(line, nameEnd); end >= 0 {
		return end + 1
	}

	return 0
}

// skipJSRegex steps over the regular expression literal at body[start]. One
// that does not close on its line was not one, so only the `/` is passed.
func skipJSRegex(body string, start int) int {
	inClass := false

	for i := start + 1; i < len(body) && body[i] != '\n'; i++ {
		switch body[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				return i + 1
			}
		}
	}

	return start + 1
}

// scanServerTag records the tag at body[lt] if it is one the server runs.
func scanServerTag(body string, base, lt int, want func(string) bool, out *[]markupTag) (int, bool) {
	name, nameEnd, closing, ok := markupTagName(body, lt)
	if !ok || (!isCFMLTagAt(body, nameEnd, name) && !strings.Contains(name, ":")) {
		return 0, false
	}

	end := findMarkupTagEnd(body, nameEnd)
	if end < 0 {
		return 0, false
	}

	appendMarkupTag(out, want, name, body, base, lt, nameEnd, end, closing)

	return end + 1, true
}

// markupTagName reads the name of the tag opening at s[lt], lowercased.
func markupTagName(s string, lt int) (name string, nameEnd int, closing, ok bool) {
	start := lt + 1
	if start < len(s) && s[start] == '/' {
		closing = true
		start++
	}

	if start >= len(s) || !lex.IsWordStart(s[start]) {
		return "", 0, false, false
	}

	nameEnd = start + 1
	for nameEnd < len(s) && (lex.IsIdent(s[nameEnd]) || s[nameEnd] == ':' || s[nameEnd] == '-') {
		nameEnd++
	}

	return strings.ToLower(s[start:nameEnd]), nameEnd, closing, true
}

func appendMarkupTag(out *[]markupTag, want func(string) bool, name, chunk string, base, lt, nameEnd, end int, closing bool) {
	if want != nil && !want(name) {
		return
	}

	attrEnd := end
	if attrEnd > nameEnd && chunk[attrEnd-1] == '/' {
		attrEnd--
	}

	*out = append(*out, markupTag{
		name:  name,
		start: base + lt,
		end:   base + end + 1,
		close: closing,
		body:  chunk[nameEnd:attrEnd],
	})
}
