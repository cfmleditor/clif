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
