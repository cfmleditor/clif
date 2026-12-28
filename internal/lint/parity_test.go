package lint

import (
	"strings"
	"testing"
)

// What reading CFLint's findings beside clif's found clif had missed.
func TestFindingsOnlyCFLintMade(t *testing.T) {
	for _, tc := range []struct{ rule, name, source, want string }{
		// A struct literal that starts a tag's expression.
		{"UNQUOTED_STRUCT_KEY", "A.cfc", `<cfcomponent><cffunction name="a"><cfreturn { total = 1, "b" = 2 }></cffunction></cfcomponent>`, "total"},
		{"UNQUOTED_STRUCT_KEY", "a.cfm", "<cfscript>{ total = 1; }</cfscript>", ""},
		// A variable a script loop or a tag writes, read nowhere.
		{"VAR_TOO_SHORT", "a.cfm", "<cfscript>for( b in list ) { run(); }</cfscript>", "b"},
		{"VAR_TOO_SHORT", "a.cfm", "<cfscript>for( var c in list ) { run(); }</cfscript>", "c"},
		{"VAR_TOO_SHORT", "a.cfm", `<cfparam name="url.id" default=""><cfsavecontent variable="tx">a</cfsavecontent><cfparam name="form.#x#">`, "id tx"},
		{"VAR_TOO_LONG", "a.cfm", `<cfparam name="arguments.someLongDataName.mode" default="">`, ""},
		// A scope alone.
		{"SCOPE_ALLCAPS_NAME", "A.cfc", "component { function a() { return THIS; } function b() { c( argumentCollection = ARGUMENTS ); } }", "THIS ARGUMENTS"},
		{"SCOPE_ALLCAPS_NAME", "A.cfc", "component { function a() { return { THIS : 1 }; } function b() { return FORM; } }", ""},
		// An argument read bare in a tag function's tags and text.
		{"ARG_VAR_MIXED", "A.cfc", `<cfcomponent><cffunction name="a"><cfargument name="path"><cfargument name="other"><cfif path eq 1><cfdump var="#other#"></cfif><cfreturn arguments.path></cffunction></cfcomponent>`, "path other"},
		{"ARG_VAR_MIXED", "A.cfc", `<cfcomponent><cffunction name="a"><cfargument name="path"><cfif arguments.path eq 1></cfif></cffunction><cfset x = path></cfcomponent>`, ""},
	} {
		if got := strings.Join(lintWithParams(t, tc.rule, tc.name, tc.source, nil), " "); got != tc.want {
			t.Errorf("%s in %s: found %q, want %q", tc.rule, tc.source, got, tc.want)
		}
	}
}
