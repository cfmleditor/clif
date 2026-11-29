package lint

import "testing"

// TestSelectStarMatchesCFLint: CFLint reports `SELECT *` only, not
// `SELECT TOP 10 *` or `SELECT DISTINCT *`, so clif reports the same.
func TestSelectStarMatchesCFLint(t *testing.T) {
	src := `<cfquery name="qa" datasource="d">SELECT TOP 10 * FROM t</cfquery>
<cfquery name="qb" datasource="d">SELECT DISTINCT * FROM t</cfquery>
<cfquery name="qc" datasource="d">select  * FROM t</cfquery>`

	issues := runNativeRuleIssues(t, "q.cfm", "SQL_SELECT_STAR", src)
	if len(issues) != 1 || issues[0].Locations[0].Line != 3 {
		t.Errorf("got %+v, want one finding, on line 3", issues)
	}
}
