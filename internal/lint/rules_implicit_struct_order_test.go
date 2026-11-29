package lint

import (
	"strings"
	"testing"
)

// A tag function's <cfset var x = ...> initializes x for a <cfscript> block
// after it. The rule scanned every <cfscript> block before any <cfset>, so
// `<cfset var years = ArrayNew(1)>` followed by `years[i] = ...` in script was
// reported as an implicitly created struct. ArrayNew(1), StructNew(), [] and {}
// all initialize; an index write on a variable never assigned is still reported.
func TestImplicitStructSeesTagVarsBeforeAScriptBlock(t *testing.T) {
	t.Parallel()

	initialized := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="years" returntype="array">`,
		`	<cfset var years = ArrayNew(1)>`,
		`	<cfset var totals = StructNew()>`,
		`	<cfset var i = 0>`,
		`	<cfscript>`,
		`		for (i = 1; i LTE 3; i++) {`,
		`			years[i] = i;`,
		`			totals["y" & i] = i;`,
		`		}`,
		`	</cfscript>`,
		`	<cfreturn years>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if got := runNativeRule(t, "budget.cfc", "IMPLICIT_STRUCT_CREATION", initialized); len(got) != 0 {
		t.Errorf("flagged %v, want nothing: years and totals are declared before the script block", got)
	}

	never := strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="years">`,
		`	<cfscript>`,
		`		years[1] = 1;`,
		`	</cfscript>`,
		`	<cfset var later = ArrayNew(1)>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if got := runNativeRule(t, "budget.cfc", "IMPLICIT_STRUCT_CREATION", never); len(got) != 1 {
		t.Errorf("flagged %v, want years (never initialized)", got)
	}
}
