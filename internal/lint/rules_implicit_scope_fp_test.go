package lint

import (
	"slices"
	"testing"
)

// implicitScopeNames returns the variable names IMPLICIT_SCOPE reports in src.
func implicitScopeNames(t *testing.T, filename, src string) []string {
	t.Helper()

	var names []string

	for _, iss := range runNativeRuleIssues(t, filename, "IMPLICIT_SCOPE", src) {
		for _, loc := range iss.Locations {
			names = append(names, loc.Variable)
		}
	}

	slices.Sort(names)

	return names
}

// TestImplicitScopeSeesACFParamInTheVariablesScope: `<cfparam
// name="VARIABLES.x">` sets x, which the page reads unscoped.
func TestImplicitScopeSeesACFParamInTheVariablesScope(t *testing.T) {
	src := `<cfparam name="VARIABLES.searchType" default="">
<cfparam name="VARIABLES.opts.mode" default="">
<cflocation url="edit.cfm?type=#searchType#&m=#opts.mode#&n=#missing#" addtoken="false">`

	if got := implicitScopeNames(t, "page.cfm", src); !slices.Equal(got, []string{"missing"}) {
		t.Errorf("got %v, want [missing]", got)
	}
}

// TestImplicitScopeReadsDoesNotContainAsAnOperator: DOES NOT CONTAIN is one
// operator, not the variables DOES and CONTAIN.
func TestImplicitScopeReadsDoesNotContainAsAnOperator(t *testing.T) {
	src := `<cfset strX = "abc">
<cfif strX DOES NOT CONTAIN "z"><cfset useC = 1></cfif>`

	if got := implicitScopeNames(t, "page.cfm", src); len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

// TestImplicitScopeSeesACaseBlock: the `{` after `case x:` opens a block, so
// the assignments in it are writes, not a struct literal's keys.
func TestImplicitScopeSeesACaseBlock(t *testing.T) {
	src := `<cfscript>
switch (FORM.t) {
	case "1": {
		a = 2;
		break;
	}
	case "2":
	default: {
		b = 1;
	}
}
s = {default: {c = 1}};
writeOutput(a & b & c);
</cfscript>`

	if got := implicitScopeNames(t, "page.cfm", src); !slices.Equal(got, []string{"c"}) {
		t.Errorf("got %v, want [c]: a struct key named default is still a struct", got)
	}
}

// TestImplicitScopeLetsATemplateFunctionReadALaterPageVariable: a function
// runs when it is called, so a page variable set after the function is
// written, but before it is called, is established for it.
func TestImplicitScopeLetsATemplateFunctionReadALaterPageVariable(t *testing.T) {
	src := `<cfscript>
function show() { return laterVar & neverSet; }
laterVar = 1;
show();
writeOutput(readTooEarly);
readTooEarly = 1;
</cfscript>`

	if got := implicitScopeNames(t, "page.cfm", src); !slices.Equal(got, []string{"neverSet", "readTooEarly"}) {
		t.Errorf("got %v, want [neverSet readTooEarly]", got)
	}
}
