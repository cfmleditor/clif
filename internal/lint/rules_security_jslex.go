package lint

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// scanScriptBody finds the markup in a <script> or <style> body, by reading it
// twice and merging what each reading finds.
//
// The plain reading takes the body as markup, stepping over the comparisons
// (`i<n`) it can tell from tags. It sees a tag however its strings are written,
// but one bogus tag (`'a<b'`) can swallow a real one after it. The string
// reading scans each string literal on its own, and the server's tags in code,
// which recovers those. Neither has to understand JavaScript for the other's
// findings to stand: a misreading can only lose what the string reading adds.
// js is false for CSS, which has no `//` comments.
func scanScriptBody(body string, base int, js bool, want func(string) bool, out *[]markupTag) {
	var found []markupTag

	scanMarkupTagsInChunk(body, base, want, &found, scriptBodyChunk)

	seen := make(map[int]bool, len(found))
	for i := range found {
		seen[found[i].start] = true
	}

	var extra []markupTag

	scanScriptStrings(body, base, js, want, &extra)

	for i := range extra {
		if !seen[extra[i].start] {
			seen[extra[i].start] = true
			found = append(found, extra[i])
		}
	}

	slices.SortFunc(found, func(x, y markupTag) int { return x.start - y.start })

	*out = append(*out, found...)
}

// scanScriptStrings is the string reading: a single pass with no recursion.
// A string ends at its quote or, unless it is a template literal, its line, so
// a quote misread (in a regular expression, say) costs no more than that.
func scanScriptStrings(body string, base int, js bool, want func(string) bool, out *[]markupTag) {
	lastClose := lastCommentClose(body)

	for i := 0; i < len(body); {
		if next := jsComment(body, i, lastClose, js); next > i {
			i = next

			continue
		}

		switch c := body[i]; {
		case isJSQuote(c):
			from, to, next := jsLiteral(body, i)
			scanMarkupTagsInChunk(body[from:to], base+from, want, out, scriptStringChunk)

			i = next
		case c == '<':
			if next, ok := scanServerTag(body, base, i, want, out); ok {
				i = next

				continue
			}

			i++
		default:
			i++
		}
	}
}

func skipPast(s string, from int, end string) int {
	if idx := strings.Index(s[from:], end); idx >= 0 {
		return from + idx + len(end)
	}

	return len(s)
}

// jsComment is the offset past the comment opening at body[i] of a script or
// style body, or i when none does. A CFML comment counts: the server removes
// it. lineComments is false for CSS, which has no `//`.
func jsComment(body string, i, lastClose int, lineComments bool) int {
	switch {
	case strings.HasPrefix(body[i:], "<!---"):
		return parser.SkipCFMLComment(body, i)
	case opensBlockComment(body, i, lastClose):
		return skipPast(body, i+2, "*/")
	case lineComments && strings.HasPrefix(body[i:], "//"):
		return skipPast(body, i+2, "\n")
	default:
		return i
	}
}

func isJSQuote(c byte) bool { return c == '"' || c == '\'' || c == '`' }

// jsCode is a JavaScript body with its comments, and the text of its string
// literals, blanked: quotes and line breaks stay, so offsets hold, and what is
// left can be searched and its brackets matched as code.
func jsCode(body string) string {
	out := []byte(body)
	blank := func(from, to int) {
		for k := from; k < to; k++ {
			if out[k] != '\n' && out[k] != '\r' {
				out[k] = ' '
			}
		}
	}

	lastClose := lastCommentClose(body)

	for i := 0; i < len(body); {
		if next := jsComment(body, i, lastClose, true); next > i {
			blank(i, next)
			i = next

			continue
		}

		if isJSQuote(body[i]) {
			from, to, next := jsLiteral(body, i)
			blank(from, to)

			i = next

			continue
		}

		i++
	}

	return string(out)
}

// jsStringBytes marks the bytes of a script body that lie in a string or
// template literal. A misreading only changes which `<` the plain reading
// takes for comparisons; the string reading still sees those in strings.
func jsStringBytes(body string) []bool {
	in := make([]bool, len(body))

	lastClose := lastCommentClose(body)

	for i := 0; i < len(body); {
		if next := jsComment(body, i, lastClose, true); next > i {
			i = next

			continue
		}

		if isJSQuote(body[i]) {
			_, _, next := jsLiteral(body, i)
			for ; i < next; i++ {
				in[i] = true
			}

			continue
		}

		i++
	}

	return in
}

// opensBlockComment reports whether a comment opens at body[i]. One after a
// backslash, or never closed, is taken for part of a regular expression.
// lastClose is the offset of the body's last "*/" (lastCommentClose): asking
// the rest of the body at every "/*" cost the square of its length.
func opensBlockComment(body string, i, lastClose int) bool {
	return strings.HasPrefix(body[i:], "/*") && (i == 0 || body[i-1] != '\\') && lastClose >= i+2
}

func lastCommentClose(body string) int { return strings.LastIndex(body, "*/") }

// jsLiteral returns the bounds of the text of the string literal opening at
// body[start], and where to carry on.
func jsLiteral(body string, start int) (from, to, next int) {
	q := body[start]

	for i := start + 1; i < len(body); i++ {
		switch {
		case body[i] == '\\':
			// A continuation's line break is `\n` or `\r\n`.
			if strings.HasPrefix(body[i+1:], "\r\n") {
				i++
			}

			i++
		case body[i] == q:
			return start + 1, i, i + 1
		case body[i] == '\n' && q != '`':
			return start + 1, i, i
		}
	}

	return start + 1, len(body), len(body)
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
