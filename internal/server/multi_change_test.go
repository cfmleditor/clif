package server

import (
	"context"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// The index follows each of several changes sent at once, as an editor with
// two cursors sends them.
func TestIndexFollowsSeveralChangesAtOnce(t *testing.T) {
	const src = "component {\n\tfunction a() {\n\t\tvar x = 1;\n\t}\n\tfunction b() {\n\t\tvar x = 1;\n\t}\n\tfunction c() {\n\t\tvar x = 1;\n\t}\n\tfunction d() {\n\t}\n}\n"

	line := func(n uint32) *protocol.TextDocumentContentChangePartial {
		at := protocol.Position{Line: n}

		return &protocol.TextDocumentContentChangePartial{Range: protocol.Range{Start: at, End: at}, Text: "\n"}
	}

	for name, changes := range map[string][]protocol.TextDocumentContentChangeEvent{
		"from the bottom up": {line(8), line(2)},
		"from the top down":  {line(2), line(9)},
		"after a new text": {
			&protocol.TextDocumentContentChangeWholeDocument{Text: "\n\n" + src},
			line(4),
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer()
			docURI := uri.URI("file:///ws/Multi.cfc")

			srv.setDocument(docURI, src)
			srv.reparseDocument(docURI, src)

			_, err := srv.handleDidChange(context.Background(), makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
				TextDocument:   protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI}},
				ContentChanges: changes,
			}))
			if err != nil {
				t.Fatal(err)
			}

			// As a request does, which runs a reparse put off until then.
			defer srv.lockDoc(docURI)()

			content, _ := srv.getDocument(docURI)
			for i, text := range strings.Split(content, "\n") {
				_, name, ok := strings.Cut(text, "function ")
				if !ok {
					continue
				}

				name, _, _ = strings.Cut(name, "(")
				if d := srv.index.FunctionInFile(docURI, name); d == nil || int(d.Line) != i {
					t.Errorf("%s is on line %d, the index has %+v", name, i, d)
				}
			}
		})
	}
}
