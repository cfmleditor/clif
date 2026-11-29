package lint

import (
	"slices"
	"testing"
)

// TestIfWithoutBraces: an if or else-if body that is a single statement is
// reported, at its keyword; a braced one is not, whatever sits between the
// condition and the brace, and neither is a method or key named if.
func TestIfWithoutBraces(t *testing.T) {
	src := `component {
	function f(x) {
		if (x) return 1;
		if (x GT 1) {
			x = 2;
		} else if (x LT 0) x = 3;
		elseif (x EQ 5) x = 4;
		if (len(trim(x)) AND (x NEQ "{")) // a comment
		{
			x = 5;
		}
		if (x)
			x = 6;
		else
			x = 7;
		obj.if(x);
		var s = {if: 1};
	}
}`

	var got []string

	issues := runNativeRuleIssues(t, "c.cfc", "IF_WITHOUT_BRACES", src)
	for i := range issues {
		for j := range issues[i].Locations {
			loc := issues[i].Locations[j]
			got = append(got, loc.Message)

			if loc.Line == 0 {
				t.Errorf("no line on %+v", loc)
			}
		}
	}

	want := []string{
		"The body of an if statement should be wrapped in curly braces.",
		"The body of an else if statement should be wrapped in curly braces.",
		"The body of an else if statement should be wrapped in curly braces.",
		"The body of an if statement should be wrapped in curly braces.",
	}

	var lines []int
	for i := range issues {
		lines = append(lines, issues[i].Locations[0].Line)
	}

	if !slices.Equal(got, want) || !slices.Equal(lines, []int{3, 6, 7, 12}) {
		t.Errorf("got %v at lines %v, want %v at [3 6 7 12]", got, lines, want)
	}

	tags := `<cfif x><cfset y = 1></cfif><cfscript>if (x) { y = 2; }</cfscript>`
	if issues := runNativeRuleIssues(t, "p.cfm", "IF_WITHOUT_BRACES", tags); len(issues) != 0 {
		t.Errorf("tags and a braced script if: got %+v, want none", issues)
	}
}
