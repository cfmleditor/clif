package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// proseLookback bounds the text read around the cursor for the tag it is in.
const proseLookback = 4096

// inProse reports whether what is typed at the cursor is not code: a comment,
// or a page's text outside its tags and `#…#`.
func (s *Server) inProse(params *protocol.CompletionParams, cc *completionContext, content string) bool {
	docURI, line := params.TextDocument.URI, int(params.Position.Line)

	pr := s.parseResultOf(docURI)
	if pr == nil {
		return false
	}

	// A page with no CF tag and no closing tag yet parses as script, where the "//" of a link in
	// it would be a comment.
	if !isNewPage(docURI, content, pr) && pr.InComment(content, line, cc.char) {
		return true
	}

	if cc.inScriptRegion || cc.inHashExpr || cc.closing || cc.typingTag ||
		cc.triggeredByTag || cc.triggeredByClose || cc.tagName != "" {
		return false
	}

	at := lineStartOffset(content, line) + cc.char

	// A tag with a '>' before the cursor: `<cfset f = () => x.`.
	if open := lastIndexFold(content[max(0, at-proseLookback):at], "<cf"); open >= 0 {
		open += max(0, at-proseLookback)
		if tags := parser.CFTags(content[open:min(len(content), at+proseLookback)]); len(tags) > 0 && open+tags[0].End > at {
			return false
		}
	}

	// A `#…#` over several lines.
	from := strings.LastIndexByte(content[:at], '>') + 1

	_, _, inHash := parser.OpenHashExpr(content, from, at)

	return !inHash
}
