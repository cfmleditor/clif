package lint

import "testing"

// TestMessagesMatchCFLint: IMPLICIT_SCOPE and NO_DEFAULT_INSIDE_SWITCH carry
// CFLint 1.5.17's messages word for word, so a report or a baseline reads the
// same whichever engine wrote it.
func TestMessagesMatchCFLint(t *testing.T) {
	cases := []struct{ code, src, want string }{
		{"IMPLICIT_SCOPE", `<cfset y = x>`, "Variable x referenced maybe implicit scope."},
		{
			"NO_DEFAULT_INSIDE_SWITCH", "<cfscript>\nswitch (FORM.x) {\n\tcase 1: y = 1; break;\n}\n</cfscript>",
			"Not having a Default statement defined for a switch could pose potential issues.",
		},
		{
			"NO_DEFAULT_INSIDE_SWITCH", `<cfswitch expression="#FORM.x#"><cfcase value="a"></cfcase></cfswitch>`,
			"Not having a Default statement defined for a switch could pose potential issues.",
		},
	}

	for _, tc := range cases {
		issues := runNativeRuleIssues(t, "page.cfm", tc.code, tc.src)
		if len(issues) != 1 || issues[0].Locations[0].Message != tc.want {
			t.Errorf("%s: got %+v, want one finding saying %q", tc.code, issues, tc.want)
		}
	}
}
