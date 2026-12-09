package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// The providers beyond definition that the `cfmleditor` extension registers
// natively and stands down while this server runs (hover, document highlight,
// folding), replayed over the same fixture workspace as
// definition_conformance_test.go. Each case asks only what a user would see.

func conformanceDoc(t *testing.T, srv *Server, rel string) (uri.URI, string) {
	t.Helper()

	docURI := uri.URI("file://" + filepath.Join(conformanceDir(), filepath.FromSlash(rel)))

	content, ok := srv.getDocument(docURI)
	if !ok {
		t.Fatalf("fixture %s was not indexed", rel)
	}

	return docURI, content
}

func conformanceRequest(t *testing.T, params any) []byte {
	t.Helper()

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}

	return raw
}

func TestHoverConformanceWithTheExtension(t *testing.T) {
	srv := newConformanceServer(t)

	cases := []struct{ name, file, at string }{
		{"hover/method-of-component-var", "cfml/WidgetCallMethods.cfc", `widget.|render()`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			docURI, content := conformanceDoc(t, srv, c.file)
			line, char := cursorPosition(t, content, c.at)

			res, err := srv.handleHover(context.Background(), conformanceRequest(t, protocol.HoverParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: line, Character: char},
				},
			}))
			if err != nil {
				t.Fatal(err)
			}

			hover, ok := res.(*protocol.Hover)
			if !ok || hover == nil || hoverText(hover) == "" {
				t.Fatalf("want hover text for %s, got %#v", c.at, res)
			}
		})
	}
}

func TestDocumentHighlightConformanceWithTheExtension(t *testing.T) {
	srv := newConformanceServer(t)
	docURI, content := conformanceDoc(t, srv, "cfml/Widget.cfc")
	line, char := cursorPosition(t, content, `<cfset |variables.name = arguments.name>`)
	char += utf16Len("variables.")

	res, err := srv.handleDocumentHighlight(context.Background(), conformanceRequest(t, protocol.DocumentHighlightParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: char},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	highlights, _ := res.([]protocol.DocumentHighlight)
	// variables.name is read in init, render, clone and clone_with_static.
	if len(highlights) < 3 {
		t.Errorf("want every use of variables.name highlighted, got %d: %+v", len(highlights), highlights)
	}
}

func TestFoldingConformanceWithTheExtension(t *testing.T) {
	srv := newConformanceServer(t)
	docURI, _ := conformanceDoc(t, srv, "cfml/Widget.cfc")

	res, err := srv.handleFoldingRange(context.Background(), conformanceRequest(t, protocol.FoldingRangeParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
	}))
	if err != nil {
		t.Fatal(err)
	}

	ranges, _ := res.([]protocol.FoldingRange)

	// One fold per <cffunction> (4 live) plus the <cfcomponent> and the
	// multi-line comment that contains a nested comment.
	if len(ranges) < 6 {
		t.Fatalf("want at least 6 folds in Widget.cfc, got %d: %+v", len(ranges), ranges)
	}
}

func hoverText(h *protocol.Hover) string {
	raw, err := json.Marshal(h.Contents)
	if err != nil {
		return ""
	}

	return string(raw)
}
