package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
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

	return !inOpenExpression(content, cursorOffset(content, line, cc.char))
}

// inOpenExpression reports whether offset at of a page's text is in a CF tag
// that has a '>' before it, `<cfset f = () => x.`, or in a `#…#` over several
// lines.
func inOpenExpression(content string, at int) bool {
	if open := lastIndexFold(content[max(0, at-proseLookback):at], "<cf"); open >= 0 {
		open += max(0, at-proseLookback)
		if tags := parser.CFTags(content[open:min(len(content), at+proseLookback)]); len(tags) > 0 && open+tags[0].End > at {
			return true
		}
	}

	from := strings.LastIndexByte(content[:at], '>') + 1

	_, _, inHash := parser.OpenHashExpr(content, from, at)

	return inHash
}

// callPlace is what a call is written in.
type callPlace uint8

const (
	codePlace callPlace = iota // CFML, or a comment, whose code may be CFML
	attrPlace                  // the value of an HTML tag's attribute: onclick="save()"
	textPlace                  // a page's text, where a call is JavaScript's
)

// callPlaceAt is what the call at char of line is written in.
func (s *Server) callPlaceAt(docURI uri.URI, content string, line, char int) callPlace {
	pr := s.parseResultOf(docURI)
	if pr == nil || isNewPage(docURI, content, pr) || pr.InScript(content, line, char) || pr.InComment(content, line, char) ||
		parser.IsInsideHashExpr(content, line, char) || parser.IsInsideTagHash(content, line, char) {
		return codePlace
	}

	tag := parser.FindEnclosingTag(content, line, char)
	if strings.HasPrefix(tag, "cf") || strings.Contains(tag, ":") || inOpenExpression(content, cursorOffset(content, line, char)) {
		return codePlace
	}

	if tag != "" {
		return attrPlace
	}

	return textPlace
}
