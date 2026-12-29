package lint

import (
	"slices"
	"strings"
	"testing"
)

// The variable an attribute, a `param`, an array pattern or a loop sets is
// written there: undeclared when bare, and known when it is local.
func TestTheScopeRulesKnowEveryWayAVariableIsSet(t *testing.T) {
	tags := "<cfcomponent><cffunction name=\"f\"><cfargument name=\"y\">\n@\n<cfset use( vv )>\n</cffunction></cfcomponent>"
	script := "component { function f( y ) {\n@\nuse( vv );\n} }"

	for set, page := range map[string]string{
		`<cflock name="a" timeout="1" result="vv"></cflock>`:                            tags,
		`<cfschedule action="list" result="vv">`:                                        tags,
		`<cfindex action="update" collection="a" status="vv">`:                          tags,
		`<cftimer variable="vv" label="a"></cftimer>`:                                   tags,
		`<cfadmin action="x" type="web" password="a" returnvariable="vv">`:              tags,
		`<cfexecute name="a" result="vv"></cfexecute>`:                                  tags,
		`<cfsetting info="vv">`:                                                         tags,
		`<cfset [ vv, vv ] = y>`:                                                        tags,
		`param numeric vv;`:                                                             script,
		`[ vv, ...vv ] = y;`:                                                            script,
		`for ( vv in y ) { }`:                                                           script,
		`cfadmin( action = "x", type = "web", password = "a", returnvariable = "vv" );`: script,
	} {
		codes := []string{"MISSING_VAR", "IMPLICIT_SCOPE"}

		if got := islandFindings(t, "Page.cfc", strings.Replace(page, "@", set, 1), codes...); !slices.Equal(got, []string{"2 MISSING_VAR vv"}) {
			t.Errorf("%s: %v", set, got)
		}

		if got := islandFindings(t, "Page.cfc", strings.Replace(page, "@", strings.ReplaceAll(set, "vv", "local.vv"), 1), codes...); len(got) != 0 {
			t.Errorf("%s with local.vv: %v", set, got)
		}
	}
}

// Brackets that are no pattern write nothing.
func TestAnArrayIsNoPattern(t *testing.T) {
	src := "component { function f( y ) {\nvar a = [ y, vv ];\nif ( [ y, vv ] == a ) { }\na[ y ] = 1;\n} }"

	if got := islandFindings(t, "Page.cfc", src, "MISSING_VAR"); len(got) != 0 {
		t.Error(got)
	}
}
