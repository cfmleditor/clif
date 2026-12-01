package lint

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// variablesWriteRe is the single pattern variablesWrites replaced, kept here
// to hold the replacement to it.
var variablesWriteRe = regexp.MustCompile(`(?i)(?:^|[^\w.])variables\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*(?:"([A-Za-z_]\w*)"|'([A-Za-z_]\w*)'|([A-Za-z_]\w*))\s*\])\s*=`)

func TestVariablesWritesMatchesTheRegexpItReplaced(t *testing.T) {
	cases := []string{
		"",
		"variables.a = 1",
		"<cfset variables.a = 1><cfset VARIABLES['b']=2>",
		`x.variables.a = 1; variables["c"] = 3; variables[ d ] = 4`,
		"variables.a=variables.b=1",
		"variables.a = variables.b == 2",
		"myvariables.a = 1 _variables.b = 2 .variables.c = 3",
		"éVARIABLES.a = 1",
		"ſvariables.a = 1 Kvariables.b = 2 variableſ.c = 3",
		"\xc5variables.a = 1 \xc5\xc5\xbfvariables.b = 2",
		"variables . a = 1 variables [ 'x' ] = 2 variables[ 1x ] = 3",
	}

	r := rand.New(rand.NewPCG(3, 4))
	parts := []string{"variables", "VARIABLES", "Variable", "variableſ", "ſ", "K", "é", "\xc5", "\xbf", ".", "=", "==", "[", "]", `"`, "'", " ", "\n", "a", "_b", "1", "x"}

	for range 20000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(parts[r.IntN(len(parts))])
		}

		cases = append(cases, b.String())
	}

	for _, s := range cases {
		want := variablesWriteRe.FindAllStringSubmatchIndex(s, -1)
		got := variablesWrites(s)

		if len(got) != len(want) {
			t.Fatalf("%q: %d matches, want %d", s, len(got), len(want))
		}

		for k := range want {
			if !slices.Equal(got[k][1:], want[k][1:]) {
				t.Fatalf("%q: match %d is %v, want %v", s, k, got[k], want[k])
			}
		}
	}
}
