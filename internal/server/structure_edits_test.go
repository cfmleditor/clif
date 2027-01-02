package server

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// TestABranchWithoutABlockEndsItsFold: `else x();` was folded on to the next
// block of its depth, here in the function after it.
func TestABranchWithoutABlockEndsItsFold(t *testing.T) {
	for _, branch := range []string{"else y();", "else if (z) y();", "else y()", "else return;"} {
		assertFolds(t, `component {
	function a() {
		if (x) {
			b();
		}
		`+branch+`
	}
	function c() {
		if (x) {
			b();
		}
	}
}
`, []string{"0-11", "1-5", "2-3", "7-10", "8-9"})
	}
}

// TestFoldsNest: a comment that ends on the line a tag begins on no longer
// overlaps it, which made VS Code drop the tag's fold.
func TestFoldsNest(t *testing.T) {
	assertFolds(t, `<!--- a
b
---><cfcomponent>
	<cfset x = 1>
</cfcomponent>
`, []string{"0-1 comment", "2-3"})
}

// TestTheOutlineHoldsWhatIsInTheComponent: a template's functions are not put
// under an argument called component, nor those of a second component under
// the first.
func TestTheOutlineHoldsWhatIsInTheComponent(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"argument", "<cfscript>\nfunction a( required component, struct b = {} ) {\n}\nfunction c( struct a = {}, string component, d ) {\n}\n</cfscript>", "a c"},
		{"return type", "<cfscript>\npublic component function a() {\n}\n</cfscript>", "a"},
		{"value", "<cfscript>\nx = new component {\n};\nfunction a() {\n}\n</cfscript>", "a"},
		{"two", "component {\n\tfunction a() {}\n}\ncomponent name=\"sub\" {\n\tfunction b() {}\n}", "x (a) b"},
	} {
		docURI := uri.File("/x.cfc")

		var got []string

		for _, s := range buildDocumentSymbolsWithFrameworks(docURI, parser.Parse(docURI, c.src), nil) {
			got = append(got, s.Name)
			for i := range s.Children {
				got = append(got, "("+s.Children[i].Name+")")
			}
		}

		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: outline %q, want %q", c.name, got, c.want)
		}
	}
}

// TestLinkedEditingLeavesTagsItCannotPair: a <div> opened in one branch and
// closed after it went with the </div> of the one around it.
func TestLinkedEditingLeavesTagsItCannotPair(t *testing.T) {
	for _, c := range []struct {
		src  string // | is the cursor
		want bool
	}{
		{`<|div id="out"><cfif a><div class="a"><cfelse><div></cfif>x</div></div>`, false},
		{`<|div id="out"><cfif a></div><cfelse></div></cfif>`, false},
		{`<div id="out"><cfif a><div class="a"></cfif>x</div></|div>`, false},
		{`<|div id="out"><cfif a><div class="a"></div></cfif>x</div>`, true},
		{`<div><|cfif a><div class="a"><cfelse><div></cfif>x</div></div>`, true},
		{`<div><cfif a><div></cfif></div></div><|div>x</div>`, true},
		{`<|div><cfinvoke component="x" method="y"></div>`, true},
	} {
		at := strings.IndexByte(c.src, '|')
		if _, _, got := findLinkedTagPair(parser.ClassifyRegions(strings.Replace(c.src, "|", "", 1)), at); got != c.want {
			t.Errorf("%s: paired %v, want %v", c.src, got, c.want)
		}
	}
}

// TestAddVarNeedsTheVariableItself: the fix goes before the variable the
// finding names, not before whatever stands first on its line.
func TestAddVarNeedsTheVariableItself(t *testing.T) {
	s := newTestServer()
	docURI := uri.File("/x.cfc")

	for line, want := range map[string]int{"\tfoo = 1;": 3, "\tFOO = 1;": 3, "\ta = 1; foo = 2;": 0, "\tname = \"foo\",": 0, "\tfoobar = 1;": 0} {
		d := protocol.Diagnostic{Code: protocol.String("MISSING_VAR"), Message: protocol.String("Variable foo is not declared with a var statement.")}
		if got := s.fixMissingVar(docURI, &lineLookup{content: line}, &d); len(got) != want {
			t.Errorf("%q: %d fixes, want %d", line, len(got), want)
		}
	}
}

// TestSuppressingKeepsLineEndings: the comment's line ends as the file's do.
func TestSuppressingKeepsLineEndings(t *testing.T) {
	s := newTestServer()
	docURI := uri.File("/x.cfm")

	for _, src := range []string{"<p>\r\n<cfabort>\r\n", "<p>\r\n<cfabort>", "<p>\n<cfabort>"} {
		s.setDocument(docURI, src)

		d := protocol.Diagnostic{
			Code: protocol.String("AVOID_USING_CFABORT_TAG"), Source: protocol.NewOptional("lint"),
			Range: protocol.Range{Start: protocol.Position{Line: 1}, End: protocol.Position{Line: 1}},
		}

		fixes := s.quickFixActions(docURI, src, []protocol.Diagnostic{d})
		if len(fixes) != 1 {
			t.Fatalf("%q: %d fixes, want 1", src, len(fixes))
		}

		after := applyTextEdits(t, src, fixes[0].Edit.Changes[docURI])
		if crlf := strings.Contains(src, "\r"); strings.Contains(after, "\r") != crlf || crlf && strings.Count(after, "\n") != strings.Count(after, "\r\n") {
			t.Errorf("%q became %q", src, after)
		}
	}
}

// A framework reads what configure() assigns from the variables scope, which
// the preferred fix must not take it out of; nor what beforeAll() sets for the
// specs, or any function that only writes the variable.
func TestMissingVarReadElsewhereStaysInVariables(t *testing.T) {
	s := newTestServer()
	docURI := uri.File("/Config.cfc")
	openDoc(t, s, docURI, "component {\n\tfunction configure() {\n\t\tcoldbox = {};\n\t}\n\tfunction other() {\n\t\tcoldbox = {};\n\t\treturn coldbox;\n\t}\n"+
		"\tfunction beforeAll() {\n\t\tcoldbox = {};\n\t}\n\tfunction each( list ) {\n\t\tfor ( coldbox in list ) {}\n\t}\n}")

	for line, want := range map[uint32]string{2: "variables.", 5: "var ", 9: "variables.", 12: "var "} {
		d := protocol.Diagnostic{
			Code: protocol.String("MISSING_VAR"), Message: protocol.String("Variable coldbox is not declared with a var statement."),
			Range: protocol.Range{Start: protocol.Position{Line: line, Character: 2}, End: protocol.Position{Line: line, Character: 2}},
		}

		text, _ := s.getDocument(docURI)
		preferred := 0

		for _, a := range s.quickFixActions(docURI, text, []protocol.Diagnostic{d}) {
			if a.IsPreferred == nil || !*a.IsPreferred {
				continue
			}

			preferred++

			if got := a.Edit.Changes[docURI][0].NewText; got != want {
				t.Errorf("line %d: the preferred fix writes %q, want %q", line, got, want)
			}
		}

		if preferred != 1 {
			t.Errorf("line %d: %d preferred fixes, want 1", line, preferred)
		}
	}
}

// A variable set in one callback, or function, and read in another that does
// not set it, has to stay in the component's scope for it to be read there.
func TestMissingVarReadByAnotherCallbackStaysInVariables(t *testing.T) {
	s := newTestServer()
	docURI := uri.File("/Spec.cfc")
	openDoc(t, s, docURI, "component {\n\tfunction run() {\n\t\tbeforeEach( () => {\n\t\t\tsut = 1;\n\t\t\tsut.init();\n\t\t} );\n"+
		"\t\tit( \"a\", () => {\n\t\t\tres = sut.go();\n\t\t\texpect( res );\n\t\t} );\n\t}\n}")

	text, _ := s.getDocument(docURI)

	for line, want := range map[uint32]string{3: "variables.", 7: "var "} {
		name := map[uint32]string{3: "sut", 7: "res"}[line]
		at := protocol.Position{Line: line, Character: 3}
		acts := s.quickFixActions(docURI, text, []protocol.Diagnostic{{
			Code: protocol.String("MISSING_VAR"), Message: protocol.String("Variable " + name + " is not declared with a var statement."),
			Range: protocol.Range{Start: at, End: at},
		}})

		if len(acts) != 3 || acts[0].IsPreferred == nil || acts[0].Edit.Changes[docURI][0].NewText != want {
			t.Errorf("%s: fixes %+v, want %q first", name, acts, want)
		}
	}
}
