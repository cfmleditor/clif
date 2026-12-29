package lint

import (
	"slices"
	"testing"
)

// A variable that only a loop's condition reads is used.
func TestALoopsConditionUsesAVariable(t *testing.T) {
	for src, want := range map[string][]string{
		"component { function x() {\nvar more = 1;\nloop condition=\"more lt 3\" { }\n} }":                                                 nil,
		"component { function x() {\nvar more = 1;\ncfloop( condition = 'more lt 3' ) { }\n} }":                                            nil,
		"component { function x() {\nvar more = 1;\nhttp url=\"more lt 3\";\n} }":                                                          {"2 UNUSED_LOCAL_VARIABLE more"},
		"<cfcomponent><cffunction name=\"x\">\n<cfset var more = 1><cfwhile condition=\"more lt 3\"></cfwhile></cffunction></cfcomponent>": nil,
	} {
		if got := islandFindings(t, "Test.cfc", src, "UNUSED_LOCAL_VARIABLE"); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

// A name that a loop's condition reads without its scope is reported there.
func TestALoopsConditionReadsUnscopedNames(t *testing.T) {
	for src, want := range map[string][]string{
		"component { function x() {\nloop condition=\"other lt 3\" { }\n} }":                                                  {"2 IMPLICIT_SCOPE other"},
		"<cfcomponent><cffunction name=\"x\">\n<cfloop condition=\"1 lt 3 and #other#\"></cfloop></cffunction></cfcomponent>": {"2 IMPLICIT_SCOPE other"},
		"<cfcomponent><cffunction name=\"x\">\n<cfloop list=\"other\" index=\"local.i\"></cfloop></cffunction></cfcomponent>": nil,
	} {
		if got := islandFindings(t, "Test.cfc", src, "IMPLICIT_SCOPE"); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}
