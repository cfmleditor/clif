package lint

import "testing"

func TestReviewMultilineSuppressionBounds(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		line int
		want bool
	}{
		"nested comment":               {"<!---\n <!--- note --->\n @CFLintIgnore MISSING_VAR\n--->\n<cfset x = 1>", 5, true},
		"slash-star in string":         {"a = \"text/*\";\nx = 1;\n/*\n @CFLintIgnore MISSING_VAR\n*/\ny = 2;", 2, false},
		"slash-star in line comment":   {"// see /*.cfc\nx = 1;\n/*\n @CFLintIgnore MISSING_VAR\n*/\ny = 2;", 2, false},
		"real comment":                 {"a = \"it's\";\n/*\n @CFLintIgnore MISSING_VAR\n*/\ny = 2;", 5, true},
		"after a comment with a quote": {"y = 2; /* can't */ /*\n @CFLintIgnore MISSING_VAR\n*/\nz = 3;", 4, true},
		// A directive in commented-out code directs nothing after the block.
		"commented-out block holding one": {"<!--- old\n <cfquery>\n <!--- @CFLintIgnore MISSING_VAR --->\n </cfquery>\n--->\n<cfquery name=\"q\">\nselect 1\n</cfquery>", 7, false},
	} {
		if got := ParseSuppressions(tc.src).IsSuppressed(tc.line, "MISSING_VAR"); got != tc.want {
			t.Errorf("%s: line %d suppressed %v", name, tc.line, got)
		}
	}
}
