package lint

import "testing"

// TestImplicitStructSeesAnotherMethodsInit: a component variable set in
// init() is initialized for every other method, whatever order they run in.
// Only the pseudo-constructor counted, so each method adding to a struct or
// array its init() created was reported.
func TestImplicitStructSeesAnotherMethodsInit(t *testing.T) {
	tagSrc := `<cfcomponent output="false">
	<cffunction name="init" returntype="any" output="false">
		<cfset VARIABLES.store = StructNew()>
		<cfset VARIABLES.pages = ArrayNew(1)>
		<cfreturn this>
	</cffunction>
	<cffunction name="put" returntype="void" output="false">
		<cfargument name="id" type="string" required="true">
		<cfset VARIABLES.store[ARGUMENTS.id] = 1>
		<cfset VARIABLES.pages[1] = 2>
		<cfset VARIABLES.never.x = 3>
	</cffunction>
</cfcomponent>`

	if got := runNativeRule(t, "store.cfc", "IMPLICIT_STRUCT_CREATION", tagSrc); len(got) != 1 {
		t.Errorf("tag component: got %d findings, want 1 (only never): %v", len(got), got)
	}

	scriptSrc := `component {
	function put(id) { variables.cache[id] = 1; this.meta.x = 2; }
	function init() { variables.cache = {}; this.meta = {}; return this; }
}`

	if got := runNativeRule(t, "cache.cfc", "IMPLICIT_STRUCT_CREATION", scriptSrc); len(got) != 0 {
		t.Errorf("script component: got %v, want none", got)
	}
}

// TestImplicitStructSeesArgumentsCopiedIntoVariables: a method that copies its
// arguments into the variables scope initializes each argument's name there.
func TestImplicitStructSeesArgumentsCopiedIntoVariables(t *testing.T) {
	loopSrc := `<cfcomponent output="false">
	<cffunction name="init" returntype="any" output="false">
		<cfargument name="globals" type="struct" required="yes">
		<cfset var key = "">
		<cfloop list="#structKeyList(arguments)#" index="key">
			<cfset variables[key] = arguments[key]>
		</cfloop>
		<cfreturn this>
	</cffunction>
	<cffunction name="run" returntype="void" output="false">
		<cfset variables.globals.report = 1>
		<cfset variables.other.report = 1>
	</cffunction>
</cfcomponent>`

	if got := runNativeRule(t, "argcopy.cfc", "IMPLICIT_STRUCT_CREATION", loopSrc); len(got) != 1 {
		t.Errorf("loop copy: got %d findings, want 1 (only other): %v", len(got), got)
	}

	appendSrc := `component {
	function init(struct settings) { structAppend(variables, arguments); return this; }
	function run() { variables.settings.x = 1; }
}`

	if got := runNativeRule(t, "append.cfc", "IMPLICIT_STRUCT_CREATION", appendSrc); len(got) != 0 {
		t.Errorf("structAppend copy: got %v, want none", got)
	}
}

// TestImplicitStructSeesADottedCFParam: `<cfparam name="cfg.mode">` creates cfg
// when it is missing, so a later `cfg.other = 1` is not an implicit struct.
func TestImplicitStructSeesADottedCFParam(t *testing.T) {
	src := `<cfparam name="custom.error" default="false">
<cfparam name="variables.opts.mode" default="a">
<cfset custom.message = "x">
<cfset opts.other = 1>
<cfset fresh.key = 1>`

	if got := runNativeRule(t, "page.cfm", "IMPLICIT_STRUCT_CREATION", src); len(got) != 1 {
		t.Errorf("got %d findings, want 1 (only fresh): %v", len(got), got)
	}
}
