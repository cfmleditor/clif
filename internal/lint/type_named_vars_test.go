package lint

import (
	"slices"
	"strings"
	"testing"
)

// TestAVariableNamedAfterATypeIsDeclaredLikeAnyOther: struct, query and the
// other type words are not reserved, so writing one undeclared is reported,
// and declaring it, taking it as an argument or using it as a type is not.
func TestAVariableNamedAfterATypeIsDeclaredLikeAnyOther(t *testing.T) {
	script := func(body string) string { return "component {\n\tfunction run( rows ){\n\t\t" + body + "\n\t}\n}\n" }
	tag := func(body string) string {
		return "<cfcomponent>\n<cffunction name=\"run\">\n<cfargument name=\"rows\">\n" + body + "\n</cffunction>\n</cfcomponent>\n"
	}

	for _, tc := range []struct {
		src  string
		want []string
	}{
		{script(`struct = { a : 1 }; array = [ 1 ]; string = "x"; date = now();`), []string{"array", "date", "string", "struct"}},
		{script(`query = queryNew( "" ); xml.root = 1; struct[ "a" ] = 2;`), []string{"query", "struct", "xml"}},
		{script(`for ( struct in arguments.rows ) { writeOutput( struct.a ); }`), []string{"struct"}},
		{script(`if ( true ) { x( 1 ); } else query = 1;`), []string{"query"}},
		{tag(`<cfset query = 1><cfsavecontent variable="xml">x</cfsavecontent>`), []string{"query", "xml"}},

		{script(`var struct = {}; struct = { a : 1 }; struct.b = 2;`), nil},
		{script(`local.query = 1; query = 2;`), nil},
		{script(`for ( var struct in arguments.rows ) { struct.a = 1; }`), nil},
		{script(`try { x( 1 ); } catch ( any e ) { e = 1; }`), nil},
		{script(`var f = function( struct a, required query q, any b = 1, array = [] ){ return a; };`), nil},
		{script(`var s = { struct : 1, query = 2 }; x( array = 1, string = "a" );`), nil},
		{script(`query name="local.q" datasource="d" { echo( "select 1" ); }`), nil},
		{script(`loop array=arguments.rows index="local.i" item="local.v" { x( v ); } loop query="q" { x( 1 ); }`), nil},
		{script(`loop struct=arguments.rows item="oneItem" { x( oneItem ); } loop from=1 to=3 index="i" { x( i ); }`), []string{"i", "oneitem"}},
		{script(`loop collection=arguments.rows key="local.k" value="oneValue" { x( k ); }`), []string{"onevalue"}},
		{script(`it( "x", function(){ loop array=arguments.rows item="local.v" { x( v ); } } );`), nil},
		{script(`it( "x", () => { query name="q" { echo( 1 ); } http url="u" result="res" } ); late = 1;`), []string{"late", "q", "res"}},
		{script(`if ( struct == 1 ) { return query; }`), nil},
		{"component {\n\tfunction run( struct struct, any query = 1 ){\n\t\treturn struct;\n\t}\n}\n", nil},
		{tag(`<cfset var query = 1><cfset query = 2><cfset x( type = "struct", array = 1 )>`), nil},
	} {
		var got []string

		for _, iss := range runNativeRuleIssues(t, "A.cfc", "MISSING_VAR", tc.src) {
			got = append(got, strings.ToLower(iss.Locations[0].Variable))
		}

		slices.Sort(got)

		if !slices.Equal(got, tc.want) {
			t.Errorf("reported %v, want %v, in:\n%s", got, tc.want, tc.src)
		}
	}
}
