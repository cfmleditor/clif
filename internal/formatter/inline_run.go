package formatter

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Text and the markup written against it are one run: a line break between
// `item` and `<cfif n neq 1>s</cfif>` is a space the page then shows, "item s".
// A run is kept together, and wrapped only where its text has a space.

// htmlBlockElements are the elements a browser starts on a line of their own, or
// that hold only other elements, so a space beside one is not shown.
var htmlBlockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "base": true, "blockquote": true, "body": true, "br": true,
	"caption": true, "center": true, "col": true, "colgroup": true, "dd": true, "details": true, "dialog": true,
	"dir": true, "div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"footer": true, "form": true, "frame": true, "frameset": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "head": true, "header": true, "hgroup": true, "hr": true, "html": true, "legend": true,
	"li": true, "link": true, "main": true, "menu": true, "meta": true, "nav": true, "ol": true, "optgroup": true,
	"option": true, "p": true, "pre": true, "script": true, "section": true, "style": true, "summary": true,
	"table": true, "tbody": true, "td": true, "tfoot": true, "th": true, "thead": true, "title": true, "tr": true,
	"ul": true,
}

// runEnd is where the run that starts at nodes[i] ends. One of a single node
// that is not text is no run, and is formatted for what it is.
func (f *Formatter) runEnd(nodes []*sitter.Node, i int) int {
	last, end := nodes[i], i+1
	if !f.isInlineNode(last) && !f.joinsText(last) {
		return end
	}

	for next := end; next < len(nodes); {
		n := nodes[next]

		switch {
		case next == end && f.isInlineNode(last) && f.isInlineNode(n):
		case !f.touches(nodes[next-1], n):
			return end
		case f.silent(n):
			// Part of the run only when more of it follows.
			next++

			continue
		case !f.joins(last, n):
			return end
		}

		last, next = n, next+1
		end = next
	}

	return end
}

// touches reports whether b is written straight after a.
func (f *Formatter) touches(a, b *sitter.Node) bool {
	at := int(b.StartByte())

	return a.EndByte() == b.StartByte() && at > 0 && at < len(f.src) && !isWS(f.src[at-1]) && !isWS(f.src[at])
}

// joins reports whether a space put between a and b, which touch, can show.
func (f *Formatter) joins(a, b *sitter.Node) bool {
	if a.Kind() == "implicit_end_tag" || b.Kind() == "implicit_end_tag" {
		return false
	}

	aText, bText := f.isInlineNode(a), f.isInlineNode(b)

	switch {
	case !aText && !f.joinsText(a), !bText && !f.joinsText(b):
		return false
	case aText || bText:
		return true
	}

	return !strings.HasPrefix(a.Kind(), "cf_") || !strings.HasPrefix(b.Kind(), "cf_")
}

// silent reports whether n puts nothing in the page and stays on one line.
func (f *Formatter) silent(n *sitter.Node) bool {
	if n.Kind() != "cf_set_tag" && !isCommentKind(n.Kind()) {
		return false
	}

	return !strings.Contains(trimSpace(f.text(n)), "\n")
}

// joinsText reports whether n, markup on one line, is shown as part of the line
// of text it stands in.
func (f *Formatter) joinsText(n *sitter.Node) bool {
	switch n.Kind() {
	case "cf_if_tag", "cf_output_tag", "cf_selfclose_tag", "cf_tag":
		if f.isCFTryBranch(n) {
			return false
		}
	case "element":
		if htmlBlockElements[f.elementName(n.Child(0))] {
			return false
		}
	case "start_tag": // of a void element: see withVoidContent
		if htmlBlockElements[f.elementName(n)] {
			return false
		}
	default:
		return false
	}

	return !strings.Contains(trimSpace(f.text(n)), "\n")
}

// elementName is the name in the start tag of an HTML element, in lower case.
func (f *Formatter) elementName(tag *sitter.Node) string {
	if tag == nil {
		return ""
	}

	for i := range tag.ChildCount() {
		if c := tag.Child(i); c.Kind() == "tag_name" {
			return strings.ToLower(f.text(c))
		}
	}

	return ""
}

// runText is a run being put together: its text, and where a line can break.
type runText struct {
	b      strings.Builder
	breaks []int
	space  bool // white space is due before what comes next
}

// add writes s. Outside quotes, which are text in prose, a stretch of white
// space becomes one space, where the line can break.
func (r *runText) add(s string, quoted bool) {
	var quote byte

	for i := range len(s) {
		c := s[i]

		if quote == 0 && isWS(c) {
			r.space = r.b.Len() > 0

			continue
		}

		r.flush()

		switch {
		case !quoted || c != '"' && c != '\'':
		case quote == 0:
			quote = c
		case quote == c:
			quote = 0
		}

		r.b.WriteByte(c)
	}
}

// keep writes s as it is.
func (r *runText) keep(s string) {
	r.flush()
	r.b.WriteString(s)
}

func (r *runText) flush() {
	if r.space {
		r.breaks = append(r.breaks, r.b.Len())
		r.b.WriteByte(' ')
	}

	r.space = false
}

// addNodes writes nodes, which follow each other, with what is between them.
func (f *Formatter) addNodes(r *runText, nodes []*sitter.Node) {
	at := nodes[0].StartByte()

	for _, n := range nodes {
		if n.StartByte() > at {
			r.add(string(f.src[at:n.StartByte()]), false)
		}

		at = max(at, n.EndByte())
		text := f.text(n)

		switch kind := n.Kind(); {
		case kind == "hash_expression" && strings.Contains(text, "\n"):
			r.add(text, true)
		case f.isInlineNode(n) && kind != "hash_expression":
			r.add(text, false)
		default:
			// White space in a string of an expression or a tag is part of it, and
			// markup broken over lines would no longer join its text when read again.
			lead := len(text) - len(strings.TrimLeft(text, " \t\r\n"))
			r.add(text[:lead], false)
			r.keep(strings.TrimRight(text[lead:], " \t\r\n"))

			if end := len(text); end > lead && isWS(text[end-1]) {
				r.space = true
			}
		}
	}
}
