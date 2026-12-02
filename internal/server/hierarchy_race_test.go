package server

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func TestCallHierarchyAndTypeHierarchyRaceWithConcurrentEdits(t *testing.T) {
	dir := t.TempDir()

	basePath := filepath.Join(dir, "Base.cfc")
	childPath := filepath.Join(dir, "Child.cfc")

	baseSrc := "component {\n  function baseMethod() { return 1; }\n}\n"
	childSrc := "component extends=\"Base\" {\n  function run() { return this.baseMethod(); }\n}\n"

	if err := os.WriteFile(basePath, []byte(baseSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(childPath, []byte(childSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()

	baseURI := uri.File(basePath)
	childURI := uri.File(childPath)

	s.setDocument(baseURI, baseSrc)
	s.setDocument(childURI, childSrc)

	changeChild := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: childURI},
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangeWholeDocument{Text: childSrc + "\n"},
		},
	})
	changeBase := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: baseURI},
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangeWholeDocument{Text: baseSrc + "\n"},
		},
	})

	outParams, err := json.Marshal(protocol.CallHierarchyOutgoingCallsParams{
		Item: protocol.CallHierarchyItem{
			Name: "run",
			URI:  childURI,
			SelectionRange: protocol.Range{
				Start: protocol.Position{Line: 1, Character: 11},
				End:   protocol.Position{Line: 1, Character: 14},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	wg.Add(4)

	go func() {
		defer wg.Done()

		for range 25 {
			_, _ = s.handleDidChange(context.Background(), changeChild)
			_, _ = s.handleDidChange(context.Background(), changeBase)
		}
	}()

	go func() {
		defer wg.Done()

		for range 25 {
			_, _ = s.handleCallHierarchyOutgoingCalls(context.Background(), outParams)
		}
	}()

	go func() {
		defer wg.Done()

		for range 25 {
			_ = s.extendsForFile(childURI, childPath)
		}
	}()

	go func() {
		defer wg.Done()

		for range 25 {
			_ = s.funcsForFile(baseURI, basePath)
		}
	}()

	wg.Wait()
}
