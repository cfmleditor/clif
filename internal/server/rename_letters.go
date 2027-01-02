package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"unicode"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// clif reads a name as the letters a to z, digits, `_` and `$`. Adobe
// ColdFusion takes any letter, so the `ve` in `naïve` looks like a variable of
// its own, and a rename of `ve` rewrote the end of the longer name. A rename
// that would is refused: nobody can tell from the code left that it happened.

// handlePrepareRename answers textDocument/prepareRename.
func (s *Server) handlePrepareRename(ctx context.Context, rawParams []byte) (any, error) {
	got, err := s.prepareRename(ctx, rawParams)

	ph, ok := got.(protocol.PrepareRenamePlaceholder)
	if err != nil || !ok {
		return got, err
	}

	var params protocol.PrepareRenameParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	if err := s.cutsAName(params.TextDocument.URI, []protocol.Range{ph.Range}); err != nil {
		return nil, err
	}

	return ph, nil
}

// handleRename answers textDocument/rename.
func (s *Server) handleRename(ctx context.Context, rawParams []byte) (any, error) {
	got, err := s.rename(ctx, rawParams)

	edit, ok := got.(*protocol.WorkspaceEdit)
	if err != nil || !ok || edit == nil {
		return got, err
	}

	for docURI, edits := range edit.Changes {
		ranges := make([]protocol.Range, 0, len(edits))
		for i := range edits {
			ranges = append(ranges, edits[i].Range)
		}

		if err := s.cutsAName(docURI, ranges); err != nil {
			return nil, err
		}
	}

	for _, change := range edit.DocumentChanges {
		doc, ok := change.(*protocol.TextDocumentEdit)
		if !ok {
			continue
		}

		ranges := make([]protocol.Range, 0, len(doc.Edits))

		for _, e := range doc.Edits {
			if te, ok := e.(*protocol.TextEdit); ok {
				ranges = append(ranges, te.Range)
			}
		}

		if err := s.cutsAName(doc.TextDocument.URI, ranges); err != nil {
			return nil, err
		}
	}

	return edit, nil
}

// cutsAName is the refusal of a rename that writes ranges of docURI when one of
// them is part of a longer name, one with a letter outside a to z beside it.
func (s *Server) cutsAName(docURI uri.URI, ranges []protocol.Range) error {
	path := fileuri.Path(docURI)

	content, err := vfs.ReadString(s.refsFS(), path)
	if err != nil || isASCII(content) {
		return nil //nolint:nilerr // The rename made these edits from the file: one gone since is the client's to refuse.
	}

	lines := parser.NewLineTable(content)

	for _, r := range ranges {
		from, ok := lines.Start(int(r.Start.Line))
		to, okEnd := lines.Start(int(r.End.Line))

		if !ok || !okEnd {
			continue
		}

		from += byteCol(content[from:], 0, r.Start.Character)
		to += byteCol(content[to:], 0, r.End.Character)

		before, _ := utf8.DecodeLastRuneInString(content[:from])
		after, _ := utf8.DecodeRuneInString(content[to:])

		if accented(before) || accented(after) {
			return errors.New("cannot rename: '" + content[from:to] + "' is part of a longer name in " + filepath.Base(path) +
				", and clif does not rename names with letters outside a to z")
		}
	}

	return nil
}

// accented reports whether r is a letter, or the mark on one, clif does not
// take for part of a name.
func accented(r rune) bool {
	return r >= utf8.RuneSelf && r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsMark(r))
}
