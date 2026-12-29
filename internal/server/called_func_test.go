package server

import (
	"os"
	"path/filepath"
	"slices"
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
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f[0])), 0o750); err != nil {
			t.Fatal(err)
		}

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

// memberFiles is a page and the components it uses: an Author extends a Being,
// and has a method with a built-in function's name.
func memberFiles(page string) [][2]string {
	return [][2]string{
		{"Page.cfc", "component extends=\"PageBase\" {\n\tfunction run() {\n\t\tvar a = new Author();\n" + page + "\n\t}\n}"},
		{"PageBase.cfc", `component extends="PageRoot" { function init() { variables.stored = new Role(); } Role function made() {} function baseFn( baseArg ) {} private function basePrivate() {} }`},
		{"PageRoot.cfc", `component { function rootFn( rootArg ) {} }`},
		{"Author.cfc", `component extends="Being" { Role function getRole( authorArg ) { return new Role(); } function len( authorLen ) {} private function secret() {} function tagged() access="private" {} }`},
		{"Being.cfc", `component { function breathe( beingArg ) {} function len( beingLen ) {} }`},
		{"Role.cfc", `<cfcomponent><cffunction name="getRole"><cfargument name="roleArg"></cffunction><cffunction name="allows"></cffunction><cffunction name="hidden" access="private"></cffunction></cfcomponent>`},
	}
}

// The rest of a tag's source is not its attributes, and a default's calls are
// not in the function's body.
func TestCompletionInTagsAndDefaults(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`<cfcomponent><cffunction name="f"><cfset var r = new Role()><cfreturn r.|x()></cffunction></cfcomponent>`, "getRole allows"},
		{`<cfcomponent><cffunction name="f"><cfset var r = new Role()><cfif r.|x()></cfif></cffunction></cfcomponent>`, "getRole allows"},
		{`component { Role function make() {} function f( y = make().|x() ) {} }`, "getRole allows"},
	} {
		t.Run(c.src, func(t *testing.T) {
			before, after, _ := strings.Cut(c.src, "|")
			files := append(memberFiles(""), [2]string{"Tagged.cfc", before + after})
			files[0], files[len(files)-1] = files[len(files)-1], files[0]
			s, _, at := calledWorkspace(t, files)

			if got := strings.Join(completedLabels(t, s, at(before[len(before)-4:]+"|"+after[:2])), " "); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A name inside a value nothing types is not the variable of that name.
func TestCompletionDoesNotTakeAMemberForAVariable(t *testing.T) {
	s, _, at := calledWorkspace(t, memberFiles("other.a.x();"))

	if got := completedLabels(t, s, at("other.a.|x")); slices.Contains(got, "breathe") {
		t.Errorf("other.a offered the methods of the variable a: %v", got)
	}
}

func TestCompletionOffersWhatACallCanReach(t *testing.T) {
	author, role := "getRole len breathe", "getRole allows"

	for _, c := range []struct{ page, at, want string }{
		{"a.x();", "a.|x", author},
		{"a.getRole().x();", "getRole().|x", role},
		{"a.getRole( \")\" ).x();", ").|x", role},
		{"a.getRole()\n\t.x();", "\t.|x", role},
		{`y = "#a.x()#";`, "a.|x", author},
		{"this.x();", "this.|x", "run init made baseFn basePrivate rootFn"},
		{"super.x();", "super.|x", "init made baseFn basePrivate rootFn"},
		// Still being written, with code after it.
		{"a.\n\t\tvar b = 2;", "a.|\n", author},
		{"a.getRole().\n\t\tvar b = 2;", "getRole().|\n", role},
		// What the report follows and a variable's own type does not say.
		{"variables.stored.x();", "stored.|x", role},
		{"var c = a.getRole(); c.x();", "c.|x", role},
		{"new Role().x();", "Role().|x", role},
		{"createObject( \"component\", \"Role\" ).x();", ").|x", role},
		{"super.made().x();", "made().|x", role},
		// A comparison before it is not a tag, nor a dot after it an attribute.
		{"if ( 1 <b && c == \"\" ) { a.x(); }", "a.|x", author},
	} {
		t.Run(c.page, func(t *testing.T) {
			s, _, at := calledWorkspace(t, memberFiles(c.page))

			if got := strings.Join(completedLabels(t, s, at(c.at)), " "); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// An inherited function is called by its bare name, and an argument list
// belongs to the function called, not to a built-in of its name.
func TestCompletionOffersInheritedFunctionsAndTheirArguments(t *testing.T) {
	s, _, at := calledWorkspace(t, memberFiles("bas\n\t\ta.len( );\n\t\ta.getRole().getRole( );"))

	for marked, want := range map[string]string{
		"bas|": "baseFn", "len( |": "authorLen=", "().getRole( |": "roleArg=",
	} {
		if !slices.Contains(completedLabels(t, s, at(marked)), want) {
			t.Errorf("%s: %s is not offered", marked, want)
		}
	}
}

// An open component looks for its parent at once. One created after that, and
// opened before the file watcher reports it, was remembered as missing.
func TestAParentCreatedLaterIsFound(t *testing.T) {
	root := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{root}

	child, base := filepath.Join(root, "Child.cfc"), filepath.Join(root, "Base.cfc")

	const childSrc = `component extends="Base" { function f() { this.late(); } }`

	const baseSrc = `component { function late() {} }`

	writeCFC(t, child, childSrc)
	openDoc(t, s, cfpath.ToURI(child), childSrc)

	// What the rebuild after an open asks, done here so that it is certain to
	// have been asked.
	if bases := s.basesOf(cfpath.ToURI(child)); len(bases) != 0 {
		t.Fatalf("Base.cfc is found before it exists: %v", bases)
	}

	writeCFC(t, base, baseSrc)
	openDoc(t, s, cfpath.ToURI(base), baseSrc)

	line, col := cursorPosition(t, childSrc, "this.|late()")
	if got := conformanceLocations(t, definitionAt(t, s, cfpath.ToURI(child), line, col)); len(got) != 1 || got[0].URI != cfpath.ToURI(base) {
		t.Errorf("definition of the parent's method = %+v", got)
	}
}

func completedLabels(t *testing.T, s *Server, raw []byte) []string {
	t.Helper()

	got, err := s.handleCompletion(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}

	list, ok := got.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("completion answered %T", got)
	}

	labels := make([]string, 0, len(list.Items))
	for i := range list.Items {
		labels = append(labels, list.Items[i].Label)
	}

	return labels
}

// A chained call is neither a built-in function nor its first receiver's.
func TestParameterHintsFollowAChain(t *testing.T) {
	s, doc, _ := calledWorkspace(t, memberFiles(`a.getRole( 1 ).getRole( 2 );
a.len( 3 );
a.breathe( 4 );
a.getRole( 5 ).len( 6 );`))

	content, _ := s.getDocument(doc)

	var got []string

	for _, h := range s.parameterInlayHints(doc, content, protocol.Range{End: protocol.Position{Line: 99}}, false) {
		label, _ := h.Label.(protocol.String)
		got = append(got, string(label))
	}

	if want := "authorArg: roleArg: authorLen: beingArg: authorArg:"; strings.Join(got, " ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTypeDefinitionFollowsAChain(t *testing.T) {
	s, _, at := calledWorkspace(t, memberFiles("a.getRole( 1 ).getRole( 2 );"))

	first, err := s.handleTypeDefinition(t.Context(), at("|getRole( 1"))
	if err != nil {
		t.Fatal(err)
	}

	if loc, ok := first.(protocol.Location); !ok || filepath.Base(string(loc.URI)) != "Role.cfc" {
		t.Errorf("the first call: got %v, want Role.cfc", first)
	}

	// Role's getRole returns nothing; Author's, on the same line, a Role.
	if second, err := s.handleTypeDefinition(t.Context(), at("|getRole( 2")); err != nil || second != nil {
		t.Errorf("the second call: got %v, %v", second, err)
	}
}

// The bare names a component inherits are its parent's as they are now: they
// were cached with the component's own at its last open or save.
func TestInheritedBareNamesFollowTheParent(t *testing.T) {
	dir := t.TempDir()
	parent, child := filepath.Join(dir, "Base.cfc"), filepath.Join(dir, "Child.cfc")
	text := "component extends=\"Base\" {\n\tfunction run() {\n\t\t\n\t}\n}\n"

	writeCFC(t, parent, "component {\n\tfunction alpha() {}\n}\n")
	writeCFC(t, child, text)

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.Features.WatchedFiles = true

	childURI := uri.File(child)
	openDoc(t, s, childURI, text)

	names := func() string {
		var got []string

		for _, it := range s.completionFromCache(childURI, 2) {
			if it.Label == "alpha" || it.Label == "gamma" {
				got = append(got, it.Label)
			}
		}

		slices.Sort(got)

		return strings.Join(got, " ")
	}

	if got := names(); got != "alpha" {
		t.Fatalf("opened: %q, want alpha", got)
	}

	writeCFC(t, parent, "component {\n\tfunction alpha() {}\n\tfunction gamma() {}\n}\n")
	s.applyWatchedFileChanges([]protocol.FileEvent{{URI: uri.File(parent), Type: protocol.FileChangeTypeChanged}})

	if got := names(); got != "alpha gamma" {
		t.Errorf("parent changed: %q, want alpha gamma", got)
	}

	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}

	s.applyWatchedFileChanges([]protocol.FileEvent{{URI: uri.File(parent), Type: protocol.FileChangeTypeDeleted}})

	if got := names(); got != "" {
		t.Errorf("parent deleted: %q, want none", got)
	}
}
