package server

import "testing"

func TestNoArgumentHelpInATagComment(t *testing.T) {
	const page = "<cfcomponent>\n<cffunction name=\"f\">\n<cfset var a = 1>\n<!---\n<cfif fileExists( a )>\n</cfif>\n--->\n" +
		"<cfif fileExists( a & 1 )></cfif>\n</cffunction>\n</cfcomponent>"

	s, _, at := calledWorkspace(t, [][2]string{{"Page.cfc", page}})

	for marked, want := range map[string]bool{"fileExists( |a )": false, "fileExists( |a & 1": true} {
		out, err := s.handleSignatureHelp(t.Context(), at(marked))
		if err != nil {
			t.Fatal(err)
		}

		if got := out != nil; got != want {
			t.Errorf("%s: help %v, want %v", marked, got, want)
		}
	}
}
