package resolve

import "testing"

// TestACommentInsideACfsetIsWhitespace: ColdFusion strips a <!--- ---> comment
// before it reads the tag around it, so a comment between `=` and the value
// (an @CFLintIgnore placed on the value's line, a commented-out argument)
// leaves the assignment as it was. Read with the comment in place, the value
// began "<!---", the variable went untyped, and every call on it was
// reported: 134 entries on one codebase after ignore comments were added.
func TestACommentInsideACfsetIsWhitespace(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Helper.cfc": `component { function ping(){ return 1; } }`,
		"Caller.cfc": `<cfcomponent>
	<cffunction name="run">
		<cfset var h =
			<!--- @CFLintIgnore AVOID_USING_CREATEOBJECT --->
			CreateObject("component", "Helper")>
		<cfset h.ping()>
		<cfset h.nope()>
		<cfset var g = CreateObject("component", "Helper"<!--- , "unused" --->)>
		<cfset g.ping()>
	</cffunction>
</cfcomponent>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Caller.cfc"), map[string]string{
		"h.ping": "",
		"h.nope": "method 'nope' not found in Helper",
		"g.ping": "",
	})
}
