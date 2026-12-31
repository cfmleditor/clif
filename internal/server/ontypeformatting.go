package server

import (
	"context"
	"encoding/json/v2"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

func (s *Server) handleOnTypeFormatting(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DocumentOnTypeFormattingParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	if params.Ch != ">" {
		return []protocol.TextEdit{}, nil
	}

	content, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return []protocol.TextEdit{}, nil
	}

	line := int(params.Position.Line)

	return onTypeEdits(content, line, byteCol(content, line, params.Position.Character)), nil
}

// onTypeEdits is the handler's decision, separated from its plumbing so a test
// can measure what it costs without a JSON round trip swamping the answer.
// char is a byte column; the edit it returns is in LSP characters.
func onTypeEdits(content string, line, char int) []protocol.TextEdit {
	// One line, for the reason duplicateGtCompletion gives: this runs on every
	// '>' the user types, and splitting the document to read one row of it was
	// 400us and 519KB of that keystroke on a 32,000-line component.
	//
	// The bound is explicit rather than left to the slice below. A line past
	// the end of the document comes back empty, and a character past the end of
	// its line is a position no editor should send — but the old spelling
	// happened to tolerate one, because the line it sliced carried its newline
	// and so was a byte longer than the line the position describes.
	lineText := parser.LineTextAt(content, line)
	if char > len(lineText) {
		return []protocol.TextEdit{}
	}

	around, ok := gtClosesTag(lineText, char)
	if !ok {
		return []protocol.TextEdit{}
	}

	// The next '>' is a second one for this tag when nothing but space stands
	// before it, and the tags around this one have theirs after it.
	rest := lineText[char:]
	idx, found := -1, 0

	for i := 0; i < len(rest) && (rest[i] == '>' || lex.IsRegexpSpace(rest[i])); i++ {
		if rest[i] == '>' {
			if idx < 0 {
				idx = i
			}

			found++
		}
	}

	// One whose attribute value holds this tag has its '>' after the quote.
	needed := 0
	for i := len(around) - 1; i >= 0 && around[i].quote == 0; i-- {
		needed++
	}

	if found <= needed || openTagAbove(content, line, char) {
		return []protocol.TextEdit{}
	}

	// Remove the typed '>' and the whitespace and the original '>'.
	// Result: cursor ends up after the original '>' position (which stays).
	endChar := char + idx + 1
	edits := []protocol.TextEdit{{
		Range: protocol.Range{
			Start: protocol.Position{Line: conv.Uint32(line), Character: lineCol(lineText, char-1)},
			End:   protocol.Position{Line: conv.Uint32(line), Character: lineCol(lineText, endChar)},
		},
		NewText: ">",
	}}

	return edits
}
