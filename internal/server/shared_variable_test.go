package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// A component's init() sets its variables, and the other functions read them.
// Go to definition and find-references answered nothing from any of those.
func TestAVariableSetInAnotherFunctionIsFound(t *testing.T) {
	s := newTestServer()
	s.References = true

	src := `component {
	function init( dao ) { variables.dao = arguments.dao; session.user = 1; var own = 1; }
	function scoped() { return variables.dao; }
	function bare() { return dao; }
	function shared() { return session.user; }
	function other() { return own; }
	function argument( dao ) { return dao; }
	function counts() {
		var n = 1;
		n = n + 1;
	}
	function reads() { return n; }
}`
	docURI := fileuri.To(filepath.Join(t.TempDir(), "Svc.cfc"))
	openDoc(t, s, docURI, src)

	lines := strings.Split(src, "\n")

	for _, tt := range []struct {
		line int
		word string
		def  int // line, or -1 for none
		refs int
	}{
		{1, "dao = ", 1, 3},
		{2, "dao", 1, 3},
		{3, "dao", 1, 3},
		{4, "user", 1, 2},
		{5, "own", -1, 0},
		{6, "dao;", 6, 2},
		{11, "n;", -1, 0},
	} {
		pos := protocol.Position{Line: conv.Uint32(tt.line), Character: conv.Uint32(strings.LastIndex(lines[tt.line], tt.word) + 1)}
		at := protocol.TextDocumentIdentifier{URI: docURI}

		def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at, Position: pos}))
		if err != nil {
			t.Fatal(err)
		}

		got := -1

		if loc, ok := def.(protocol.Location); ok {
			got = int(loc.Range.Start.Line)

			// Where `variables.dao` is, not the argument before it.
			if text := lines[got][:loc.Range.Start.Character]; got == 1 && !strings.HasSuffix(text, ".") {
				t.Errorf("definition of %q on line %d is after %q, want the scope", tt.word, tt.line, text)
			}
		}

		if got != tt.def {
			t.Errorf("definition of %q on line %d is on line %d, want %d", tt.word, tt.line, got, tt.def)
		}

		refs, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{
			TextDocument: at, Position: pos, Context: protocol.ReferenceContext{IncludeDeclaration: true},
		}))
		if err != nil {
			t.Fatal(err)
		}

		if locs, _ := refs.([]protocol.Location); len(locs) != tt.refs {
			t.Errorf("%d references to %q on line %d, want %d", len(locs), tt.word, tt.line, tt.refs)
		}
	}
}

func TestCompletionOffersAStructsKeys(t *testing.T) {
	s, root := valueMemberServer(t)

	for code, want := range map[string]string{
		`s = { a: 1, b: { c: 1 } }; s.d = 1; s.|`:                     "a b d",
		`s = { a: 1 }; s.|; return s;`:                                "a",
		`s = { a: 1, b: { c: 1 } }; s.b.|`:                            "c",
		`s.done = 1; s.do|`:                                           "done",
		`opts.a = 1; foo( opts.|`:                                     "",
		"opts.a = 1;\n\t\tfoo( opts.|":                                "a",
		`opts.a = 1; writeOutput( arguments.opts.b.|`:                 "",
		`x.thing = 1; x.|`:                                            "thing",
		`variables.inst = {}; variables.inst.a = 1; variables.inst.|`: "a",
		`s.a = 1; items.|`:                                            "",
		`s.a = 1; var z = "the s.|";`:                                 "",
		`s.a = 1; var z = "#s.|#";`:                                   "a",
		`f().s.a = 1; s.|`:                                            "",
		`TAG <cfset nm = { a: 1 }><cfset nm.|>`:                       "",
		`TAG <cfset local.o = { a: 1 }><cfset local.o.|>`:             "a",
	} {
		docURI, pos := openAtCursor(t, s, root, code)

		res, err := s.handleCompletion(t.Context(), makeCall(t, "textDocument/completion", protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
			Context: protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindTriggerCharacter, TriggerCharacter: new(".")},
		}))
		if err != nil {
			t.Fatal(err)
		}

		var got []string

		if list, ok := res.(*protocol.CompletionList); ok && list != nil {
			for i := range list.Items {
				if detail, _ := list.Items[i].Detail.Get(); detail == "struct key" {
					got = append(got, list.Items[i].Label)
				}
			}
		}

		if !slices.Equal(got, strings.Fields(want)) {
			t.Errorf("keys at %s are %q, want %q", code, got, want)
		}
	}
}
