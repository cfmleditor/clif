package parser

import (
	"slices"
	"strings"
	"testing"
)

// `var out.body = …` declares out, and `var local.x = …` declares x, in script
// and in a tag alike.
func TestVarOfAKeyDeclaresTheVariable(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ stmt, want string }{
		{"out.body = 1", "out"},
		{"a.b.c = new Foo()", "a"},
		{"local.x = 1", "x"},
		{"plain = 1", "plain"},
	} {
		for form, src := range map[string]string{
			"script":    "component {\nfunction f() {\nvar " + tc.stmt + ";\n}\n}",
			"final var": "component {\nfunction f() {\nfinal var " + tc.stmt + ";\n}\n}",
			"tag":       "<cfcomponent>\n<cffunction name=\"f\">\n<cfset var " + tc.stmt + ">\n</cffunction>\n</cfcomponent>",
		} {
			var got []string

			for _, v := range ParseVars(src) {
				if v.Scope == ScopeLocal {
					got = append(got, v.Name)
				} else {
					got = append(got, "not a local: "+v.Name)
				}
			}

			if !slices.Equal(got, []string{tc.want}) {
				t.Errorf("%s: var %s declares %q, want %q", form, tc.stmt, strings.Join(got, ", "), tc.want)
			}
		}
	}
}
