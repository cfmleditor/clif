package lint

import (
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func issueVariables(issues []report.RunIssue) []string {
	var names []string

	for i := range issues {
		for j := range issues[i].Locations {
			names = append(names, issues[i].Locations[j].Variable)
		}
	}

	slices.Sort(names)

	return names
}

// A call's argument name belongs to the function called: the variable-name
// rules, as CFLint's, leave it alone, and still read what is inside the value.
func TestVariableNameRulesSkipArgumentNames(t *testing.T) {
	src := `component {
	function run( numeric pp = 1 ) {
		foo( aa = 1, bb = [ bar( cc = 2 ) ], dd = function( ee = 1 ){ ff = 1; } );
		x.y[ 1 ]( gg = 1 );
		new models.User( hh = 1 );
		if ( ( ii = foo() ) == 1 ) {}
		for ( jj = 1; jj < 2; jj++ ) {}
		var kk = { ll = 1 };
	}
}
`

	got := issueVariables(runNativeRuleIssues(t, "Svc.cfc", "VAR_TOO_SHORT", src))
	if want := []string{"ff", "ii", "jj", "kk", "ll", "x", "y"}; !slices.Equal(got, want) {
		t.Errorf("VAR_TOO_SHORT = %v, want %v", got, want)
	}
}

// A component's header, a property and a script tag may give an attribute with
// no value a line of its own, which is no statement missing its semicolon.
func TestMissingSemiReadsAttributesOverSeveralLines(t *testing.T) {
	src := `component
	accessors="true"
	threadSafe
	singleton
{
	property name="a"
		required
		type="string";

	abstract
	function run()
		cached
		output="false"
	{
		lock name="x"
			readonly
			timeout="1" { }
		name_1
		name_2 = 1;
	}
}
`

	got := issueVariables(runNativeRuleIssues(t, "Svc.cfc", "MISSING_SEMI", src))
	if want := []string{"name_1"}; !slices.Equal(got, want) {
		t.Errorf("MISSING_SEMI = %v, want %v", got, want)
	}
}
