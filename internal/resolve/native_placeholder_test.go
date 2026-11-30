package resolve

import "testing"

// TestAStringPlaceholderAnotherWriteReplacesIsNotAString: a component
// variable set to "" in the pseudo-constructor and later written an untyped
// argument in a setter holds whatever the setter was handed, so a call on it
// in another function is not a call on a string. It was typed native.string
// from the placeholder ("its local assignment and output lifetime"), and
// write() was reported missing from a string. A placeholder no other write
// replaces is still a string: another write of a string, a local and an
// argument of the same name leave it one.
func TestAStringPlaceholderAnotherWriteReplacesIsNotAString(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Doc.cfc": `<cfcomponent><cfset VARIABLES._w = "">
<cffunction name="setW"><cfargument name="w" type="any"><cfset VARIABLES._w = ARGUMENTS.w></cffunction>
<cffunction name="go"><cfset VARIABLES._w.write("x")></cffunction></cfcomponent>`,
		"Later.cfc": `<cfcomponent><cfset VARIABLES._w = "">
<cffunction name="go"><cfset VARIABLES._w.write("x")></cffunction>
<cffunction name="setW"><cfargument name="w" type="any"><cfset VARIABLES._w = ARGUMENTS.w></cffunction></cfcomponent>`,
		"Kept.cfc": `<cfcomponent><cfset VARIABLES._s = "">
<cffunction name="go"><cfset VARIABLES._s.write("x")></cffunction>
<cffunction name="reset"><cfset VARIABLES._s = "again"></cffunction>
<cffunction name="own"><cfset var _s = getThing()><cfset local._s = getThing()></cffunction>
<cffunction name="param"><cfargument name="_s"><cfset _s = getThing()></cffunction></cfcomponent>`,
	})

	for _, page := range []string{"Doc.cfc", "Later.cfc"} {
		got := reasonsWith(t, &Resolver{}, dir, page)["VARIABLES._w.write"]
		if got != "" && got != "variable 'VARIABLES._w' has no component ref" {
			t.Errorf("%s: VARIABLES._w.write: %q, want it untyped or dynamic, not a string", page, got)
		}
	}

	const onString = "method 'write' not found on builtin native.string"
	if got := reasonsWith(t, &Resolver{}, dir, "Kept.cfc")["VARIABLES._s.write"]; got != onString {
		t.Errorf("VARIABLES._s.write: %q, want %q", got, onString)
	}
}
