package lint

import "testing"

// TestDecidedDifferencesFromCFLint holds what .ai/docs/archive/CFLINT-REMOVAL.md decides.
func TestDecidedDifferencesFromCFLint(t *testing.T) {
	const write = "\tfunction a(){\n\t\tinstance.x = 1;\n\t}\n}\n"

	for _, tc := range []struct {
		why, file, rule, src string
		want                 int
	}{
		{"a member of a variable declared nowhere", "A.cfc", "MISSING_VAR", "component {\n" + write, 1},
		{"a member of the component's own variable", "A.cfc", "MISSING_VAR", "component {\n\tvariables.instance = {};\n" + write, 0},
		{"a name of 20 characters", "AbcdeAbcdeAbcdeAbcde.cfc", "COMPONENT_TOO_LONG", "component {}\n", 0},
		{"a name of 21 characters", "AbcdeAbcdeAbcdeAbcdeA.cfc", "COMPONENT_TOO_LONG", "component {}\n", 1},
	} {
		if got := len(runNativeRuleIssues(t, tc.file, tc.rule, tc.src)); got != tc.want {
			t.Errorf("%s: %d %s findings, want %d", tc.why, got, tc.rule, tc.want)
		}
	}
}
