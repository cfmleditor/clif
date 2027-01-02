package resolve

import "testing"

func TestRound5_CFIfGuardStopsAtElseAndElseIf(t *testing.T) {
	t.Parallel()

	before := `<cfif isObject(x)`

	cases := []struct {
		name  string
		after string
		want  bool
	}{
		{"inside then branch", "> <cfset ", true},
		{"inside condition itself", " and ", true},
		{"after cfelse", "> <cfset a = 1><cfelse><cfset ", false},
		{"after cfelseif", "> <cfset a = 1><cfelseif y><cfset ", false},
		{"after nested cfif with cfelse", "> <cfif y>a<cfelse>b</cfif><cfset ", true},
		{"cfelse inside comment ignored", "> <!--- <cfelse> </cfif> ---><cfset ", true},
		{"cfelse inside condition string ignored", ` and s neq "<cfelse>"> <cfset `, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := controls(before, tc.after); got != tc.want {
				t.Errorf("controls(%q, %q) = %v, want %v", before, tc.after, got, tc.want)
			}
		})
	}
}
