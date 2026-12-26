package server

import (
	"context"
	"encoding/json/v2"
	"strings"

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

	content, ok := s.getDocument(params.TextDocument.URI)
	if !ok || content == "" {
		return nil, nil
	}

	lines := parser.NewLineTable(content)

	lineStart, ok := lines.Start(int(params.Position.Line))
	if !ok {
		return nil, nil
	}

	cursor := lineStart + byteCol(content, int(params.Position.Line), params.Position.Character)

	openSpan, closeSpan, found := findLinkedTagPair(content, cursor)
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
// content and returns the byte spans [start, end] of the opening and closing
// tag names if cursor lies on either name.
func findLinkedTagPair(content string, cursor int) (openName, closeName [2]int, ok bool) {
	tags := linkedTags{at: map[string][]int{}, unsure: map[string]int{}}

	for _, r := range parser.ClassifyRegions(content) {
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
	for i := 0; i < len(text); {
		lt := strings.IndexByte(text[i:], '<')
		if lt < 0 {
			break
		}

		tagStart := i + lt
		if next, skipped := skipMarkupComment(text, tagStart); skipped {
			if next < 0 {
				break
			}

			i = next

			continue
		}

		if tagStart+1 >= len(text) || text[tagStart+1] == '!' || text[tagStart+1] == '?' {
			i = tagStart + 1

			continue
		}

		isClose := text[tagStart+1] == '/'
		nameStart := tagStart + 1

		if isClose {
			nameStart++
		}

		if nameStart >= len(text) || !isTagNameStartByte(text[nameStart]) {
			i = tagStart + 1

			continue
		}

		nameEnd := nameStart + 1
		for nameEnd < len(text) && isTagNamePartByte(text[nameEnd]) {
			nameEnd++
		}

		tagEnd := findExprTagClose(text, nameEnd)
		if tagEnd < 0 {
			break
		}

		lower := strings.ToLower(text[nameStart:nameEnd])
		absStart := base + nameStart
		absEnd := base + nameEnd

		if !isClose {
			selfClosed := tagEnd > nameEnd && text[tagEnd-1] == '/'
			if !selfClosed && !isLinkedVoidTag(lower) {
				tags.push(linkedTagOpen{lowerName: lower, nameStart: absStart, nameEnd: absEnd})
			}

			i = tagEnd + 1

			continue
		}

		if opener, matched := tags.pop(lower); matched {
			onOpen := cursor >= opener.nameStart && cursor <= opener.nameEnd
			onClose := cursor >= absStart && cursor <= absEnd

			if onOpen || onClose {
				return [2]int{opener.nameStart, opener.nameEnd}, [2]int{absStart, absEnd}, true
			}
		}

		i = tagEnd + 1
	}

	return [2]int{}, [2]int{}, false
}

func skipMarkupComment(text string, tagStart int) (int, bool) {
	if strings.HasPrefix(text[tagStart:], "<!---") {
		if end := strings.Index(text[tagStart+5:], "--->"); end >= 0 {
			return tagStart + 5 + end + 4, true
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

// pop closes the innermost open tag of a name, and every tag left open in it.
// ok is false when there is none, or it cannot be told.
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
		}
	}

	l.open = l.open[:i]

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
