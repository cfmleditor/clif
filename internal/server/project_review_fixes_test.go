package server

import (
	"context"
	"encoding/json/v2"
	"sync"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func openReviewTestDoc(t *testing.T, s *Server, docURI uri.URI, content string) {
	t.Helper()

	raw, err := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:     docURI,
			Version: 1,
			Text:    content,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidOpen(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
}

func TestSelectionRangeLeadingIndentContainsCursor(t *testing.T) {
	t.Parallel()

	s := newTestServer()
	docURI := uri.URI("file:///test/indent.cfm")
	content := "    foo\n    \n"
	openReviewTestDoc(t, s, docURI, content)

	for _, tc := range []struct {
		name string
		pos  protocol.Position
	}{
		{"leading spaces before code", protocol.Position{Line: 0, Character: 1}},
		{"whitespace-only line at col 0", protocol.Position{Line: 1, Character: 0}},
	} {
		raw, err := json.Marshal(protocol.SelectionRangeParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Positions:    []protocol.Position{tc.pos},
		})
		if err != nil {
			t.Fatal(err)
		}

		res, err := s.handleSelectionRange(context.Background(), raw)
		if err != nil {
			t.Fatalf("%s: handleSelectionRange error: %v", tc.name, err)
		}

		ranges, ok := res.([]protocol.SelectionRange)
		if !ok || len(ranges) != 1 {
			t.Fatalf("%s: expected 1 SelectionRange, got %#v", tc.name, res)
		}

		r := ranges[0].Range
		if r.Start.Line > tc.pos.Line || (r.Start.Line == tc.pos.Line && r.Start.Character > tc.pos.Character) ||
			r.End.Line < tc.pos.Line || (r.End.Line == tc.pos.Line && r.End.Character < tc.pos.Character) {
			t.Errorf("%s: innermost range %+v does not contain cursor %+v", tc.name, r, tc.pos)
		}
	}
}

func TestOpenTagsAtDoctypeNotComment(t *testing.T) {
	t.Parallel()

	line := `<!DOCTYPE html><div>`

	tags := openTagsAt(line, len(line)-1)
	if len(tags) != 1 || tags[0].comment {
		t.Fatalf("expected 1 non-comment open tag for <div> after <!DOCTYPE html>, got %+v", tags)
	}
}

func TestDocumentParseRejectsMismatchedContent(t *testing.T) {
	t.Parallel()

	s := newTestServer()
	docURI := uri.URI("file:///test/mismatch.cfc")
	orig := "component {\n\tfunction f() {\n\t\tvar a = 1;\n\t}\n}\n"
	openReviewTestDoc(t, s, docURI, orig)

	alt := "component {\n\tfunction f() {\n\t\tvar b = 2;\n\t}\n}\n"

	pr := s.documentParse(docURI, alt)
	if pr.Content != alt {
		t.Fatalf("expected documentParse to parse alt content, got cached content %q", pr.Content)
	}
}

func TestRebuildFileCompletionCacheSkipsStalePR(t *testing.T) {
	t.Parallel()

	s := newTestServer()
	docURI := uri.URI("file:///test/stale.cfc")

	prOld := parser.Parse(docURI, "component {\n\tvariables.oldVar = 1;\n}\n")
	prNew := parser.Parse(docURI, "component {\n\tvariables.newVar = 1;\n}\n")

	s.mu.Lock()
	s.documents[docURI] = prNew.Content
	s.parseResults[docURI] = prNew
	s.mu.Unlock()

	s.rebuildFileCompletionCacheFromPR(docURI, prNew)
	// A stale didOpen goroutine holding prOld must not overwrite prNew's cache.
	s.rebuildFileCompletionCacheFromPR(docURI, prOld)

	items := s.compCache.GetFile(docURI)
	if len(items) == 0 {
		t.Fatal("expected completion cache entry for docURI")
	}

	hasNew, hasOld := false, false

	for _, it := range items {
		if it.Label == "variables.newVar" || it.Label == "newVar" {
			hasNew = true
		}

		if it.Label == "variables.oldVar" || it.Label == "oldVar" {
			hasOld = true
		}
	}

	if !hasNew || hasOld {
		t.Fatalf("stale PR overwrote completion cache: hasNew=%v hasOld=%v items=%+v", hasNew, hasOld, items)
	}
}

func TestRouteDiagnosticsPublishAndScheduleRace(t *testing.T) {
	t.Parallel()

	s := newTestServer()
	docURI := uri.URI("file:///test/routes.cfc")
	openReviewTestDoc(t, s, docURI, "component {\n\tfunction configure() {}\n}\n")

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()

		for range 50 {
			s.scheduleRouteDiagnostics(docURI)
		}
	}()

	go func() {
		defer wg.Done()

		for range 50 {
			s.publishRouteDiagnostics(docURI)
		}
	}()

	wg.Wait()
	s.stopRouteDiagnostics()
}

func TestLinkedEditingAndDeclarationConcurrentWithReparse(t *testing.T) {
	t.Parallel()

	s := newTestServer()
	docURI := uri.URI("file:///test/concurrent.cfc")
	content := "component {\n\tpublic void function save() {\n\t\treturn;\n\t}\n}\n"
	openReviewTestDoc(t, s, docURI, content)

	declParams, err := json.Marshal(protocol.DeclarationParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: 1, Character: 23},
	})
	if err != nil {
		t.Fatal(err)
	}

	linkParams, err := json.Marshal(protocol.LinkedEditingRangeParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: 1, Character: 5},
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()

		for range 30 {
			unlock := s.lockDocOnly(docURI)
			if pr := s.parseResultOf(docURI); pr != nil {
				pr.ApplyFullReplace(content)
			}

			unlock()
		}
	}()

	go func() {
		defer wg.Done()

		for range 30 {
			_, _ = s.handleDeclaration(context.Background(), declParams)
		}
	}()

	go func() {
		defer wg.Done()

		for range 30 {
			_, _ = s.handleLinkedEditingRange(context.Background(), linkParams)
		}
	}()

	wg.Wait()
}
