package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// calledWorkspace indexes files, opens the first and answers a request with
// the cursor at the `|` in marked, which that file's text holds without it.
func calledWorkspace(t *testing.T, files [][2]string) (s *Server, doc uri.URI, at func(marked string) []byte) {
	t.Helper()

	dir := t.TempDir()
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f[0]), []byte(f[1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s = newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	doc = cfpath.ToURI(filepath.Join(dir, files[0][0]))
	openDoc(t, s, doc, files[0][1])

	return s, doc, func(marked string) []byte {
		before, after, _ := strings.Cut(marked, "|")

		i := strings.Index(files[0][1], before+after)
		if i < 0 {
			t.Fatalf("%q is not in the document", marked)
		}

		head := files[0][1][:i+len(before)]
		line := strings.Count(head, "\n")

		return makeCall(t, "", map[string]any{
			"textDocument": map[string]any{"uri": doc},
			"position":     map[string]any{"line": line, "character": len(head) - strings.LastIndexByte(head, '\n') - 1},
		})
	}
}

var calledFiles = [][2]string{
	{"Author.cfc", `component {
	Role function getRole( authorArg ) { return new Role(); }
	function len( authorLen ) {}
}`},
	{"Role.cfc", `component {
	function getRole( roleArg ) {}
}`},
	{"util.cfm", `<cfscript>function shout( utilArg ) {}</cfscript>`},
}

// Each feature that points at a call follows it as the unresolved report does.
// A chained call was looked up on its first receiver, and a function of an
// included template, or a call written in a path, was not found at all.
func TestACallIsFollowedAlikeByEveryFeature(t *testing.T) {
	view := `<cfinclude template="util.cfm">
<cfset a = new Author()>
<cfoutput>
<p>Don't stop: #shout( 1 )# #a.getRole( 2 )#</p>
<img src="#a.getRole( 3 )#.png">
<script src="#a.getRole( 4 )#.js"></script>
<script>var x = '#a.getRole( 5 ).getRole( 6 )#';</script>
#a.len( 7 )#
</cfoutput>`

	component := `component {
	function run() {
		var a = new Author();
		a.getRole( 2 );
		a.getRole( 5 ).getRole( 6 );
		a.len( 7 );
	}
}`

	cases := []struct{ call, file, arg string }{
		{"shout( 1", "util.cfm", "utilArg"},
		{"getRole( 2", "Author.cfc", "authorArg"},
		{"getRole( 3", "Author.cfc", "authorArg"},
		{"getRole( 4", "Author.cfc", "authorArg"},
		{"getRole( 5", "Author.cfc", "authorArg"},
		{"getRole( 6", "Role.cfc", "roleArg"},
		{"len( 7", "Author.cfc", "authorLen"},
	}

	for _, doc := range [][2]string{{"page.cfm", view}, {"Page.cfc", component}} {
		s, _, at := calledWorkspace(t, append([][2]string{doc}, calledFiles...))
		s.GlobalFunctionResolution = false

		for _, c := range cases {
			if !strings.Contains(doc[1], c.call) {
				continue
			}

			t.Run(doc[0]+"/"+c.call, func(t *testing.T) {
				def, err := s.handleDefinition(t.Context(), at("|"+c.call))
				if err != nil {
					t.Fatal(err)
				}

				if loc, ok := def.(protocol.Location); !ok || filepath.Base(string(loc.URI)) != c.file {
					t.Errorf("definition: got %v, want %s", def, c.file)
				}

				hover, err := s.handleHover(t.Context(), at("|"+c.call))
				if err != nil {
					t.Fatal(err)
				}

				if got := string(makeCall(t, "", hover)); !strings.Contains(got, c.arg) {
					t.Errorf("hover: got %s, want %s", got, c.arg)
				}

				sig, err := s.handleSignatureHelp(t.Context(), at(c.call+"|"))
				if err != nil {
					t.Fatal(err)
				}

				if got := string(makeCall(t, "", sig)); !strings.Contains(got, c.arg) {
					t.Errorf("signature help: got %s, want %s", got, c.arg)
				}
			})
		}
	}
}

func TestOutgoingCallsFollowAChain(t *testing.T) {
	s, doc, _ := calledWorkspace(t, append([][2]string{{"Page.cfc", `component {
	function run( Author a ) {
		a.getRole().getRole();
	}
}`}}, calledFiles...))

	line := map[string]any{"start": map[string]int{"line": 1, "character": 10}, "end": map[string]int{"line": 1, "character": 13}}

	got, err := s.handleCallHierarchyOutgoingCalls(t.Context(), makeCall(t, "", map[string]any{
		"item": map[string]any{"name": "run", "kind": 6, "uri": doc, "range": line, "selectionRange": line},
	}))
	if err != nil {
		t.Fatal(err)
	}

	calls, _ := got.([]protocol.CallHierarchyOutgoingCall)

	var to []string
	for i := range calls {
		to = append(to, filepath.Base(string(calls[i].To.URI)))
	}

	if strings.Join(to, " ") != "Author.cfc Role.cfc" {
		t.Errorf("got %v, want one call to Author's getRole and one to Role's", to)
	}
}

// Asking about one call after another must not parse the whole file each time.
func TestCallsOutsideFunctionsKeepTheirParse(t *testing.T) {
	s, doc, at := calledWorkspace(t, append([][2]string{{"page.cfm", `<cfset a = new Author()>
<cfset a.getRole( 1 )>
<cfset a.gone( 2 )>
<cfset a.len( 3 )>`}}, calledFiles...))

	var kept *parser.ParseResult

	// The first answers may index the files the calls lead to.
	for i, m := range []string{"|getRole", "|gone", "|len", "|getRole", "|gone", "|len"} {
		if _, err := s.handleHover(t.Context(), at(m)); err != nil {
			t.Fatal(err)
		}

		if i == 2 {
			kept = s.lastCalled.pr
		} else if i > 2 && s.lastCalled.pr != kept {
			t.Fatalf("hover %d parsed the file again", i)
		}
	}

	s.setDocument(doc, "<cfset 1>")

	if s.lastCalled.pr != nil {
		t.Error("the parse outlived the text it was made from")
	}
}
