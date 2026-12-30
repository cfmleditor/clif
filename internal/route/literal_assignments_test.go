package route

import "testing"

func TestLiteralAssignmentsNeedNoSemicolon(t *testing.T) {
	for in, want := range map[string]string{
		`p = "a"; q = 1;`:      "a",
		"p = \"a\"\nq = 1":     "a",
		`if ( x ) { p = "a" }`: "a",
		"p = \"a\"\n& \"b\"":   "",
		"f( p = \"a\"\n, q )":  "",
		`p = "a" & "b";`:       "",
		"p = \"a\"\np = \"b\"": "",
	} {
		if got := literalAssignments(in)["p"]; got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
