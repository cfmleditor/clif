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
