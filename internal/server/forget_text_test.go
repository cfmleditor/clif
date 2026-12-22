package server

import (
	"context"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// TestReplacedDocumentTextIsLetGo: the resolver's text caches hold an open
// document's current text and no version an edit or a close has ended. They
// kept each until later versions pushed it out: 44MB of old copies of four
// files after 7,800 edits.
func TestReplacedDocumentTextIsLetGo(t *testing.T) {
	ctx := context.Background()
	s := newTestServer()
	u := uri.File(t.TempDir() + "/ForgetText.cfc")
	first := "component {\n\tfunction a() {\n\t\tvar x = b();\n\t\tx.go();\n\t}\n\tfunction b() { return this; }\n}\n"

	ask := func() {
		t.Helper()

		explainCall(t, s, string(u), 3)
	}

	_, err := s.handleDidOpen(ctx, mustJSON(t, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: u, LanguageID: "cfml", Version: 1, Text: first},
	}))
	if err != nil {
		t.Fatal(err)
	}

	ask()

	if !resolve.HoldsText(first) {
		t.Fatal("the open text is not cached, so this test shows nothing")
	}

	at := protocol.Position{Line: 3}

	_, err = s.handleDidChange(ctx, mustJSON(t, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: u}, Version: 2},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{Range: protocol.Range{Start: at, End: at}, Text: " "},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	if resolve.HoldsText(first) {
		t.Error("the text the edit replaced is still held")
	}

	ask()

	second := strings.Replace(first, "\t\tx.go", " \t\tx.go", 1)
	if !resolve.HoldsText(second) {
		t.Fatal("the edited text is not cached, so the close below shows nothing")
	}

	if _, err := s.handleDidClose(ctx, mustJSON(t, protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{URI: u}})); err != nil {
		t.Fatal(err)
	}

	if resolve.HoldsText(second) {
		t.Error("the closed document's text is still held")
	}
}
