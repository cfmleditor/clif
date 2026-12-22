package lint

import (
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// TestSortRunIssuesOrdersFindingsAtOnePlace: findings of one rule at one place
// that differ only in their function or variable swapped between runs.
func TestSortRunIssuesOrdersFindingsAtOnePlace(t *testing.T) {
	issue := func(function, variable string) report.RunIssue {
		return report.RunIssue{ID: "X", Locations: []report.Location{{File: "a.cfc", Line: 1, Message: "m", Function: function, Variable: variable}}}
	}

	issues := []report.RunIssue{issue("run", "a"), issue("build", "b"), issue("run", ""), issue("build", "a")}

	for range 2 {
		slices.Reverse(issues)
		sortRunIssues(issues)

		var got []string
		for i := range issues {
			got = append(got, issues[i].Locations[0].Function+"."+issues[i].Locations[0].Variable)
		}

		if want := []string{"build.a", "build.b", "run.", "run.a"}; !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
