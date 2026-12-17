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
			from, to, next := jsLiteral(body, i)
			scanMarkupTagsInChunk(body[from:to], base+from, want, out, true)

			i, regexOK = next, false
		case js && c == '/' && regexOK:
			i, regexOK = skipJSRegex(body, i), false
		case c == '<':
			if next, ok := scanServerTag(body, base, i, want, out); ok {
				i, regexOK = next, true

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

// jsLiteral returns the bounds of the text of the string literal opening at
// body[start], and where to carry on. Only a template literal may span lines,
// which also limits what a misread quote can swallow.
func jsLiteral(body string, start int) (from, to, next int) {
	q := body[start]

	for i := start + 1; i < len(body); i++ {
		switch {
		case body[i] == '\\':
			i++
		case body[i] == q:
			return start + 1, i, i + 1
		case body[i] == '\n' && q != '`':
			return start + 1, i, i
		}
	}

	return start + 1, len(body), len(body)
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
