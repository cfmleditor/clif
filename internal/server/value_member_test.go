package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// valueMemberServer has a workspace whose only append(), left() and
// keyExists() are a component's own.
func valueMemberServer(t *testing.T) (s *Server, root string) {
	t.Helper()

	root = t.TempDir()
	writeSettingsFixture(t, root, "Svc.cfc", `component {
	function append( required string onlyMine ) {}
	function keyExists( required string onlyMine ) {}
}`)

	s = newTestServer()
	s.WorkspaceFolders = []string{root}
	s.indexWorkspace()

	return s, root
}

// openAtCursor opens code, in a function with an argument of each type, and
// answers where its "|" is.
func openAtCursor(t *testing.T, s *Server, root, code string) (uri.URI, protocol.Position) {
	t.Helper()

	name := "Page.cfc"
	before := `component {
	function f( required array rows, struct opts, string nm, any x, Svc svc, date dt ) {
		var items = [];
		var s = {};
		`
	after := "\n	}\n}"

	if tag, ok := strings.CutPrefix(code, "TAG "); ok {
		name, code = "Tags.cfc", tag
		before = `<cfcomponent><cffunction name="f"><cfargument name="rows" type="array"><cfargument name="nm" type="string">
`
		after = "\n</cffunction></cfcomponent>"
	}

	text, rest, ok := strings.Cut(before+code+after, "|")
	if !ok {
		t.Fatalf("no cursor in %q", code)
	}

	docURI := fileuri.To(filepath.Join(root, name))
	openDoc(t, s, docURI, text+rest)

	line, _ := parser.PositionAt(text+rest, len(text))

	return docURI, protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(len(text) - strings.LastIndexByte(text, '\n') - 1)}
}

// A method of an array, a struct or a string is documented as the built-in it
// is. Hovering `items.append( 1 )` showed the append() of whatever component
// had the only one, and nothing where none did.
func TestHoverOnAValuesMemberFunction(t *testing.T) {
	s, root := valueMemberServer(t)

	for code, want := range map[string]string{
		`items.app|end( 1 );`:             "array function append(required any value, boolean merge)",
		`rows.app|end( 1 );`:              "array function append(required any value, boolean merge)",
		`rows.append( 1 ).le|n();`:        "numeric function len()",
		`s.app|end( {} );`:                "struct function append(required struct Struct2, boolean OverwriteFlag)",
		`opts.key|Exists( "a" );`:         "boolean function keyExists(required string key)",
		`nm.le|ft( 3 );`:                  "string function left(required number count)",
		`nm.trim().le|ft( 3 );`:           "string function left(required number count)",
		`nm.reFindNo|Case( "a" );`:        "function reFindNoCase(required string reg_expression, number start",
		`dt.dateF|ormat( "yyyy" );`:       "string function dateFormat(string mask",
		`TAG <cfset rows.app|end( 1 )>`:   "array function append(required any value, boolean merge)",
		`TAG <cfoutput>#nm.le|ft( 3 )#`:   "string function left(required number count)",
		`svc.app|end( "a" );`:             "append(required string onlyMine)",
		`[ 1, 2 ].ma|p( f );`:             "array function map(",
		`return [ 1, 2 ].le|n();`:         "numeric function len()",
		`"abc".uc|ase();`:                 "string function uCase()",
		`f()[ 1 ].app|end( "a" );`:        "append(required string onlyMine)",
		`x[ 1 ].app|end( "a" );`:          "append(required string onlyMine)",
		`arrayApp|end( items, 1 );`:       "boolean function arrayAppend(required array array, required any value, boolean merge)",
		`s.append = f; s.app|end( "a" );`: "", // the code's own
	} {
		docURI, pos := openAtCursor(t, s, root, code)

		h, err := s.handleHover(t.Context(), makeCall(t, "textDocument/hover", protocol.HoverParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		got := ""

		if hover, ok := h.(*protocol.Hover); ok && hover != nil {
			if content, ok := hover.Contents.(*protocol.MarkupContent); ok {
				got = content.Value
			}
		}

		if want != "" && !strings.Contains(got, want) {
			t.Errorf("hover on %s = %q, want %q", code, got, want)
		}

		if want == "" && strings.Contains(got, "Struct2") {
			t.Errorf("hover on %s = %q, the built-in", code, got)
		}
	}
}

func TestSignatureHelpOnAValuesMemberFunction(t *testing.T) {
	s, root := valueMemberServer(t)

	for code, want := range map[string]string{
		`items.append( |1 );`:       "append(any value, boolean merge)",
		`items.append( |`:           "append(any value, boolean merge)",
		`foo( rows.append( |`:       "append(any value, boolean merge)",
		`[ 1, 2 ].append( |`:        "append(any value, boolean merge)",
		`opts.keyExists( |"a" );`:   "keyExists(string key)",
		`nm.trim().left( |3 );`:     "left(number count)",
		`svc.append( |"a" );`:       "append(required string onlyMine)",
		`TAG <cfset rows.append( |`: "append(any value, boolean merge)",
	} {
		docURI, pos := openAtCursor(t, s, root, code)

		h, err := s.handleSignatureHelp(t.Context(), makeCall(t, "textDocument/signatureHelp", protocol.SignatureHelpParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		help, ok := h.(*protocol.SignatureHelp)
		if !ok || help == nil {
			t.Errorf("no signature help in %s, want %q", code, want)

			continue
		}

		if got := help.Signatures[0].Label; got != want {
			t.Errorf("signature help in %s = %q, want %q", code, got, want)
		}
	}
}

// An array's append is declared nowhere: go to definition went to a
// component's.
func TestDefinitionOfAValuesMemberFunction(t *testing.T) {
	s, root := valueMemberServer(t)

	for code, found := range map[string]bool{
		`items.app|end( 1 );`:    false,
		`opts.key|Exists( "a" )`: false,
		`svc.app|end( "a" );`:    true,
	} {
		docURI, pos := openAtCursor(t, s, root, code)

		got, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		if (got != nil) != found {
			t.Errorf("definition of %s = %v, want one: %v", code, got, found)
		}
	}
}

// After a dot, the members of what is before it: every type's were listed for
// an array, and after one inside `#…#` every built-in function.
func TestCompletionAfterAValueListsItsOwnMembers(t *testing.T) {
	s, root := valueMemberServer(t)

	for code, want := range map[string]struct{ has, lacks string }{
		`items.|`:                        {"append", "uCase"},
		`rows.|;`:                        {"append", "keyExists"},
		`foo( nm.|`:                      {"uCase", "append"},
		`nm.trim().|`:                    {"uCase", "append"},
		`opts.|`:                         {"keyExists", "uCase"},
		`dt.|`:                           {"dateFormat", "uCase"},
		`rows.filter( f ).|`:             {"append", "uCase"},
		`x.|`:                            {"uCase", "arrayAppend"},
		`var z = "#nm.|#";`:              {"uCase", "arrayAppend"},
		`var z = "#x.|#";`:               {"uCase", "arrayAppend"},
		`svc.|`:                          {"append", "uCase"},
		`TAG <cfset rows.|>`:             {"append", "uCase"},
		`TAG <cfoutput>#rows.|#`:         {"append", "uCase"},
		`TAG <cfset x = "the nm.|">`:     {"", "uCase"},
		`var z = "the nm.|";`:            {"", "uCase"},
		`rows.each( function(){} );nm.|`: {"uCase", "append"},
	} {
		docURI, pos := openAtCursor(t, s, root, code)

		res, err := s.handleCompletion(t.Context(), makeCall(t, "textDocument/completion", protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
			Context: protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindTriggerCharacter, TriggerCharacter: new(".")},
		}))
		if err != nil {
			t.Fatal(err)
		}

		seen := map[string]int{}

		if list, ok := res.(*protocol.CompletionList); ok && list != nil {
			for i := range list.Items {
				seen[list.Items[i].Label]++
			}
		}

		if want.has != "" && seen[want.has] != 1 && code != `x.|` && code != `var z = "#x.|#";` {
			t.Errorf("completion at %s has %s %d times, want once", code, want.has, seen[want.has])
		}

		if want.has != "" && seen[want.has] == 0 {
			t.Errorf("completion at %s lacks %s", code, want.has)
		}

		if seen[want.lacks] > 0 {
			t.Errorf("completion at %s has %s", code, want.lacks)
		}
	}
}

// Each type's list holds a method once, and only methods: arrayNew() is no
// `rows.new()`.
func TestValueMemberItemsAreListedOnce(t *testing.T) {
	s := newTestServer()

	for _, typ := range []string{"array", "struct", "string", "query", "date", "numeric", "boolean", "image", "xml"} {
		seen := map[string]bool{}

		for _, item := range s.valueMemberItems("$builtin.native." + typ) {
			if seen[item.Label] || item.Label == "new" {
				t.Errorf("%s lists %s, a second time: %v", typ, item.Label, seen[item.Label])
			}

			seen[item.Label] = true
		}

		if len(seen) == 0 {
			t.Errorf("%s has no members", typ)
		}
	}
}
