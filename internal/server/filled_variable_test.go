package server

import (
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// A variable is set by more than `=`: a tag names the one it fills, `rc.a = 1`
// makes rc, `param` gives a default. Each is where the variable comes from.
func TestAVariableIsFoundWhereAnythingSetsIt(t *testing.T) {
	forms := map[string][]string{
		"<cfcomponent><cffunction name=\"f\"><cfargument name=\"y\">\n@\n<cfset use( vv )>\n</cffunction></cfcomponent>": {
			`<cfquery name="vv">select 1</cfquery>`,
			`<cfquery name="q" result="vv">select 1</cfquery>`,
			`<cfloop array="#y#" item="vv"></cfloop>`,
			`<cfsavecontent variable="vv">x</cfsavecontent>`,
			`<cfimage action="info" source="a" structname="vv">`,
			`<cfindex action="update" collection="a" status="vv">`,
			`<cflock name="a" timeout="1" result="vv"></cflock>`,
			`<cfset vv.a = 1>`,
			`<cfset [ x, vv ] = y>`,
		},
		"component { function f( y ) {\n@\nuse( vv );\n} }": {
			`query name="vv" { }`,
			`cfhttp( url = "a", result = "vv" );`,
			`loop array=y item="vv" { }`,
			`param name="vv" default=1;`,
			`param vv = 1;`,
			`param numeric vv = 1;`,
			`param numeric vv;`,
			`vv.a = 1;`,
			`vv[ 1 ] = 1;`,
			`vv += 1;`,
			`[ x, vv ] = y;`,
			`[ x, ...vv ] = y;`,
		},
	}

	for page, sets := range forms {
		for _, set := range sets {
			src := strings.Replace(page, "@", set, 1)
			s, doc, at := calledWorkspace(t, [][2]string{{"Page.cfc", src}})
			s.References = true

			def, err := s.handleDefinition(t.Context(), at("use( |vv"))
			if err != nil {
				t.Fatal(err)
			}

			if loc, _ := def.(protocol.Location); loc.Range.Start.Line != 1 ||
				int(loc.Range.Start.Character) != strings.Index(set, "vv") {
				t.Errorf("%s: defined at %v", set, def)
			}

			refs, err := s.handleReferences(t.Context(), makeCall(t, "", map[string]any{
				"textDocument": map[string]any{"uri": doc}, "position": map[string]any{"line": 2, "character": strings.Index(strings.Split(src, "\n")[2], "vv")},
				"context": map[string]any{"includeDeclaration": true},
			}))
			if err != nil {
				t.Fatal(err)
			}

			if locs, _ := refs.([]protocol.Location); len(locs) != 2 {
				t.Errorf("%s: used at %v", set, refs)
			}

			waitForOpenCacheBuild(t, s, doc)

			if !slices.Contains(labelsAt(t, s, string(doc), 2, strings.Index(strings.Split(src, "\n")[2], "vv")+1), "vv") {
				t.Errorf("%s: vv is not offered", set)
			}
		}
	}
}

// A write is where a variable comes from only when nothing declares it, here
// or in the component this one extends.
func TestADeclarationIsPreferredToAWrite(t *testing.T) {
	s, doc, at := calledWorkspace(t, [][2]string{
		{"Page.cfc", "component extends=\"Base\" {\nfunction f() {\nvar own = {};\nown.a = 1;\nuse( own );\ndao.b = 1;\nread( dao );\n}\n}"},
		{"Base.cfc", "component {\nfunction init() { variables.dao = 1; }\n}"},
	})

	for marked, want := range map[string]uint32{"use( |own": 2, "read( |dao": 1} {
		def, err := s.handleDefinition(t.Context(), at(marked))
		if err != nil {
			t.Fatal(err)
		}

		if loc, _ := def.(protocol.Location); loc.Range.Start.Line != want || (loc.URI == doc) != (want == 2) {
			t.Errorf("%s: %v, want line %d", marked, def, want)
		}
	}
}

// `f( ...rows )` is a use of rows, which a rename left as it was.
func TestRenameFollowsASpread(t *testing.T) {
	got, err := renameAtMark(t, [][2]string{{"Page.cfc", "component { function f() { var |rows = []; g( ...rows ); return [ 0, ...rows ]; } }"}})
	if err != nil {
		t.Fatal(err)
	}

	if want := "component { function f() { var bar = []; g( ...bar ); return [ 0, ...bar ]; } }"; got["Page.cfc"] != want {
		t.Errorf("got %s", got["Page.cfc"])
	}
}
