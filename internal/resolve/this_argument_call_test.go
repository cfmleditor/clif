package resolve

import "testing"

// `this.x()` calls the component's own x: an argument, a local variable or a
// callback's parameter called x is not it. A bare call is a call of theirs, and
// so is `this.x()` once the component's x is given one.
func TestACallOnThisIsNoCallOfAnArgument(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc": `component { function view( name ) {} }`,
		"Page.cfc": `component extends="Base" {
	function render( view, gone, bare ) {
		var lost = 1;
		this.gone();
		this.lost();
		bare();
		rows.each( function( hidden, shown ) { this.hidden(); shown(); } );
		return this.view( "a" );
	}
	function keep( stored ) {
		this.stored = arguments.stored;
		this.stored();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
		"view": "", "bare": "", "shown": "", "stored": "",
		"gone": "not found in extends chain", "lost": "not found in extends chain", "hidden": "not found in extends chain",
	})
}

// `variables.x()` is as `this.x()` is, in tags too, where the call itself was
// read as an assignment to variables.x that made any name good.
func TestACallOnVariablesIsNoCallOfAnArgument(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc": `component { function view( name ) {} }`,
		"Page.cfc": `component extends="Base" {
	function render( view, gone ) {
		var lost = 1;
		variables.gone();
		x = "#variables.lost()#";
		rows.each( function( hidden ) { variables.hidden(); } );
		return variables.view( "a" );
	}
	function keep( stored ) {
		variables.stored = arguments.stored;
		variables.stored();
	}
}`,
		"Tags.cfc": `<cfcomponent extends="Base">
<cffunction name="render">
	<cfargument name="view"><cfargument name="gone"><cfargument name="stored">
	<cfset variables.view()>
	<cfset variables.gone()>
	<cfset this.absent()>
	<cfset variables.stored = arguments.stored>
	<cfset variables.stored()>
</cffunction>
</cfcomponent>`,
	})

	const missing = "not found in extends chain"

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
		"view": "", "stored": "", "gone": missing, "lost": missing, "hidden": missing,
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Tags.cfc"), map[string]string{
		"view": "", "stored": "", "gone": missing, "absent": missing,
	})
}
