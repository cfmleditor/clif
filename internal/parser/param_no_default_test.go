package parser

import "testing"

// `param numeric total` with no default declares total, with a semicolon or not.
func TestAParamWithNoDefaultNeedsNoSemicolon(t *testing.T) {
	for _, src := range []string{
		"component { function f(){ param numeric total; x = 1; } }",
		"component { function f(){ param numeric total\nx = 1 } }",
		"component { function f(){ param numeric total } }",
	} {
		found := false

		for _, a := range Parse("file:///A.cfc", src).Assignments() {
			found = found || a.Target == "total" && a.Op == AssignVar
		}

		if !found {
			t.Errorf("%s: total is not declared", src)
		}
	}
}
