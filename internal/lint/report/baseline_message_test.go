package report

import "testing"

// What a baseline goes by leaves out what an edit elsewhere, or writing the
// baseline to a file, changes about a finding that is still the same one.
func TestBaselineMessage(t *testing.T) {
	for _, tc := range []struct {
		code, a, b string
		same       bool
	}{
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", "Literal </td>\n\t\t occurs", "Literal </td> occurs", true},
		{"EXCESSIVE_COMPONENT_LENGTH", "Component is too long (532 lines).", "Component is too long (535 lines).", true},
		{"FUNCTION_TOO_COMPLEX", "Function a is too complex (12).", "Function a is too complex (11).", true},
		{"FUNCTION_TOO_COMPLEX", "Function a is too complex (12).", "Function b is too complex (12).", false},
		{"UNRESOLVED", "a.B (base does not resolve; 1 inherited call not checked)", "a.B (base does not resolve; 3 inherited calls not checked)", true},
		{"UNRESOLVED", "a.B (base does not resolve; 1 inherited call not checked)", "a.C (base does not resolve; 1 inherited call not checked)", false},
		{"MISPLACED_SUPPRESSION", "Suppression for A on <cfoutput> hides 2 findings; narrow it.", "Suppression for A on <cfoutput> hides 13 findings; narrow it.", true},
		{"MISPLACED_SUPPRESSION", "Suppression for A on <cfoutput> hides 2 findings; narrow it.", "Suppression for B on <cfoutput> hides 2 findings; narrow it.", false},
		// A number in brackets is part of what another rule quotes.
		{"LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", "Literal (5) occurs", "Literal (6) occurs", false},
	} {
		if got := baselineMessage(tc.code, tc.a) == baselineMessage(tc.code, tc.b); got != tc.same {
			t.Errorf("%s: %q and %q the same finding: %v, want %v", tc.code, tc.a, tc.b, got, tc.same)
		}
	}
}
