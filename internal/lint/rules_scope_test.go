package lint

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// variablesWriteRe is the single pattern variablesWrites replaced, kept here
// to hold the replacement to it.
var variablesWriteRe = regexp.MustCompile(`(?i)(?:^|[^\w.])variables\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*(?:"([A-Za-z_]\w*)"|'([A-Za-z_]\w*)'|([A-Za-z_]\w*))\s*\])\s*=`)

func TestVariablesWritesMatchesTheRegexpItReplaced(t *testing.T) {
	cases := []string{
		"",
		"variables.a = 1",
		"<cfset variables.a = 1><cfset VARIABLES['b']=2>",
		`x.variables.a = 1; variables["c"] = 3; variables[ d ] = 4`,
		"variables.a=variables.b=1",
		"variables.a = variables.b == 2",
		"myvariables.a = 1 _variables.b = 2 .variables.c = 3",
		"éVARIABLES.a = 1",
		"variables . a = 1 variables [ 'x' ] = 2 variables[ 1x ] = 3",
	}

	r := rand.New(rand.NewPCG(3, 4))
	parts := []string{"variables", "VARIABLES", "Variable", "K", "é", ".", "=", "==", "[", "]", `"`, "'", " ", "\n", "a", "_b", "1", "x"}

	for range 20000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(parts[r.IntN(len(parts))])
		}

		cases = append(cases, b.String())
	}

	for _, s := range cases {
		want := variablesWriteRe.FindAllStringSubmatchIndex(s, -1)
		got := variablesWrites(s)

		if len(got) != len(want) {
			t.Fatalf("%q: %d matches, want %d", s, len(got), len(want))
		}

		for k := range want {
			if !slices.Equal(got[k][1:], want[k][1:]) {
				t.Fatalf("%q: match %d is %v, want %v", s, k, got[k], want[k])
			}
		}
	}
}

// variablesOf is the variables rule reports in src, in order.
func variablesOf(t *testing.T, rule, src string) string {
	t.Helper()

	var out []string

	issues := runNativeRuleIssues(t, "A.cfc", rule, src)
	for i := range issues {
		for j := range issues[i].Locations {
			out = append(out, issues[i].Locations[j].Variable)
		}
	}

	return strings.Join(out, " ")
}

// A callback stands in a call's parentheses, where `x = 1` names an argument;
// in its own body it is a write.
func TestAWriteInACallbackIsAWrite(t *testing.T) {
	src := `component {
	function f( items ) {
		var total = 0;
		arrayEach( items, function( i ) { a = i; total = i; i = 2; run( named=1 ); } );
		items.each( ( i ) => { b = i; h( b ); } );
		items.each( function( i ) { var c = 1; c = 2; local.d = 1; d = 2; } );
		run( named=1, opts={ key=1 }, list=[ x=1 ] );
	}
}`

	if got := variablesOf(t, "MISSING_VAR", src); got != "a b" {
		t.Errorf("MISSING_VAR: %s", got)
	}

	if got := variablesOf(t, "IMPLICIT_SCOPE", src); got != "" {
		t.Errorf("IMPLICIT_SCOPE: %s", got)
	}
}

// A callback's variables are its own: another callback of the function, or the
// function itself, does not see them, and a callback inside it does.
func TestACallbacksVariablesAreItsOwn(t *testing.T) {
	src := `component {
	function f( items ) {
		var outer = 0;
		it( "a", function() {
			var target = 1;
			var [ first ] = list();
			local.held = 1;
			h( target, first, held );
			items.each( () => { target = 2; } );
		} );
		it( "b", () => {
			target = 2;
			first = 2;
			held = 2;
			outer = 2;
			h( outer );
		} );
		it( "c", function() {
			var target = 3;
			var used = 1;
			h( "#used#" );
		} );
		it( "d", function() { var used = 1; } );
		it( "e", function() { var deep = 1; items.each( function( i ) { h( deep ); } ); } );
	}
}`

	if got := variablesOf(t, "MISSING_VAR", src); got != "target first held" {
		t.Errorf("MISSING_VAR: %s", got)
	}

	if got := variablesOf(t, "UNUSED_LOCAL_VARIABLE", src); got != "target used" {
		t.Errorf("UNUSED_LOCAL_VARIABLE: %s", got)
	}
}

// A callback's parameter is its own: the same name elsewhere in the function is
// another variable. A catch's variable outlives its block.
func TestACallbacksParametersAreItsOwn(t *testing.T) {
	const src = `component {
	function f( items, name ) {
		items.each( function( item, any index = 1 ) localmode=true { item = 2; index = 3; items.each( () => { item = 4; } ); } );
		items.each( ( row ) => { row = 1; } );
		items.each( one => one = 1 );
		items.map( ( two, three ) => two + ( three = 1 ) );
		items.each( function( name ) { h( name ); } );
		try { h(); } catch ( any e ) { h( e ); }
		e = "";
		%s
	}
}`

	for name, want := range map[string]string{
		"item": "item", "index": "index", "row": "row", "one": "one", "two": "two", "three": "three", "e": "",
	} {
		if got := variablesOf(t, "MISSING_VAR", fmt.Sprintf(src, name+" = 1;")); got != want {
			t.Errorf("MISSING_VAR with %s written after the callbacks: %q, want %q", name, got, want)
		}
	}

	if got := variablesOf(t, "ARG_VAR_MIXED", fmt.Sprintf(src, "")); got != "items" {
		t.Errorf("ARG_VAR_MIXED: %q, want items", got)
	}
}

// Every offset is in the closure a walk over all of them says it is in.
func TestClosureTreeFindsTheInnermost(t *testing.T) {
	bodies := [][2]int{{12, 15}, {17, 19}, {10, 20}, {30, 35}, {5, 40}, {50, 60}}
	tree := newClosureTree(bodies)

	for at := range 65 {
		want := [2]int{-1, 65}
		for _, b := range bodies {
			if b[0] < at && at < b[1] && b[1]-b[0] < want[1]-want[0] {
				want = b
			}
		}

		got := [2]int{-1, 65}
		if i := tree.at(at); i >= 0 {
			got = tree.bodies[i]
		}

		if got != want {
			t.Errorf("at %d: %v, want %v", at, got, want)
		}
	}
}

// A param in a function sets a variable, unless it names an argument.
func TestAParamInAFunctionIsAWrite(t *testing.T) {
	for src, want := range map[string]string{
		`param name="a" default="1";`:                         "a",
		`param b=1;`:                                          "b",
		`param numeric c=1;`:                                  "c",
		`cfparam( name="d", default=x );`:                     "d",
		`param name="z" default="1"; param z=1;`:              "",
		`param name="z.k" default="1";`:                       "",
		`param name="local.e" default="1"; e = 2;`:            "",
		`var g = {}; param name="g.k" type="any" default="";`: "",
		`param name="variables.h" default="1";`:               "",
	} {
		if got := variablesOf(t, "MISSING_VAR", "component { function f( z ) { "+src+" } }"); got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}

		if got := variablesOf(t, "ARG_VAR_CONFLICT", "component { function f( z ) { "+src+" } }"); got != "" {
			t.Errorf("%s: ARG_VAR_CONFLICT %q", src, got)
		}
	}

	tag := `<cfcomponent><cffunction name="f"><cfargument name="z"><cfparam name="a" default="1"><cfparam name="z" default="1"><cfparam name="b[ 1 ]" default="1"><cfparam name="z[ 1 ]" default="1"></cffunction></cfcomponent>`
	if got := variablesOf(t, "MISSING_VAR", tag); got != "a b" {
		t.Errorf("tags: %s", got)
	}
}

func TestTagsThatSetAVariable(t *testing.T) {
	src := `<cfcomponent><cffunction name="f">
<cffeed action="read" source="x" name="a" query="b" properties="c" xmlVar="d">
<cfftp action="listdir" name="e" result="f"><cfcache action="get" id="1" name="g" metadata="h">
<cfchart name="i"></cfchart><cfntauthenticate result="j"><cfexchangemail action="get" name="k">
</cffunction></cfcomponent>`

	if got := variablesOf(t, "MISSING_VAR", src); got != "a b c d e f g h i j k" {
		t.Errorf("got %s", got)
	}
}

// A name nothing sets is reported wherever a tag function reads it.
func TestImplicitScopeReadsATagFunctionsTags(t *testing.T) {
	tag := func(body string) string {
		return `<cfcomponent>
<cfset shared = 1>
<cffunction name="f"><cfargument name="arg">` + body + `</cffunction>
</cfcomponent>`
	}

	for src, want := range map[string]string{
		`<cfif gone></cfif>`:                                        "gone",
		`<cfreturn gone>`:                                           "gone",
		`<cfoutput>#gone#</cfoutput>`:                               "gone",
		`<cfloop from="1" to="#gone#" index="i"></cfloop>`:          "gone",
		`<cfif arg OR shared></cfif><cfreturn f>`:                   "",
		`<cfif x GT 1></cfif><cfset var x = 1><cfif x GT 1></cfif>`: "",
		`<cfif arg GREATER THAN 0 OR arg LESS THAN OR EQUAL TO 1 OR arg EQUAL 2></cfif>`: "",
		`<cfif to EQ less></cfif>`: "to less",
		`<cfquery attributeCollection="#attrs( name='rs' )#"></cfquery><cfreturn rs>`:                                            "",
		`<cfquery name="local.q">select a, b as c from t</cfquery><cfoutput query="local.q">#a# #c# #currentrow# #d#</cfoutput>`: "d",
		`<cfquery name="local.q">select * from t</cfquery><cfoutput query="local.q">#a#</cfoutput>`:                              "",
	} {
		if got := variablesOf(t, "IMPLICIT_SCOPE", tag(src)); got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

// `*` in EXISTS (SELECT * …) reads no column.
func TestSelectStarInExists(t *testing.T) {
	for sql, want := range map[string]int{
		"if not exists (select * from t) select 1":    -1,
		"where EXISTS\n(\n select top 1 * from t )":   -1,
		"where exists (select * from t) select * ":    31,
		"where id in (select * from t)":               13,
		"where notexists (select * from t)":           17,
		"select * from t where exists (select 1)":     0,
		"exists (select a from (select * from t) x )": 23,
	} {
		if got := findSQLSelectStar(sql); got != want {
			t.Errorf("%q: %d, want %d", sql, got, want)
		}
	}
}
