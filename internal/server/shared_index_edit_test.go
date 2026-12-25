package server

import (
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
)

// Two sessions share an index, as two windows on one project do. The entries
// for a file both have open follow whichever edited it last, and an edit that
// reaches the second session is not applied to them twice.
func TestAFileOpenInTwoSessionsIsIndexedAsLastEdited(t *testing.T) {
	const (
		src    = "component {\n\tfunction a() {\n\t\treturn 1;\n\t}\n\tfunction b() {\n\t\treturn 2;\n\t}\n}\n"
		docURI = uri.URI("file:///ws/Two.cfc")
	)

	idx := index.New()
	first := NewServer(nil, cflog.NewLogger(false), idx)
	second := NewServer(nil, cflog.NewLogger(false), idx)

	change := func(s *Server, c protocol.TextDocumentContentChangeEvent) {
		t.Helper()

		_, err := s.handleDidChange(t.Context(), makeCall(t, "", protocol.DidChangeTextDocumentParams{
			TextDocument:   protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI}, Version: 2},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{c},
		}))
		if err != nil {
			t.Fatal(err)
		}

		// As a request does, which runs a reparse put off until then.
		s.lockDoc(docURI)()
	}

	wantB := func(when string, want uint32) {
		t.Helper()

		if got := idx.FunctionInFile(docURI, "b").Line; got != want {
			t.Errorf("%s: b is on line %d, want %d", when, got, want)
		}
	}

	for _, s := range []*Server{first, second} {
		s.setDocument(docURI, src)
		s.reparseDocument(docURI, src)
	}

	twoLines := partial(2, 2, "\t\tvar x = 1;\n\t\tvar y = 2;\n")

	change(first, twoLines)
	wantB("typed in the first", 6)

	change(second, twoLines)
	wantB("the second reloaded the save", 6)

	change(second, partial(2, 3, ""))
	wantB("a line removed in the second", 5)

	// Read from disk under an open document, as a session starting does.
	second.applyIndexResult(docURI, second.parseContentForIndex(docURI, src), index.DiskStamp{})
	change(second, partial(2, 2, "\n"))
	wantB("edited after the file was read from disk", 6)
}
