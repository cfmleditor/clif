package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// What a function's variable holds is read from the document's parse, which an
// edit inside the function moves and invalidates.
func TestFuncScopeRefsSurviveLineShifts(t *testing.T) {
	srv := newTestServer()
	docURI := uri.URI("file:///scope.cfc")

	before := "component {\n" +
		"\tpublic void function Go() {\n" +
		"\t\tvar svc = new pkg.Foo();\n" +
		"\t\tsvc.Run();\n" +
		"\t}\n" +
		"}\n"

	open := makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, Text: before},
	})

	if _, err := srv.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	if got := srv.refAt(docURI, "svc", 3); got == nil || got.Component != "pkg.Foo" || got.Line != 2 {
		t.Fatalf("svc is %+v, want pkg.Foo from line 2", got)
	}

	// An incremental edit *inside* the function body: that takes didChange's
	// EditInFunc path, which shifts line numbers without reindexing the file.
	// A whole-document replace would reindex and mask this.
	change := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI},
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 2, Character: 0},
					End:   protocol.Position{Line: 2, Character: 0},
				},
				Text: "\t\t// a note\n",
			},
		},
	})

	if _, err := srv.handleDidChange(context.Background(), change); err != nil {
		t.Fatal(err)
	}

	if got := srv.refAt(docURI, "svc", 4); got == nil || got.Component != "pkg.Foo" || got.Line != 3 {
		t.Errorf("after a line above it, svc is %+v, want pkg.Foo from line 3", got)
	}
}

// A variable no longer set to a component holds none.
func TestFuncScopeRefsClearWhenEmptied(t *testing.T) {
	srv := newTestServer()
	docURI := uri.URI("file:///cleared.cfc")

	withRef := "component {\n\tpublic void function Go() {\n\t\tvar svc = new pkg.Foo();\n\t\tsvc.Run();\n\t}\n}\n"

	open := makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, Text: withRef},
	})

	if _, err := srv.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	if srv.refAt(docURI, "svc", 3) == nil {
		t.Fatal("svc is nothing, want pkg.Foo")
	}

	withoutRef := "component {\n\tpublic void function Go() {\n\t\tvar svc = 1;\n\t\tsvc.Run();\n\t}\n}\n"

	change := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI},
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangeWholeDocument{Text: withoutRef},
		},
	})

	if _, err := srv.handleDidChange(context.Background(), change); err != nil {
		t.Fatal(err)
	}

	// refAt's callers hold the document's lock, and taking it runs the reparse
	// the whole-document change deferred.
	defer srv.lockDoc(docURI)()

	if got := srv.refAt(docURI, "svc", 3); got != nil {
		t.Errorf("stale ref survived after its assignment was removed: %+v", got)
	}
}

func TestDotCompletionAndReassignmentInsideFunction(t *testing.T) {
	dir := t.TempDir()
	fooPath := filepath.Join(dir, "Foo.cfc")
	barPath := filepath.Join(dir, "Bar.cfc")

	if err := os.WriteFile(fooPath, []byte("component {\n\tpublic void function fromFoo(required string fooArg) {}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(barPath, []byte("component {\n\tpublic void function fromBar(required string barArg) {}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	docURI := uri.File(filepath.Join(dir, "Consumer.cfc"))

	// Declares variables.mapper as a string first, then assigns a component in
	// init() (CFML Editor #75), plus a function-local var and typed argument.
	src := "component {\n" +
		"\tvariables.mapper = \"\";\n" +
		"\tpublic void function init(Foo argFoo) {\n" +
		"\t\tvariables.mapper = new Bar();\n" +
		"\t\tvar localSvc = new Foo();\n" +
		"\t\tvariables.mapper.\n" +
		"\t\tlocalSvc.\n" +
		"\t\targFoo.\n" +
		"\t\tvariables.mapper.fromBar()\n" +
		"\t}\n" +
		"}\n"

	open := makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, Text: src},
	})
	if _, err := srv.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	hasLabel := func(line, col uint32, want string) bool {
		req := makeCall(t, protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: col},
			Context:      protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindTriggerCharacter, TriggerCharacter: new(".")},
		})

		res, err := srv.handleCompletion(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}

		list, _ := res.(*protocol.CompletionList)

		return list != nil && slices.ContainsFunc(list.Items, func(it protocol.CompletionItem) bool {
			return it.Label == want
		})
	}

	// variables.mapper. at line 5 -> Bar.fromBar
	if !hasLabel(5, 19, "fromBar") {
		t.Error("expected dot completion on reassigned variables.mapper. to include fromBar")
	}

	// localSvc. at line 6 -> Foo.fromFoo (without any prior hover/definition call)
	if !hasLabel(6, 11, "fromFoo") {
		t.Error("expected dot completion on function-local localSvc. to include fromFoo")
	}

	// argFoo. at line 7 -> Foo.fromFoo
	if !hasLabel(7, 9, "fromFoo") {
		t.Error("expected dot completion on typed parameter argFoo. to include fromFoo")
	}

	// Named-argument completion inside variables.mapper.fromBar(|) at line 8
	argReq := makeCall(t, protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: 8, Character: 27},
	})

	argRes, err := srv.handleCompletion(context.Background(), argReq)
	if err != nil {
		t.Fatal(err)
	}

	argList, _ := argRes.(*protocol.CompletionList)
	if argList == nil || !slices.ContainsFunc(argList.Items, func(it protocol.CompletionItem) bool { return it.Label == "barArg=" }) {
		t.Errorf("expected named argument completion barArg= inside variables.mapper.fromBar(), got %+v", argList)
	}

	// Incremental EditInFunc: change `var localSvc = new Foo();` on line 4 to `var localSvc = new Bar();`
	change := makeCall(t, protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: docURI},
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 4, Character: 21},
					End:   protocol.Position{Line: 4, Character: 24},
				},
				Text: "Bar",
			},
		},
	})
	if _, err := srv.handleDidChange(context.Background(), change); err != nil {
		t.Fatal(err)
	}

	// After the incremental edit inside init(), localSvc. at line 6 must offer fromBar, not stale fromFoo.
	if !hasLabel(6, 11, "fromBar") {
		t.Error("expected dot completion on localSvc. after EditInFunc to update to fromBar")
	}
}

// A variable of one function is not another's of the same name, whichever was
// looked at first, nor what a child finds in the component it extends.
func TestAFunctionsVariableStaysInIt(t *testing.T) {
	const page = "component {\n\tfunction one() {\n\t\tvar svc = new Mail();\n\t\tsvc.send( 1 );\n\t}\n" +
		"\tfunction two( name ) {\n\t\tvar svc = getInstance( name );\n\t\tsvc.send( 2 );\n\t}\n" +
		"\tfunction three() {\n\t\tsvc.send( 3 );\n\t}\n}"

	s, doc, at := calledWorkspace(t, [][2]string{
		{"Page.cfc", page},
		{"Mail.cfc", "component { function send( required to ) {} }"},
		{"Other.cfc", "component { function send() {} }"},
		{"Child.cfc", "component extends=\"Page\" { function go() { svc.send( 4 ); } }"},
	})
	waitForOpenCacheBuild(t, s, doc)

	hover := func(params []byte) string {
		out, err := s.handleHover(t.Context(), params)
		if err != nil {
			t.Fatal(err)
		}

		if h, _ := out.(*protocol.Hover); h != nil {
			return hoverText(h)
		}

		return ""
	}

	child := uri.File(filepath.Join(s.WorkspaceFolders[0], "Child.cfc"))
	openDoc(t, s, child, "component extends=\"Page\" { function go() { svc.send( 4 ); } }")

	for range 2 {
		if got := hover(at("sv|c = new")); !strings.Contains(got, "Mail") {
			t.Errorf("svc in one() is %q, want a Mail", got)
		}

		if got := hover(at("svc.se|nd( 1")); !strings.Contains(got, "required any to") {
			t.Errorf("svc.send in one() is %q, want Mail's", got)
		}

		// Where only the text before the name is gone by.
		if def := s.resolveUserFunc("svc", "send", doc, 3); def == nil {
			t.Error("svc.send in one() reaches nothing")
		}

		for _, call := range []string{"svc.se|nd( 2", "svc.se|nd( 3"} {
			if got := hover(at(call)); got != "" {
				t.Errorf("%s: got %q, want nothing", call, got)
			}
		}

		inChild := makeCall(t, "", map[string]any{
			"textDocument": map[string]any{"uri": child},
			"position":     map[string]any{"line": 0, "character": 50},
		})
		if got := hover(inChild); got != "" {
			t.Errorf("in the child: got %q, want nothing", got)
		}
	}
}
