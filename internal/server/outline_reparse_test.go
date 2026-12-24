package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// TestAnArgumentEditedOnItsOwnLineIsRead: an edit inside a function keeps what
// the parse read of its signature, and arguments on lines of their own are
// inside it, so signature help showed the old ones until the file was saved.
func TestAnArgumentEditedOnItsOwnLineIsRead(t *testing.T) {
	srv := newTestServer()
	docURI := uri.URI("file:///outline.cfc")

	open := makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, Text: "component {\n\tfunction one(\n\t\ta\n\t){\n\t\treturn 1;\n\t}\n}\n"},
	})
	if _, err := srv.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	edit := func(line, char uint32, insert string) {
		t.Helper()

		at := protocol.Position{Line: line, Character: char}

		change := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI}},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{
				&protocol.TextDocumentContentChangePartial{Range: protocol.Range{Start: at, End: at}, Text: insert},
			},
		})
		if _, err := srv.handleDidChange(context.Background(), change); err != nil {
			t.Fatal(err)
		}
	}

	// functions is what the index holds, once it holds want or a while has passed.
	functions := func(want string) string {
		var got string

		for range 60 {
			var b strings.Builder

			for _, f := range srv.index.FunctionsForFile(docURI) {
				b.WriteString(f.Name + "(")

				for _, p := range f.Arguments {
					b.WriteString(p.Name + " ")
				}

				b.WriteString(")")
			}

			if got = b.String(); got == want {
				break
			}

			time.Sleep(50 * time.Millisecond)
		}

		return got
	}

	edit(2, 3, "bc")

	if got := functions("one(abc )"); got != "one(abc )" {
		t.Errorf("after the argument was edited the index holds %s", got)
	}

	// A brace still open leaves the functions as they were.
	edit(4, 2, "if ( abc ) {")
	time.Sleep(2 * reparseDelay)

	if got := functions("one(abc )"); got != "one(abc )" {
		t.Errorf("with a brace open the index holds %s", got)
	}

	edit(4, 14, "}\n\t}\n\tfunction two(){\n\t\t")

	if got := functions("one(abc )two()"); got != "one(abc )two()" {
		t.Errorf("after the function was split the index holds %s", got)
	}
}
