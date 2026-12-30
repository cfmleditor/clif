package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

var linkedTagWordPattern = `[a-zA-Z0-9_:-]+`

// handleLinkedEditingRange answers textDocument/linkedEditingRange: when the
// cursor is on the name of a paired CFML or HTML opening/closing tag, returns
// both tag-name ranges so the editor edits them simultaneously.
func (s *Server) handleLinkedEditingRange(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.LinkedEditingRangeParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	defer s.lockDocOnly(docURI)()

	content, ok := s.getDocument(docURI)
	if !ok || content == "" {
		return nil, nil
	}

	lines := parser.NewLineTable(content)

	lineStart, ok := lines.Start(int(params.Position.Line))
	if !ok {
		return nil, nil
	}

	cursor := lineStart + byteCol(content, int(params.Position.Line), params.Position.Character)

	openSpan, closeSpan, found := findLinkedTagPair(regionsOf(s.parseResultOf(docURI), content), cursor)
	if !found {
		return nil, nil
	}

	posOf := rangePositioner(content, lines)

	return &protocol.LinkedEditingRanges{
		Ranges: []protocol.Range{
			{Start: posOf(openSpan[0]), End: posOf(openSpan[1])},
			{Start: posOf(closeSpan[0]), End: posOf(closeSpan[1])},
		},
		WordPattern: &linkedTagWordPattern,
	}, nil
}

type linkedTagOpen struct {
	lowerName string
	nameStart int
	nameEnd   int
}

// linkedTags are the tags open around the one being read, outermost first.
type linkedTags struct {
	open []linkedTagOpen
	// at is where in open the tags of a name are, blocks where the <cfif>s and
	// other CFML blocks are.
	at     map[string][]int
	blocks []int
	// unsure is, for a name, how many of the outermost open tags cannot be
	// told their closing tag (see pop).
	unsure map[string]int
}

func (l *linkedTags) push(tag linkedTagOpen) {
	at := len(l.open)
	l.open = append(l.open, tag)
	l.at[tag.lowerName] = append(l.at[tag.lowerName], at)

	if isCFMLBlock(tag.lowerName) {
		l.blocks = append(l.blocks, at)
	}
}

// findLinkedTagPair performs a single-pass O(N) tag match over tag regions in
// the page's regions and returns the byte spans [start, end] of the opening and closing
// tag names if cursor lies on either name.
func findLinkedTagPair(regions []parser.Region, cursor int) (openName, closeName [2]int, ok bool) {
	tags := linkedTags{at: map[string][]int{}, unsure: map[string]int{}}

	for _, r := range regions {
		if r.Kind != parser.RegionTag {
			continue
		}

		if o, c, found := scanLinkedTagRegion(r.Text, r.Offset, cursor, &tags); found {
			return o, c, true
		}
	}

	return [2]int{}, [2]int{}, false
}

func scanLinkedTagRegion(text string, base, cursor int, tags *linkedTags) (openName, closeName [2]int, ok bool) {
	walkPageTags(text, nil, func(t *pageTag) bool {
		if !t.closing {
			if !t.selfClosed && !isLinkedVoidTag(t.name) {
				tags.push(linkedTagOpen{lowerName: t.name, nameStart: base + t.nameStart, nameEnd: base + t.nameEnd})
			}

			return true
		}

		opener, matched := tags.pop(t.name)
		if !matched {
			return true
		}

		nameStart, nameEnd := base+t.nameStart, base+t.nameEnd
		onOpen := cursor >= opener.nameStart && cursor <= opener.nameEnd
		onClose := cursor >= nameStart && cursor <= nameEnd

		if !onOpen && !onClose {
			return true
		}

		openName, closeName, ok = [2]int{opener.nameStart, opener.nameEnd}, [2]int{nameStart, nameEnd}, true

		return false
	})

	return openName, closeName, ok
}

// pageTag is one tag of a page's markup, by offsets into it.
type pageTag struct {
	name                string // lowercased
	start, end          int    // from its '<' to past its '>'
	nameStart, nameEnd  int
	closing, selfClosed bool
}

// walkPageTags calls visit with each tag of text, a page's markup, where the tag
// ends, until visit answers false, and comment (unless nil) with the extent of
// each comment. A CF tag can stand among an HTML tag's attributes,
// `<li <cfif first>class="first"</cfif>>`: it is a tag of its own, and visited
// before the one around it. A '<' in a string of a #...# opens no tag.
func walkPageTags(text string, comment func(start, end int), visit func(t *pageTag) bool) {
	var attrs openMarkupTag

	for i := 0; i < len(text); {
		if attrs.reading {
			i = attrs.scan(text, i)
			if !attrs.reading {
				if !visit(&attrs.tag) {
					return
				}

				continue
			}
		} else {
			i = nextTagOutsideHashes(text, i)
		}

		if i >= len(text) {
			return
		}

		start := i
		if next, skipped := skipMarkupComment(text, start); skipped {
			if next < 0 {
				return
			}

			if comment != nil {
				comment(start, next)
			}

			i = next

			continue
		}

		t := pageTag{start: start, nameStart: start + 1, closing: strings.HasPrefix(text[start:], "</")}
		if t.closing {
			t.nameStart++
		}

		if t.nameStart >= len(text) || !isTagNameStartByte(text[t.nameStart]) {
			i = start + 1

			continue
		}

		t.nameEnd = t.nameStart + 1
		for t.nameEnd < len(text) && isTagNamePartByte(text[t.nameEnd]) {
			t.nameEnd++
		}

		t.name = strings.ToLower(text[t.nameStart:t.nameEnd])

		if !t.closing && !strings.HasPrefix(t.name, "cf") {
			attrs = openMarkupTag{tag: t, reading: true}
			i = t.nameEnd

			continue
		}

		gt := findExprTagClose(text, t.nameEnd)
		if gt < 0 {
			return
		}

		t.end = gt + 1
		t.selfClosed = text[gt-1] == '/'
		i = t.end

		if !visit(&t) {
			return
		}
	}
}

// openMarkupTag is an HTML start tag whose attributes are being read.
type openMarkupTag struct {
	tag     pageTag
	quote   byte // the one a value is open in, 0 outside them
	reading bool
}

// scan reads on from i to past the tag's '>', when reading becomes false, or to
// the '<' of a CF tag or CFML comment in it.
func (t *openMarkupTag) scan(text string, i int) int {
	for ; i < len(text); i++ {
		switch c := text[i]; {
		case c == '<' && (lex.HasPrefixFold(text[i:], "<cf") || lex.HasPrefixFold(text[i:], "</cf") || strings.HasPrefix(text[i:], "<!---")):
			return i
		case c == '#':
			if end, ok := parser.WholeHashExpr(text, i); ok {
				i = end
			}
		case t.quote != 0:
			if c == t.quote {
				t.quote = 0
			}
		case lex.IsQuote(c):
			t.quote = c
		case c == '>':
			t.reading, t.tag.selfClosed, t.tag.end = false, text[i-1] == '/', i+1

			return i + 1
		}
	}

	return i
}

// nextTagOutsideHashes is the next '<' of text from i that is not in a string
// of a #...#: `#field( prepend = "<div>" )#` opens no tag. It is len(text) when
// there is none.
func nextTagOutsideHashes(text string, i int) int {
	for {
		next := strings.IndexByte(text[i:], '<')
		if next < 0 {
			return len(text)
		}

		hash := strings.IndexByte(text[i:i+next], '#')
		if hash < 0 {
			return i + next
		}

		i += hash

		if end, ok := parser.WholeHashExpr(text, i); ok {
			i = end
		}

		i++
	}
}

// skipMarkupComment is where the comment opening at tagStart ends, -1 when it
// does not; skipped is false when none opens there. CFML comments nest.
func skipMarkupComment(text string, tagStart int) (next int, skipped bool) {
	if strings.HasPrefix(text[tagStart:], "<!---") {
		if end, closed := parser.CFMLCommentEnd(text, tagStart); closed {
			return end, true
		}

		return -1, true
	}

	if strings.HasPrefix(text[tagStart:], "<!--") {
		if end := strings.Index(text[tagStart+4:], "-->"); end >= 0 {
			return tagStart + 4 + end + 3, true
		}

		return -1, true
	}

	return 0, false
}

// pop closes the innermost open tag of a name, and every tag left open in it,
// but for the CFML tags left open in an HTML one: the server pairs those with no
// regard to the markup, and a page can close its <html> inside a <cfoutput>
// opened after it. ok is false when there is no such tag, or it cannot be told.
//
// HTML opened in one branch of a <cfif> and closed after it, or closed in both,
// has no one partner: `<cfif x><div class="a"><cfelse><div></cfif> … </div>`.
// Paired by count, the </div> went with a <div> further out, and typing in one
// renamed the wrong tag. Every tag of that name then open is unsure.
func (l *linkedTags) pop(lower string) (opener linkedTagOpen, ok bool) {
	at := l.at[lower]
	if len(at) == 0 {
		return linkedTagOpen{}, false
	}

	i := at[len(at)-1]
	isCF := strings.HasPrefix(lower, "cf")

	if !isCF && len(l.blocks) > 0 && l.blocks[len(l.blocks)-1] > i {
		l.unsure[lower] = len(at)

		return linkedTagOpen{}, false
	}

	opener = l.open[i]
	sure := len(at) > l.unsure[lower]

	var kept []linkedTagOpen

	for k := len(l.open) - 1; k >= i; k-- {
		name := l.open[k].lowerName
		left := len(l.at[name]) - 1
		l.at[name] = l.at[name][:left]
		l.unsure[name] = min(l.unsure[name], left)

		if isCF && !strings.HasPrefix(name, "cf") {
			l.unsure[name] = left
		}

		if isCFMLBlock(name) {
			l.blocks = l.blocks[:len(l.blocks)-1]
		} else if !isCF && strings.HasPrefix(name, "cf") {
			kept = append(kept, l.open[k])
		}
	}

	l.open = l.open[:i]

	for _, tag := range slices.Backward(kept) {
		l.push(tag)
	}

	return opener, sure
}

// isCFMLBlock reports whether a tag of this name is a branch or a loop, which
// always has a closing tag; <cfinvoke> and others may have none.
func isCFMLBlock(lower string) bool {
	switch lower {
	case "cfif", "cfloop", "cfswitch", "cfcase", "cfdefaultcase":
		return true
	default:
		return false
	}
}

func isTagNameStartByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isTagNamePartByte(c byte) bool {
	return isTagNameStartByte(c) || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == ':'
}

func isLinkedVoidTag(lower string) bool {
	switch lower {
	case "cfset", "cfparam", "cfargument", "cfreturn", "cfinclude", "cfabort",
		"cfbreak", "cfcontinue", "cfexit", "cfthrow", "cfrethrow", "cfelse",
		"cfelseif", "cfproperty", "cfimport", "cfdump", "cflocation", "cfheader",
		"cfcookie", "cfcontent", "cflog", "cfqueryparam", "cfprocparam", "cfhttpparam",
		"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta",
		"param", "source", "track", "wbr":
		return true
	default:
		return false
	}
}
