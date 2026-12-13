package resolve

import "testing"

func TestTemplateVariablesFunction(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"other.cfm": `<cffunction name="other"></cffunction>`,
		"page.cfm": `<cffunction name="printMemory" returntype="struct">
	<cfreturn {}>
</cffunction>
<cffunction name="metrics">
	<cfset heap = variables.PrintMemory()>
	<cfset miss = variables.other()>
</cffunction>`,
	})
	expectReasons(t, reasonsIn(t, dir, "page.cfm"), map[string]string{
		"variables.PrintMemory": "",
		"variables.other":       "variable 'variables' has no component ref",
	})
}
