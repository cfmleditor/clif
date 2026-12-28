package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// argumentAnswers is where go to definition leads from the | in src, the text
// of Kid.cfc, and the uses listed there.
func argumentAnswers(t *testing.T, files map[string]string, src string) (definition, references string) {
	t.Helper()

	root := t.TempDir()
	for name, text := range files {
		writeSettingsFixture(t, root, name, text)
	}

	writeSettingsFixture(t, root, "Kid.cfc", strings.Replace(src, "|", "", 1))

	s := newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{root}
	s.indexWorkspace()

	at := openCursorDoc(t, s, fileuri.To(filepath.Join(root, "Kid.cfc")), src)

	def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at.TextDocument, Position: at.Position}))
	if err != nil {
		t.Fatal(err)
	}

	if loc, ok := def.(protocol.Location); ok {
		definition = inheritedLocation(loc)
	}

	res, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{
		TextDocument: at.TextDocument, Position: at.Position, Context: protocol.ReferenceContext{IncludeDeclaration: true},
	}))
	if err != nil {
		t.Fatal(err)
	}

	var refs []string

	locs, _ := res.([]protocol.Location)
	for _, l := range locs {
		refs = append(refs, inheritedLocation(l))
	}

	slices.Sort(refs)

	return definition, strings.Join(refs, " ")
}

func TestAnArgumentIsFollowedToTheCallsThatNameIt(t *testing.T) {
	files := map[string]string{
		"Other.cfc":  "component { function go() {\nvar k = new Kid( id=3 );\nk.save( title=\"b\", n=3 );\nk.save( \"b\", extra=1 );\nother( title=1 );\n} }",
		"Page.cfm":   "<cfoutput>#new Kid( 1 ).save( title: 2 )#</cfoutput>",
		"Titled.cfc": "component { function title() {} function save( title ) {} }",
	}

	script := func(body string) string {
		return "component {\nfunction init( id ) { variables.id = id; }\nfunction save( required string title, n ) {\n" + body + "\n}\n}"
	}

	tag := func(body string) string {
		return "<cfcomponent>\n<cffunction name=\"save\">\n<cfargument name=\"title\">\n" + body + "\n</cffunction>\n</cfcomponent>"
	}

	const others = "Other.cfc:3:8 Page.cfm:1:30"

	for name, c := range map[string]struct{ src, def, refs string }{
		"a use":                    {script("x = ti|tle;"), "Kid.cfc:3:31", "Kid.cfc:3:31 Kid.cfc:4:4 " + others},
		"a call's argument":        {script("save( ti|tle=1 );"), "Kid.cfc:3:31", "Kid.cfc:3:31 Kid.cfc:4:6 " + others},
		"after a colon":            {script("save( ti|tle: 1 );"), "Kid.cfc:3:31", "Kid.cfc:3:31 Kid.cfc:4:6 " + others},
		"a variable of its name":   {script("save( title=ti|tle );"), "Kid.cfc:3:31", "Kid.cfc:3:31 Kid.cfc:4:12 Kid.cfc:4:6 " + others},
		"a tag's argument":         {tag("<cfset save( ti|tle=1 )>"), "Kid.cfc:3:18", "Kid.cfc:3:18 Kid.cfc:4:13 " + others},
		"a constructor's argument": {strings.Replace(script(""), "( id )", "( i|d )", 1), "Kid.cfc:2:15", "Kid.cfc:2:15 Kid.cfc:2:37 Other.cfc:2:17"},
		"no argument of it":        {script("save( to|tal=1 );"), "", ""},
		"an unknown function's":    {script("nope( ti|tle=1 );"), "", ""},
		"a built-in function's":    {script("structKeyExists( ti|tle=1 );"), "", ""},
		"a closure's argument":     {script("x = function( ti|tle ) { return title; };"), "Kid.cfc:4:14", "Kid.cfc:4:14 Kid.cfc:4:31"},
		"a local":                  {script("var ex|tra = 1;"), "Kid.cfc:4:4", "Kid.cfc:4:4"},
	} {
		t.Run(name, func(t *testing.T) {
			def, refs := argumentAnswers(t, files, c.src)
			if def != c.def || refs != c.refs {
				t.Errorf("definition %q, want %q\nreferences %q\n      want %q", def, c.def, refs, c.refs)
			}
		})
	}
}

// The ways to pass an argument by its name other than in the call's own list.
func TestAnArgumentPassedThroughATagOrAStruct(t *testing.T) {
	for name, c := range map[string]struct{ file, src, want string }{
		"a tag's attribute":       {"A.cfm", "<cfinvoke component=\"Kid\" method=\"save\" title=\"1\" returnvariable=\"x\">", "A.cfm:1:40"},
		"a tag inside it":         {"A.cfm", "<cfset k = new Kid()>\n<cfinvoke component=\"#k#\" method=\"save\">\n<cfinvokeargument name=\"title\" value=\"1\">\n</cfinvoke>", "A.cfm:3:24"},
		"invoke()":                {"A.cfc", "component { function f() {\nvar k = new Kid();\ninvoke( k, \"save\", { title: 1 } );\n} }", "A.cfc:3:21"},
		"a literal":               {"A.cfc", "component { function f() {\nnew Kid().save( argumentCollection={ title: 1 } );\n} }", "A.cfc:2:37"},
		"a local struct":          {"A.cfc", "component { function f() {\nvar a = { title: 1 };\na.title = 2; a[ \"title\" ] = 3;\nif ( a.title == 2 ) {}\nnew Kid().save( argumentCollection=a );\na.title = 4;\n} }", "A.cfc:2:10 A.cfc:3:17 A.cfc:3:2"},
		"one with its scope":      {"A.cfc", "component { function f() {\nlocal.a = {};\nlocal.a.title = 2;\nnew Kid().save( argumentCollection=local.a );\n} }", "A.cfc:3:8"},
		"one in tags":             {"A.cfm", "<cfset a = {}>\n<cfset a.title = 1>\n<cfset new Kid().save( argumentCollection=a )>", "A.cfm:2:9"},
		"another function's":      {"A.cfc", "component { function g() {\nvar a = { title: 1 };\n}\nfunction f( a ) {\nnew Kid().save( argumentCollection=a );\n} }", ""},
		"a struct in another":     {"A.cfc", "component { function f() {\nvar a = { title: 1 };\nnew Kid().save( argumentCollection=b.a );\n} }", ""},
		"the caller's arguments":  {"A.cfc", "component {\nfunction f( title ) {\narguments.title = 2; x = arguments.title; title = 4;\nnew Kid().save( argumentCollection=arguments );\narguments.title = 3;\n} }", "A.cfc:2:12 A.cfc:3:10 A.cfc:3:42"},
		"one it does not declare": {"A.cfc", "component {\nfunction f() {\narguments.title = 2;\nnew Kid().save( argumentCollection=arguments );\n} }", "A.cfc:3:10"},
		"a tag function's":        {"A.cfc", "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"title\">\n<cfreturn new Kid().save( argumentCollection=arguments )>\n</cffunction>\n</cfcomponent>", "A.cfc:3:18"},
		"outside any function":    {"A.cfm", "<cfset arguments.title = 1>\n<cfset new Kid().save( argumentCollection=arguments )>", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, refs := argumentAnswers(t, map[string]string{c.file: c.src}, "component {\nfunction save( ti|tle ) {}\n}")
			if want := strings.TrimSpace(c.want + " Kid.cfc:2:15"); refs != want {
				t.Errorf("references %q, want %q", refs, want)
			}
		})
	}
}

// A generated setter declares its argument nowhere: the property does.
func TestAGeneratedSettersArgument(t *testing.T) {
	def, refs := argumentAnswers(t, nil, "component accessors=true {\nproperty name=\"dao\";\nfunction save( dao ) { setDao( d|ao=1 ); }\n}")
	if def != "Kid.cfc:2:0" || refs != "" {
		t.Errorf("definition %q, references %q", def, refs)
	}
}

func TestUsesInAFolderASearchLeavesOut(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "vendor", "lib")

	writeSettingsFixture(t, root, "vendor/lib/Kid.cfc", "component { function save() {} function f() { save(); } }")
	writeSettingsFixture(t, root, "vendor/lib/sub/Page.cfm", "<cfset x = new vendor.lib.Kid().save()>")
	writeSettingsFixture(t, root, "vendor/other/Kid.cfc", "component { function save() {} function f() { save(); } }")

	s := newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{root}
	s.indexWorkspace()

	at := openCursorDoc(t, s, fileuri.To(filepath.Join(lib, "Kid.cfc")), "component { function sa|ve() {} function f() { save(); } }")

	res, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{TextDocument: at.TextDocument, Position: at.Position}))
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	locs, _ := res.([]protocol.Location)
	for _, l := range locs {
		got = append(got, inheritedLocation(l))
	}

	slices.Sort(got)

	if want := []string{"Kid.cfc:1:46", "Page.cfm:1:32"}; !slices.Equal(got, want) {
		t.Errorf("uses = %v, want %v", got, want)
	}

	for file, want := range map[string][]string{
		filepath.Join(root, "a", "Kid.cfc"):                       nil,
		filepath.Join(root, "vendor", "Kid.cfc"):                  {filepath.Join(root, "vendor")},
		filepath.Join(lib, "Kid.cfc"):                             {lib},
		filepath.Join(lib, "a", "node_modules", "b", "Kid.cfc"):   {lib, filepath.Join(lib, "a", "node_modules", "b")},
		filepath.Join(filepath.Dir(root), "elsewhere", "Kid.cfc"): {filepath.Join(filepath.Dir(root), "elsewhere", "Kid.cfc")},
	} {
		if got := leftOutFolders([]string{root}, file); !slices.Equal(got, want) {
			t.Errorf("leftOutFolders(%s) = %v, want %v", file, got, want)
		}
	}
}
