package resolve

import "testing"

// TestAMethodOnlyInACommentSaysSo: a component whose method was commented out
// still declares it to anyone who greps, so the reason says where it went: a
// triage read tassweb's udfields and student persist entries as clif's
// mistakes because the methods were "there". A method missing outright keeps
// the plain reason.
func TestAMethodOnlyInACommentSaysSo(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Persist.cfc": `<cfcomponent>
	<cffunction name="live" access="public"><cfreturn 1></cffunction>
<!--- caught by sonar scan, not in use
	<cffunction name="addCode" access="public"><cfreturn 1></cffunction>
	<!--- nested --->
	<cffunction name="deleteCode" access="public"><cfreturn 1></cffunction>
--->
<cfscript>
/* function updateCode() { return 1; } */
</cfscript>
</cfcomponent>`,
		"Service.cfc": `component {
	function run(){
		var p = new Persist();
		p.live();
		p.addCode();
		p.deleteCode();
		p.updateCode();
		p.neverWritten();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Service.cfc"), map[string]string{
		"p.live":         "",
		"p.addCode":      "method 'addCode' not found in Persist; it is commented out in Persist.cfc",
		"p.deleteCode":   "method 'deleteCode' not found in Persist; it is commented out in Persist.cfc",
		"p.updateCode":   "method 'updateCode' not found in Persist; it is commented out in Persist.cfc",
		"p.neverWritten": "method 'neverWritten' not found in Persist",
	})
}
