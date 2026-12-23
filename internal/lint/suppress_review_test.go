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

func TestParseFileSuppressionsFastPathAndMixedCaseDisable(t *testing.T) {
	t.Parallel()

	clean := ParseFileSuppressions("clean.cfc", "component {\n\tfunction run() {\n\t\tvar x = 1;\n\t}\n}\n")
	if clean.IsSuppressed(3, "MISSING_VAR") {
		t.Fatal("clean file should not suppress findings")
	}

	if got := clean.Directives(); len(got) != 0 {
		t.Fatalf("clean file directives = %d, want 0", len(got))
	}

	mixed := ParseFileSuppressions("mixed.cfm", "<!--- cflint-disable missing_var, unused_local_variable --->\n<cfset x = 1>\n")
	if !mixed.IsSuppressed(2, "MISSING_VAR") || !mixed.IsSuppressed(2, "UNUSED_LOCAL_VARIABLE") {
		t.Fatal("mixed-case cflint-disable did not suppress uppercased rule codes")
	}

	if mixed.IsSuppressed(2, "GLOBAL_VAR") {
		t.Fatal("mixed-case cflint-disable suppressed unrelated rule")
	}
}
