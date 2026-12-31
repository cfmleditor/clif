package server

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// unclosedTags are the names of the tags opened from startLine to the cursor
// and not closed, innermost first. One that the CFML of this file never closes
// and that needs no closing tag, such as `<cfmodule>`, comes after the others.
//
// A CF tag among the attributes of an HTML one is open while that tag is not
// yet: `<td class="<cfoutput>#x#</` closes the <cfoutput>.
func unclosedTags(content string, startLine, line, char int) []string {
	text := parser.TextBeforeCursor(content, line, char)

	// The name being typed closes nothing yet.
	if at := strings.LastIndex(text, "</"); at >= 0 && !strings.ContainsAny(text[at:], "> \t\r\n") {
		text = text[:at]
	}

	var open openTagStack

	open.read(text, lineStartOffset(text, startLine))

	names, optional := open.unclosed(content)

	// HTML left open in the strings of a script is closed in one, not on a line
	// of its own.
	if at := slices.IndexFunc(names, holdsCode); at > 0 && beginsLine(text) && !slices.ContainsFunc(names[:at], isCFName) {
		code := names[at]
		names = slices.Insert(slices.Delete(names, at, at+1), 0, code)
	}

	return append(names, optional...)
}

// openTagStack is the tags open at a point of a page, outermost first. It is
// read from text that is being typed, so a tag, a string or a comment never
// ended hides nothing after it: a tag in one is read as any other.
type openTagStack struct {
	tags  []unclosedTag
	count map[string]int
}

type unclosedTag struct {
	name    string // lowercased
	isCF    bool
	reading bool // its '>' has not come
	hasBody bool // a <cfinvokeargument> or a <cfhttpparam> stands in it
	quote   byte // the one an attribute value is open in, 0 outside them
}

func (o *openTagStack) read(text string, from int) {
	for i := from; i < len(text); i++ {
		var top *unclosedTag
		if n := len(o.tags); n > 0 && o.tags[n-1].reading {
			top = &o.tags[n-1]
		}

		switch c := text[i]; {
		case c == '<':
			i = o.tag(text, i) - 1
		case c == '#':
			if end, whole := parser.WholeHashExpr(text, i); whole {
				i = end
			}
		case top == nil:
		case top.quote != 0:
			if c == top.quote {
				top.quote = 0
			}
		case lex.IsQuote(c):
			top.quote = c
		case c == '>' && text[i-1] != '=':
			if top.reading = false; text[i-1] == '/' || isLinkedVoidTag(top.name) || parser.IsVoidTag(top.name) {
				o.remove(len(o.tags) - 1)
			}
		}
	}
}

// tag reads the start of the tag, or the comment, at the '<' at i, and returns
// where to read on.
func (o *openTagStack) tag(text string, i int) int {
	if next, isComment := skipMarkupComment(text, i); isComment {
		return max(next, i+len("<!--"))
	}

	start := i + 1
	closing := start < len(text) && text[start] == '/'

	if closing {
		start++
	}

	end := start
	for end < len(text) && isTagNamePartByte(text[end]) {
		end++
	}

	// `i<n;` is no tag.
	if end == start || !isTagNameStartByte(text[start]) || end < len(text) && text[end] != '>' && text[end] != '/' && !lex.IsRegexpSpace(text[end]) {
		return i + 1
	}

	name := strings.ToLower(text[start:end])

	if closing {
		o.close(name)

		if gt := strings.IndexByte(text[end:], '>'); gt >= 0 && strings.TrimSpace(text[end:end+gt]) == "" {
			end += gt + 1
		}

		return end
	}

	isCF := isCFName(name)
	if !isCF && o.inCode() && (end == len(text) || text[end] != '>') && docs.HTMLTagParams(name) == nil {
		return end
	}

	if n := len(o.tags); n > 0 && (name == "cfinvokeargument" || name == "cfhttpparam") {
		o.tags[n-1].hasBody = true
	}

	if o.count == nil {
		o.count = map[string]int{}
	}

	o.tags = append(o.tags, unclosedTag{name: name, isCF: isCF, reading: true})
	o.count[name]++

	return end
}

// inCode reports whether the innermost tag holds code, whose `<` may be an
// operator.
func (o *openTagStack) inCode() bool {
	return len(o.tags) > 0 && holdsCode(o.tags[len(o.tags)-1].name)
}

func isCFName(name string) bool { return strings.HasPrefix(name, "cf") }

func holdsCode(name string) bool {
	return name == "script" || name == "style" || name == "cfscript" || name == "cfquery"
}

// close takes the innermost tag of a name off the stack, with the tags left
// open in it, but for those where one is CFML and the other HTML:
// `<cfif x><div></cfif>` leaves the <div> open.
func (o *openTagStack) close(name string) {
	if o.count[name] == 0 {
		return
	}

	isCF, all := isCFName(name), holdsCode(name)

	for i, tag := range slices.Backward(o.tags) {
		if tag.name != name && !all && tag.isCF != isCF {
			continue
		}

		o.remove(i)

		if tag.name == name {
			return
		}
	}
}

func (o *openTagStack) remove(i int) {
	o.count[o.tags[i].name]--
	o.tags = slices.Delete(o.tags, i, i+1)
}

// unclosed are the names of the tags whose '>' has been written, innermost
// first, and apart those that need no closing tag and have none in content.
func (o *openTagStack) unclosed(content string) (names, optional []string) {
	for _, tag := range slices.Backward(o.tags) {
		switch {
		case tag.reading:
		case !tag.hasBody && mayStayOpen(tag.name) && lex.IndexFold(content, "</"+tag.name+">") < 0:
			optional = append(optional, tag.name)
		default:
			names = append(names, tag.name)
		}
	}

	return names, optional
}

// mayStayOpen reports whether a tag is often written with no closing tag: a CF
// tag that takes a body only at times or a custom tag.
func mayStayOpen(name string) bool {
	switch name {
	case "cfadmin", "cfmodule", "cfinvoke", "cfhttp", "cfthread", "cfobject", "cfftp", "cfpop", "cfimap", "cfldap",
		"cfexecute", "cfregistry", "cfindex", "cfsearch", "cfcollection", "cfdbinfo", "cfstopwatch", "cfsleep",
		"cfinput", "cfselect", "cfdocumentitem", "cfpdf", "cfprint", "cfexchangemail", "cffeed", "cfobjectcache", "cfchartdata",
		"cfassociate", "cfwebsocket", "cfajaximport", "cfajaxproxy", "cftransaction", "cfinsert", "cfupdate", "cftrace",
		"cfgraphdata", "cfslider", "cfcalendar", "cfsharepoint", "cfncproxy", "cfoauth", "cfimpersonate", "cfzip", "cftable", "cfcol":
		return true
	}

	_, known := docs.LookupTag(name)

	return strings.Contains(name, ":") || isCFName(name) && !known
}
