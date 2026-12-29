package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// completionLabelsAt opens src without its `|` in a new server, as an editor
// opens a file, and lists what is offered where it stood.
func completionLabelsAt(t *testing.T, docURI uri.URI, src string) []string {
	t.Helper()

	before, after, ok := strings.Cut(src, "|")
	if !ok {
		t.Fatal("no cursor in the source")
	}

	srv := newTestServer()

	_, err := srv.handleDidOpen(context.Background(), makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, LanguageID: "cfml", Version: 1, Text: before + after},
	}))
	if err != nil {
		t.Fatal(err)
	}

	srv.rebuildFileCompletionCache(docURI) // which opening does in the background

	result, err := srv.handleCompletion(context.Background(), makeCall(t, protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position: protocol.Position{
			Line:      uint32(strings.Count(before, "\n")),
			Character: uint32(len(before) - strings.LastIndexByte(before, '\n') - 1),
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	list := completionListFromResult(t, result)
	labels := make([]string, len(list.Items))

	for i := range list.Items {
		labels[i] = list.Items[i].Label
	}

	return labels
}

// A function's own names were offered only once it had been edited, and a
// script function's arguments not at all.
func TestCompletionOffersAFunctionsNamesOnOpen(t *testing.T) {
	for name, tc := range map[string]struct {
		src        string
		want, none []string
	}{
		"script": {
			"component {\n\tfunction a( required string custName ) {\n\t\tvar total = 1;\n\t\t|\n\t}\n\tfunction b( other ) {\n\t\tvar mine = 1;\n\t}\n}",
			[]string{"custName", "total"},
			[]string{"other", "mine"},
		},
		"closure": {
			"component {\n\tfunction run() {\n\t\tit( \"x\", function( spec ) {\n\t\t\tvar total = 1;\n\t\t\t|\n\t\t} );\n\t}\n}",
			[]string{"spec", "total"},
			nil,
		},
		"tag": {
			"<cfcomponent>\n<cffunction name=\"a\">\n<cfargument name=\"custName\">\n<cfset var total = 1>\n<cfset x = |>\n</cffunction>\n</cfcomponent>",
			[]string{"custName", "total"},
			nil,
		},
		"local scope": {
			"component {\n\tfunction a( custName ) {\n\t\tvar total = 1;\n\t\tlocal.|\n\t}\n}",
			[]string{"total"},
			[]string{"custName", "len"},
		},
		"local scope in tags": {
			"<cfcomponent>\n<cffunction name=\"a\">\n<cfargument name=\"custName\">\n<cfset var total = 1>\n<cfset x = local.|>\n</cffunction>\n</cfcomponent>",
			[]string{"total"},
			[]string{"custName"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := completionLabelsAt(t, "file:///ws/Open.cfc", tc.src)

			for _, w := range tc.want {
				if n := len(slices.DeleteFunc(slices.Clone(got), func(l string) bool { return l != w })); n != 1 {
					t.Errorf("%s offered %d times, want once", w, n)
				}
			}

			for _, w := range tc.none {
				if slices.Contains(got, w) {
					t.Errorf("%s offered, which is not in reach", w)
				}
			}
		})
	}
}

// Text that reads as a call where no code is made completion panic, so it was
// answered with an error. It is no code, so nothing is offered in it.
func TestCompletionInATextThatLooksLikeACall(t *testing.T) {
	for name, src := range map[string]string{
		"comment":    "component {\n\tfunction a() {\n\t\t// see foo( b|\n\t}\n}",
		"javascript": "<script>foo( ba| )</script>",
	} {
		t.Run(name, func(t *testing.T) {
			if got := completionLabelsAt(t, "file:///ws/Text.cfm", src); len(got) != 0 {
				t.Errorf("%d items offered", len(got))
			}
		})
	}
}

// Every declaration of a name is listed nearest first, as a qualified one's
// are, not in the order the workspace scan happened to finish in.
func TestDefinitionsOfABareNameAreOrdered(t *testing.T) {
	srv := newTestServer()
	srv.GlobalFunctionResolution = true

	for _, f := range []string{"far/x/C.cfc", "app/B.cfc", "far/D.cfc", "app/A.cfc"} {
		docURI := uri.URI("file:///ws/" + f)
		srv.reindexFromParseResult(docURI, srv.parseContent(docURI, "component { function shared() {} }"))
	}

	locations, ok := srv.unqualifiedDefinition("shared", "file:///ws/app/Page.cfm", true).([]protocol.Location)
	if !ok || len(locations) != 4 {
		t.Fatalf("locations = %v", locations)
	}

	for i, want := range []string{"app/A.cfc", "app/B.cfc", "far/D.cfc", "far/x/C.cfc"} {
		if !strings.HasSuffix(string(locations[i].URI), want) {
			t.Errorf("location %d is %s, want %s", i, locations[i].URI, want)
		}
	}
}

// The functions below a line added inside another are where they are now.
func TestCompletionFollowsALineAddedInAnotherFunction(t *testing.T) {
	srv := newTestServer()
	docURI := uri.URI("file:///ws/Moved.cfc")
	src := "component {\n\tfunction a() {\n\t\tvar one = 1;\n\t}\n\tfunction b( custName ) {\n\t\tvar two = 2;\n\t}\n}\n"

	srv.setDocument(docURI, src)
	srv.reparseDocument(docURI, src)

	at := protocol.Position{Line: 2}

	_, err := srv.handleDidChange(context.Background(), makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI}},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{Range: protocol.Range{Start: at, End: at}, Text: "\n\n\n"},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	defer srv.lockDoc(docURI)()

	// The first function's last line but one, and the second's first.
	for line, want := range map[int]string{5: "one", 7: "custName two"} {
		var got []string
		for _, it := range srv.funcNameItems(docURI, line) {
			got = append(got, it.Label)
		}

		if strings.Join(got, " ") != want {
			t.Errorf("line %d offers %v, want %s", line, got, want)
		}
	}
}
