package server

import (
	"context"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func TestInlineValue_CapabilityAdvertised(t *testing.T) {
	s := newTestServer()
	if p, _ := s.capabilities().InlineValueProvider.(protocol.Boolean); !bool(p) {
		t.Fatal("expected InlineValueProvider to be advertised as true")
	}
}

func TestInlineValue_ScriptFunctionRespectsStoppedLocationAndScope(t *testing.T) {
	s := newTestServer()
	docURI := uri.URI("file:///workspace/Service.cfc")
	content := `component {
	function earlier(numeric oldArg) {
		var ignored = oldArg + 1;
		return ignored;
	}

	function calculate(numeric price, numeric qty) {
		var subtotal = price * qty;
		var tax = local.subtotal * 0.1;
		// comment with fakeVar
		var label = "Total: #subtotal#";
		var total = subtotal + tax;
		var afterStop = total * 2;
		return afterStop;
	}
}
`

	openRaw := mustMarshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        docURI,
			LanguageID: "cfml",
			Version:    1,
			Text:       content,
		},
	})
	if _, err := s.handleDidOpen(context.Background(), openRaw); err != nil {
		t.Fatalf("didOpen: %v", err)
	}

	// Stopped on line 11 (`var total = subtotal + tax;`), end of line.
	params := protocol.InlineValueParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Range: protocol.Range{
			Start: protocol.Position{Line: 0, Character: 0},
			End:   protocol.Position{Line: 15, Character: 0},
		},
		Context: protocol.InlineValueContext{
			FrameID: 1,
			StoppedLocation: protocol.Range{
				Start: protocol.Position{Line: 11, Character: 0},
				End:   protocol.Position{Line: 11, Character: 30},
			},
		},
	}

	res, err := s.handleInlineValue(context.Background(), mustMarshal(params))
	if err != nil {
		t.Fatalf("handleInlineValue: %v", err)
	}

	vals, ok := res.([]protocol.InlineValue)
	if !ok {
		t.Fatalf("unexpected result type %T", res)
	}

	gotLookups := map[string]bool{}
	gotExprs := map[string]bool{}

	for _, v := range vals {
		switch iv := v.(type) {
		case *protocol.InlineValueVariableLookup:
			if iv.CaseSensitiveLookup {
				t.Errorf("expected case-insensitive lookup for %v", *iv.VariableName)
			}

			gotLookups[*iv.VariableName] = true
		case *protocol.InlineValueEvaluatableExpression:
			gotExprs[*iv.Expression] = true
		}
	}

	for _, want := range []string{"price", "qty", "subtotal", "tax", "label", "total"} {
		if !gotLookups[want] {
			t.Errorf("expected variable lookup %q in %v", want, gotLookups)
		}
	}

	if !gotExprs["local.subtotal"] {
		t.Errorf("expected evaluatable expression local.subtotal in %v", gotExprs)
	}

	for _, forbidden := range []string{"oldArg", "ignored", "fakeVar", "afterStop", "var", "numeric", "function"} {
		if gotLookups[forbidden] || gotExprs[forbidden] {
			t.Errorf("unexpected inline value %q", forbidden)
		}
	}
}

func TestInlineValue_TagTemplateExpressionsAndHashes(t *testing.T) {
	s := newTestServer()
	docURI := uri.URI("file:///workspace/view.cfm")
	content := `<cfset userName = url.name>
<!--- #commentedOut# --->
<cfif len(userName)>
	<cfoutput>Hello #userName# (#form.role#)</cfoutput>
</cfif>
<cfset neverReached = 1>
`

	openRaw := mustMarshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        docURI,
			LanguageID: "cfml",
			Version:    1,
			Text:       content,
		},
	})
	if _, err := s.handleDidOpen(context.Background(), openRaw); err != nil {
		t.Fatalf("didOpen: %v", err)
	}

	params := protocol.InlineValueParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Range: protocol.Range{
			Start: protocol.Position{Line: 0, Character: 0},
			End:   protocol.Position{Line: 5, Character: 0},
		},
		Context: protocol.InlineValueContext{
			FrameID: 1,
			StoppedLocation: protocol.Range{
				Start: protocol.Position{Line: 3, Character: 0},
				End:   protocol.Position{Line: 3, Character: 60},
			},
		},
	}

	res, err := s.handleInlineValue(context.Background(), mustMarshal(params))
	if err != nil {
		t.Fatalf("handleInlineValue: %v", err)
	}

	vals, ok := res.([]protocol.InlineValue)
	if !ok {
		t.Fatalf("unexpected result type %T", res)
	}

	got := map[string]bool{}

	for _, v := range vals {
		switch iv := v.(type) {
		case *protocol.InlineValueVariableLookup:
			got[*iv.VariableName] = true
		case *protocol.InlineValueEvaluatableExpression:
			got[*iv.Expression] = true
		}
	}

	for _, want := range []string{"userName", "url.name", "form.role"} {
		if !got[want] {
			t.Errorf("expected %q in %v", want, got)
		}
	}

	for _, forbidden := range []string{"commentedOut", "len", "Hello", "neverReached"} {
		if got[forbidden] {
			t.Errorf("unexpected %q in %v", forbidden, got)
		}
	}
}

func TestInlineValueSingleLineRegions(t *testing.T) {
	const src = "😀<cfscript>total = price;</cfscript><cfscript>tax = 1;</cfscript>"

	view := protocol.Range{End: protocol.Position{Character: 66}}
	want := map[string]uint32{"total": 12, "price": 20, "tax": 47}

	for _, v := range computeInlineValues(src, nil, view, protocol.InlineValueContext{}) {
		iv, ok := v.(*protocol.InlineValueVariableLookup)
		if !ok {
			continue
		}

		name := *iv.VariableName
		if col, found := want[name]; found {
			if iv.Range.Start.Character != col || int(iv.Range.End.Character) != int(col)+len(name) {
				t.Errorf("%s at %v, want start %d", name, iv.Range, col)
			}

			delete(want, name)
		}
	}

	if len(want) != 0 {
		t.Fatalf("missing values %v", want)
	}
}
