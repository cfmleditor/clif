package lint

import (
	"slices"
	"testing"
)

// namesFlagged runs rule over src as file and returns the variables flagged.
func namesFlagged(t *testing.T, file, rule, src string) []string {
	t.Helper()

	var out []string

	issues := runNativeRuleIssues(t, file, rule, src)
	for i := range issues {
		for j := range issues[i].Locations {
			out = append(out, issues[i].Locations[j].Variable)
		}
	}

	slices.Sort(out)

	return out
}

// TestTheVariableNameRulesCheckEveryReference holds the VAR_* name rules to
// what CFLint itself reported for these sources: every variable reference is a
// site, not only a declaration or an assignment. A member at any depth, read or
// written, also after a call (prc.oCurrentAuthor, getFoo().oAfterCall); the
// root of a dotted name, an argument's too (qq in qq.rrr); a #...# expression in
// <cfoutput> or in an attribute; a loop's index and item. Not a method call, a
// bracket key, a `new` component path, nor ColdBox's rc and prc. Each name once
// per file, as CFLint reports it.
func TestTheVariableNameRulesCheckEveryReference(t *testing.T) {
	script := `component {
	function run( prc, ab ) {
		var result = prc.oCurrentAuthor;
		var fourth = prc.inner.oDeepThing;
		var fifth = prc[ "oBracketKey" ];
		var a2 = new models.oNewThing();
		var a3 = getFoo().oAfterCall;
		var a4 = prc.oFirst.oSecond;
		var a5 = prc.oRead;
		var a6 = prc.oRead;
		var a7 = prc.oTagRead.hasPermission( "X" );
		prc.oWritten = 2;
		qq.rrr = 3;
		var t4 = rc.ddd;
		return result & fourth & fifth & a2 & a3 & a4 & a5 & a6 & a7 & ab.ccc & t4;
	}
}
`
	if got, want := namesFlagged(t, "Probe.cfc", "VAR_HAS_PREFIX_OR_POSTFIX", script), []string{"oAfterCall", "oCurrentAuthor", "oDeepThing", "oFirst", "oRead", "oSecond", "oTagRead", "oWritten"}; !slices.Equal(got, want) {
		t.Errorf("VAR_HAS_PREFIX_OR_POSTFIX in script:\n got %v\nwant %v", got, want)
	}

	// Roots: qq is flagged where it is written, ab (an argument) where it is
	// read through; rc is not.
	if got, want := namesFlagged(t, "Probe.cfc", "VAR_TOO_SHORT", script), []string{"a2", "a3", "a4", "a5", "a6", "a7", "ab", "qq", "t4"}; !slices.Equal(got, want) {
		t.Errorf("VAR_TOO_SHORT in script:\n got %v\nwant %v", got, want)
	}

	page := "<cfoutput>#prc.oHashThing#</cfoutput>\n" +
		"<cfloop array=\"#ab.cd#\" index=\"local.thisItem\"></cfloop>\n" +
		"<cfloop array=\"#items#\" item=\"oThing\"></cfloop>\n" +
		"<cfloop from=\"1\" to=\"3\" index=\"i\"></cfloop>\n" +
		"<cfset x = prc.oInSet>\n"

	if got, want := namesFlagged(t, "page.cfm", "VAR_HAS_PREFIX_OR_POSTFIX", page), []string{"oHashThing", "oInSet", "oThing", "thisItem"}; !slices.Equal(got, want) {
		t.Errorf("VAR_HAS_PREFIX_OR_POSTFIX in a page:\n got %v\nwant %v", got, want)
	}

	if got, want := namesFlagged(t, "page.cfm", "VAR_TOO_SHORT", page), []string{"ab", "cd", "i", "x"}; !slices.Equal(got, want) {
		t.Errorf("VAR_TOO_SHORT in a page:\n got %v\nwant %v", got, want)
	}
}
