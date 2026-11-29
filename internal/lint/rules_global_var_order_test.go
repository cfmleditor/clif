package lint

import (
	"slices"
	"testing"
)

// TestGlobalVarReportsTheFirstReferenceInATagFunction: CFLint reports a tag
// function's first global reference, which may be in a tag attribute or a
// <cfoutput> block. clif read only cfset-style tags and script, so it
// reported a later line, below the @CFLintIgnore meant for the function, or
// missed the function. Lines as CFLint 1.5.17 reports them for this file.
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
		<cflocation url="a.cfm?#CGI.query_string#" addtoken="false">
	</cffunction>
</cfcomponent>`

	var lines []int

	issues := runNativeRuleIssues(t, "svc.cfc", "GLOBAL_VAR", src)
	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	if want := []int{5, 18, 23}; !slices.Equal(lines, want) {
		t.Errorf("got lines %v, want %v", lines, want)
	}
}
