package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/parser"
)

// usesAt is the "line:column" of every use "find references" gives for the
// variable at the `|` in src, and src without the mark.
func usesAt(t *testing.T, src string) ([]string, string) {
	t.Helper()

	at := strings.IndexByte(src, '|')
	if at < 0 {
		t.Fatal("no cursor in the source")
	}

	content := src[:at] + src[at+1:]
	srv := newTestServer()
	srv.Features.VariableDefinitions = true

	const docURI = "file:///Uses.cfc"

	srv.setDocument(docURI, content)
	srv.reparseDocument(docURI, content)

	line := strings.Count(content[:at], "\n")
	char := at - (strings.LastIndexByte(content[:at], '\n') + 1)

	locs, ok := srv.variableReferences(parser.WordAtPosition(content, line, char), content, docURI, line, char, true)
	if !ok {
		return nil, content
	}

	var got []string
	for _, l := range locs {
		got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
	}

	return got, content
}

// marked takes the `^` before each use expected out of src and returns their
// positions. The cursor's `|` stays, and does not count as a column.
func marked(src string) (want []string, clean string) {
	var b strings.Builder

	line, col := 0, 0

	for _, c := range src {
		switch c {
		case '^':
			want = append(want, fmt.Sprintf("%d:%d", line, col))

			continue
		case '|':
		case '\n':
			line, col = line+1, 0
		default:
			col++
		}

		b.WriteRune(c)
	}

	return want, b.String()
}

func TestReferencesToAVariableFindEveryUse(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{
		"a key of it is set by its var":              "component {\nfunction f() {\nvar ^|out.body = 1;\nreturn ^out;\n}\n}",
		"a callback's own parameter":                 "component {\nfunction f( item ) {\nitems.each( function( ^|item ) {\nsave( ^item );\n} );\nreturn item;\n}\n}",
		"the outer parameter of the same name":       "component {\nfunction f( ^item ) {\nitems.each( function( item ) {\nsave( item );\n} );\nreturn ^|item;\n}\n}",
		"a callback's own variable":                  "component {\nfunction f() {\nitems.each( function( row ) {\nvar ^|n = 1;\nsave( ^n );\n} );\n}\n}",
		"another callback's variable":                "component {\nfunction f() {\nvar ^|n = 0;\nitems.each( function( row ) {\nvar n = 1;\nsave( n );\n} );\nreturn ^n;\n}\n}",
		"a variable inside two callbacks":            "component {\nfunction f() {\nvar ^|n = 0;\nitems.each( function( row ) {\nrows.each( function( r ) { var n = 1; } );\nsave( ^n );\n} );\n}\n}",
		"an arrow function without braces":           "component {\nfunction f( id ) {\nvar a = rows.map( ( ^|id ) => ^id.x );\nreturn id;\n}\n}",
		"a variable that holds a function":           "component {\nfunction f() {\nvar ^|log = function( m ) { return m; };\n^log( 1 );\nreturn ^log;\n}\n}",
		"a call of a variable that holds a function": "component {\nfunction f() {\nvar ^log = ( m ) => m;\n^|log( 1 );\n}\n}",
		"a call through local":                       "component {\nfunction f() {\nlocal.^log = ( m ) => m;\nlocal.^|log( 1 );\n}\n}",
		"an argument with a local of its name":       "component {\nfunction f( ^|to ) {\nlocal.to = arguments.^to;\n}\n}",
		"the query of a loop":                        "<cfcomponent>\n<cffunction name=\"f\">\n<cfset var ^|rs = 1>\n<cfloop query=\"^rs\">#rs.id#</cfloop>\n<cfoutput query=\"local.^rs\">x</cfoutput>\n</cffunction>\n</cfcomponent>",
		"the key a tag sets":                         "<cfcomponent>\n<cffunction name=\"f\">\n<cfset var ^|out = {}>\n<cfsavecontent variable=\"^out.body\">x</cfsavecontent>\n<cfwddx action=\"cfml2wddx\" input=\"#x#\" output=\"^out\">\n</cffunction>\n</cfcomponent>",
		"a tag inside a tag":                         "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"^|open\">\n<cfoutput><li <cfif arguments.^open>class=\"#^open#\"</cfif>></cfoutput>\n</cffunction>\n</cfcomponent>",
		"after a less-than sign":                     "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"^|day\">\n<cfquery name=\"q\">select 1 where a < <cfqueryparam value=\"#^day#\"> and b <= #^day#</cfquery>\n<cfreturn ^day>\n</cffunction>\n</cfcomponent>",
		"markup in an expression":                    "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"^|body\">\n<cfoutput>#replace( ^body, \"<br>\", \"\" )# <![CDATA[#^body#]]> </#^body#></cfoutput>\n</cffunction>\n</cfcomponent>",
		"a name that is only text":                   "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"^|event\">\n<cfinvoke component=\"a\" method=\"b\"><cfinvokeargument name=\"event\" value=\"#^event#\"></cfinvoke>\n</cffunction>\n</cfcomponent>",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want, src := marked(src)

			got, content := usesAt(t, src)
			if !slices.Equal(got, want) {
				t.Errorf("uses at %v, want %v in:\n%s", got, want, content)
			}
		})
	}
}

// A call of a function is the function's, whatever variables there are.
func TestReferencesLeaveACallToTheFunction(t *testing.T) {
	t.Parallel()

	for _, src := range []string{
		"component {\nfunction f() {\nvar save = 1;\n|save( save );\n}\n}",
		"component {\nfunction f() {\nvar log = 1;\nsvc.|log( 1 );\n}\n}",
	} {
		if got, content := usesAt(t, src); got != nil {
			t.Errorf("uses at %v, want none in:\n%s", got, content)
		}
	}
}

// Markup that never closes a tag or an expression must not make the walk start
// over from each of them.
func TestReferencesInUnclosedMarkupStayFast(t *testing.T) {
	t.Parallel()

	for name, piece := range map[string]string{
		"open tags": "<li <b ", "hashes": "a #'x ", "nested tags": "<li <cfif x> ", "less than": "a < b ",
	} {
		src := "<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"|body\">\n<cfoutput>" + strings.Repeat(piece, 30_000) + "</cfoutput>\n</cffunction>\n</cfcomponent>"
		start := time.Now()

		usesAt(t, src)

		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("%s: took %v", name, took)
		}
	}
}
