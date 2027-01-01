package parser

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// inTagFunction is body as the body of a <cffunction>.
func inTagFunction(body string) string {
	return "<cfcomponent>\n<cffunction name=\"f\">\n" + body + "\n</cffunction>\n<cffunction name=\"g\"><cfset var x = 1><cfreturn x></cffunction>\n</cfcomponent>"
}

func TestRenameInATagFunction(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"tags that hold code", `<cfset var ¦x = 1><cfif x gt 1 and not x><cfset x = x + 1><cfelseif x><cfreturn x></cfif>`, `<cfset var N = 1><cfif N gt 1 and not N><cfset N = N + 1><cfelseif N><cfreturn N></cfif>`},
		{"from a use", `<cfset var x = 1><cfreturn ¦x>`, `<cfset var N = 1><cfreturn N>`},
		{"the local scope", `<cfset local.¦x = 1><cfreturn x + local.x + o.x + variables.x>`, `<cfset local.N = 1><cfreturn N + local.N + o.x + variables.x>`},
		{"an attribute's expression", `<cfset var ¦x = 1><cfloop from="1" to="#x#" index="i"><cfset a( x = x, y = { x : x } )></cfloop>`, `<cfset var N = 1><cfloop from="1" to="#N#" index="i"><cfset a( x = N, y = { x : N } )></cfloop>`},
		{"a loop's condition", `<cfset var ¦x = 1><cfloop condition="x lt 5"><cfset x++></cfloop>`, `<cfset var N = 1><cfloop condition="N lt 5"><cfset N++></cfloop>`},
		{"output, and text that is none", `<cfset var ¦x = 1>x #x#<cfoutput>x #x# ##x## <b title="#x#">x</b></cfoutput>`, `<cfset var N = 1>x #x#<cfoutput>x #N# ##x## <b title="#N#">x</b></cfoutput>`},
		{"a query", `<cfset var ¦x = ""><cfquery name="x" datasource="d">select x from x where x = #x.x#</cfquery><cfloop query="x">#y#</cfloop>`, `<cfset var N = ""><cfquery name="N" datasource="d">select x from x where x = #N.x#</cfquery><cfloop query="N">#y#</cfloop>`},
		{"a query of queries", `<cfset var ¦x = ""><cfquery name="local.y" dbtype="query">select x.a from x where b = 'x'</cfquery>`, `<cfset var N = ""><cfquery name="local.y" dbtype="query">select N.a from N where b = 'x'</cfquery>`},
		{"a tag's own variable", `<cfquery name="local.¦x">select 1</cfquery><cfreturn x>`, `<cfquery name="local.N">select 1</cfquery><cfreturn N>`},
		{"what an invoke returns", `<cfset var ¦x = ""><cfinvoke component="a" method="x" returnvariable="x"><cfinvokeargument name="x" value="#x#"></cfinvoke>`, `<cfset var N = ""><cfinvoke component="a" method="x" returnvariable="N"><cfinvokeargument name="x" value="#N#"></cfinvoke>`},
		{"what evaluates a string", `<cfset evaluate( a )><cfset var ¦x = 1><cfif isDefined( "x" )><cfreturn iif( x, "x + 1", evaluate( "x" ) )></cfif>`, `<cfset evaluate( a )><cfset var N = 1><cfif isDefined( "x" )><cfreturn iif( N, "x + 1", evaluate( "x" ) )></cfif>`},
		{"a loop's index", `<cfset var ¦x = 0><cfloop array="#a#" index="x"><cfset b( x )></cfloop>`, `<cfset var N = 0><cfloop array="#a#" index="N"><cfset b( N )></cfloop>`},
		{"a script block", "<cfset var ¦x = 1>\n<cfscript>\nx = x + 1;\nreturn \"#x#\";\n</cfscript>", "<cfset var N = 1>\n<cfscript>\nN = N + 1;\nreturn \"#N#\";\n</cfscript>"},
		{"comments", `<!--- x ---><cfset var ¦x = 1><!--- <cfset x = 2> --->`, `<!--- x ---><cfset var N = 1><!--- <cfset x = 2> --->`},
		{"a callback's own", "<cfset var y = 1><cfscript>a.each( function( v ) { var ¦x = v; b( x, y ); } ); x = 2;</cfscript>", "<cfset var y = 1><cfscript>a.each( function( v ) { var N = v; b( N, y ); } ); x = 2;</cfscript>"},
		{"a callback that reads it", "<cfset var ¦x = 1><cfscript>a.each( function( v ) { b( v, x ); } );</cfscript>", "<cfset var N = 1><cfscript>a.each( function( v ) { b( v, N ); } );</cfscript>"},
		{"what a catch binds", "<cfscript>try { a(); } catch ( any ¦x ) { b( x.message ); }</cfscript>", "<cfscript>try { a(); } catch ( any N ) { b( N.message ); }</cfscript>"},
	} {
		got, err := renameLocal(t, inTagFunction(c.body))
		if want := inTagFunction(c.want); err != nil || got != want {
			t.Errorf("%s: %v\ngot  %s\nwant %s", c.name, err, got, want)
		}
	}
}

func TestRenameInATagFunctionRefuses(t *testing.T) {
	for _, c := range []struct{ name, body, why string }{
		{"an argument", `<cfargument name="x"><cfreturn ¦x>`, "is an argument"},
		{"one not declared", `<cfset ¦x = 1><cfreturn x>`, "not declared"},
		{"a query not declared", `<cfquery name="¦x">select 1</cfquery>`, "not declared"},
		{"its name in a string", `<cfset var ¦x = 1><cfset setVariable( "x", 2 )>`, "in a string"},
		{"its name in an attribute", `<cfset var ¦x = 1><cfdump var="x">`, "in a string"},
		{"an include", `<cfset var ¦x = 1><cfinclude template="a.cfm">`, "includes a template"},
		{"a thread", `<cfset var ¦x = 1><cfthread name="t"></cfthread>`, "a thread"},
		{"a custom tag", `<cfset var ¦x = 1><cf_panel>`, "custom tag"},
		{"a module", `<cfset var ¦x = 1><cfmodule template="a.cfm">`, "custom tag"},
		{"an imported tag", `<cfimport taglib="t" prefix="ui"><cfset var ¦x = 1><ui:panel>`, "custom tag"},
		{"the whole scope", `<cfset var ¦x = 1><cfreturn local>`, "whole local scope"},
		{"a query that may be of queries", `<cfset var ¦x = 1><cfquery attributecollection="#a#">select * from x</cfquery>`, "query of queries"},
		{"SQL that calls something by its name", `<cfset var ¦x = 1><cfquery dbtype="query">select a x from x</cfquery>`, "query of queries"},
		{"what a catch tag binds", `<cfset var ¦x = 1><cftry><cfcatch name="x"></cfcatch></cftry>`, "catch binds"},
		{"a callback with one of its own", "<cfset var ¦x = 1><cfscript>a.each( function( x ) { b( x ); } );</cfscript>", "its own argument"},
		{"a tag that does not end", "<cfset var ¦x = 1><cfset y = x", "does not end"},
	} {
		got, err := renameLocal(t, inTagFunction(c.body))
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want a refusal with %q\n%s", c.name, err, c.why, got)
		}
	}
}

func TestRenameInATagFunctionKnowsTheNamesTaken(t *testing.T) {
	src := inTagFunction(`<cfargument name="a"><cfset var x = b><cfset var c = 1><cfquery name="d">#e#</cfquery><cfset f( g = 1 )>`)

	plan, err := PlanLocalRename(src, FunctionSpansOf("t.cfc", src), strings.Index(src, "x = b"))
	if err != nil {
		t.Fatal(err)
	}

	if got, want := strings.Join(slices.Sorted(maps.Keys(plan.Taken)), " "), "a b c d e f x"; got != want {
		t.Errorf("taken %q, want %q", got, want)
	}

	// Being typed, it has no panic in it.
	for end := range len(src) {
		for _, at := range []int{end / 2, end} {
			_, _ = PlanLocalRename(src[:end], FunctionSpansOf("t.cfc", src[:end]), at)
		}
	}
}

// A query of queries reads its tables from variables.
func TestReferencesInTheSQLOfAQueryOfQueries(t *testing.T) {
	src := inTagFunction(`<cfset var x = ""><cfquery name="y" dbtype="query">select * from x</cfquery><cfquery name="z">select * from x</cfquery>
<cfscript>y = queryExecute( "select * from x", {}, { dbtype : "query" } );</cfscript>`)
	spans := FunctionSpansOf("t.cfc", src)

	if got := FindVariableOccurrences(src, "x", ScopeLocal, &spans[0], spans, nil, false); len(got) != 3 {
		t.Errorf("found %v, want the declaration and two tables", got)
	}
}
