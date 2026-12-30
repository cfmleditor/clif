package server

import (
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/parser"
)

// Shorthands and reference implementations the tests use and the program does
// not, kept here so that the shipped code holds only what runs.

// rangeEdits returns the edits that bring lines [first,last] of content into
// line with formatted, and no others.
//
// Lines are matched on their trimmed text. Matching raw lines would be simpler
// and much worse: re-indenting a block changes every raw line in it, leaving no
// common line for the diff to anchor on, and the whole block would come back as
// one hunk that a partial selection could only over-apply. Trimmed, a
// re-indented line still matches itself, the diff sees only the lines the
// formatter genuinely added or removed, and the indentation change is emitted
// per line.
func rangeEdits(content, formatted string, first, last int) []protocol.TextEdit {
	return rangesEdits(content, formatted, nil, []lineRange{{first, last}})
}

// structureRunIsLatest reports whether run is still the latest check of docURI.
func (s *Server) structureRunIsLatest(docURI uri.URI, run structureRun) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.isLatestStructureRun(docURI, run)
}

func buildDocumentSymbols(docURI uri.URI, pr *parser.ParseResult) []protocol.DocumentSymbol {
	return buildDocumentSymbolsWithFrameworks(docURI, pr, nil)
}
