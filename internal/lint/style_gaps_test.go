package lint

import (
	"slices"
	"testing"
)

// TestStyleRulesReadWhatCFLintReads: struct notation is checked outside
// functions, a template's functions are checked for global scopes, and a
// function with no body needs a hint like any other.
func TestStyleRulesReadWhatCFLintReads(t *testing.T) {
	page := "<cfset rc.title = url.id>\n<cfset variables.x = 1>\n<cfscript>\nrc.inScript = 1;\n" +
		"function f(){ rc.inFunc = url.q; }\n</cfscript>\n" +
		"<cffunction name=\"g\"><cfset rc.inTag = 1><cfset var q = session.user></cffunction>\n"
	component := "component {\n\tvariables.conf.one = 1;\n\tvariables.two = 2;\n\tfunction a(){ conf.three = 3; }\n}\n"
	iface := "interface {\n\tfunction bare( a );\n\t/** Documented. */\n\tfunction doc( a );\n\tfunction attr( a ) hint=\"x\";\n}\n"

	for _, tc := range []struct {
		name, rule, src string
		want            []string
	}{
		{"page.cfm", "STRUCT_ARRAY_NOTATION", page, []string{"inFunc", "inScript", "inTag", "title"}},
		{"C.cfc", "STRUCT_ARRAY_NOTATION", component, []string{"one", "three"}},
		{"page.cfm", "GLOBAL_VAR", page, []string{"session", "url"}},
		{"I.cfc", "FUNCTION_HINT_MISSING", iface, []string{"bare"}},
	} {
		var got []string

		for _, iss := range runNativeRuleIssues(t, tc.name, tc.rule, tc.src) {
			got = append(got, iss.Locations[0].Variable)
		}

		slices.Sort(got)

		if !slices.Equal(got, tc.want) {
			t.Errorf("%s in %s: reported %v, want %v", tc.rule, tc.name, got, tc.want)
		}
	}
}
