package lint

import (
	"slices"
	"testing"
)

// TestGlobalVarReportsTheFirstReferenceInATagFunction: a tag function's first
// global reference may be in a tag attribute, an argument's default or a
// <cfoutput> block. Reading only cfset-style tags and script reported a later
// line, below the @CFLintIgnore meant for the function, or missed the function.
func TestGlobalVarReportsTheFirstReferenceInATagFunction(t *testing.T) {
	src := `<cfcomponent output="false">
	<cffunction name="a1" returntype="void" output="false">
		<cfset var q = "" />
		<cfquery name="q" datasource="x">
			SELECT 1 WHERE a = <cfqueryparam cfsqltype="cf_sql_char" value="#REQUEST.user.companyCode#">
		</cfquery>
		<cfset REQUEST.user.x = 1>
	</cffunction>
	<cffunction name="a2" returntype="void" output="false">
		<cfset var q = "" />
		<!--- @CFLintIgnore GLOBAL_VAR --->
		<cfquery name="q" datasource="x">
			SELECT 1 WHERE a = <cfqueryparam cfsqltype="cf_sql_char" value="#REQUEST.user.companyCode#">
		</cfquery>
		<cfset REQUEST.user.x = 1>
	</cffunction>
	<cffunction name="a3" returntype="void" output="false">
		<cfoutput>###SESSION.name#</cfoutput>
		<cfif SESSION.x EQ 1></cfif>
	</cffunction>
	<cffunction name="a4" returntype="void" output="false">
		<cfargument name="u" required="false" type="string" default="#REQUEST.user.username#">
		<cfargument name="v" default="SESSION.name" hint="from SESSION.name">
		<cflocation url="a.cfm?#CGI.query_string#" addtoken="false">
		<cfset REQUEST.user.x = 1>
	</cffunction>
</cfcomponent>`

	var lines []int

	issues := runNativeRuleIssues(t, "svc.cfc", "GLOBAL_VAR", src)
	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	if want := []int{5, 18, 22, 24}; !slices.Equal(lines, want) {
		t.Errorf("got lines %v, want %v", lines, want)
	}
}

// A script parameter's default is its function's code: it is reported once with
// the function's own uses. Neither it nor the component's body hides another
// function's use.
func TestGlobalVarReadsScriptDefaults(t *testing.T) {
	src := `component {
	function a( u = request.user ) { return request.x; }
	function b() { return request.y; }
	public string function c( string v = "#session.z#", url = 1 ) { return session.w; }
	function d() { return session.q; }
	function e() { var f = function( k = url.id ) { return url.k; }; }
	x = application.y;
	function g( z = application.z ) { return application.z; }
	abstract function h( z = form.z );
}`

	var lines []int

	issues := runNativeRuleIssues(t, "svc.cfc", "GLOBAL_VAR", src)
	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	slices.Sort(lines)

	if want := []int{2, 3, 4, 5, 6, 7, 8, 9}; !slices.Equal(lines, want) {
		t.Errorf("got lines %v, want %v", lines, want)
	}
}

// A tag component's body is read, a page's own code is not.
func TestGlobalVarReadsATagComponentsBody(t *testing.T) {
	src := `<cfcomponent>
<cfset variables.name = application.name>
<cfif application.debug><cfset variables.at = "#server.name#"></cfif>
<cffunction name="f"><cfreturn application.name></cffunction>
</cfcomponent>`

	for file, want := range map[string][]int{"svc.cfc": {2, 3, 4}, "page.cfm": {4}} {
		var lines []int

		issues := runNativeRuleIssues(t, file, "GLOBAL_VAR", src)
		for i := range issues {
			for j := range issues[i].Locations {
				lines = append(lines, issues[i].Locations[j].Line)
			}
		}

		slices.Sort(lines)

		if !slices.Equal(lines, want) {
			t.Errorf("%s: got lines %v, want %v", file, lines, want)
		}
	}
}
