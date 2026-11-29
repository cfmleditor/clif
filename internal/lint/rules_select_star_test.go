package lint

import (
	"slices"
	"testing"
)

// TestSelectStarCatchesTopAndDistinct: `SELECT TOP 10 *` and
// `SELECT DISTINCT *` are select-stars too. CFLint 1.5.17 reports only
// `SELECT *`; clif reports all three, by decision.
func TestSelectStarCatchesTopAndDistinct(t *testing.T) {
	src := `<cfquery name="qa" datasource="d">SELECT TOP 10 * FROM t</cfquery>
<cfquery name="qb" datasource="d">SELECT DISTINCT * FROM t</cfquery>
<cfquery name="qc" datasource="d">select  * FROM t</cfquery>
<cfquery name="qd" datasource="d">SELECT TOP 10 a.id FROM t a</cfquery>`

	var lines []int

	issues := runNativeRuleIssues(t, "q.cfm", "SQL_SELECT_STAR", src)
	for i := range issues {
		for j := range issues[i].Locations {
			lines = append(lines, issues[i].Locations[j].Line)
		}
	}

	if !slices.Equal(lines, []int{1, 2, 3}) {
		t.Errorf("got lines %v, want [1 2 3]", lines)
	}
}
