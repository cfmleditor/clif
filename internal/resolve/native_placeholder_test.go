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

func TestGetterReturnReplacesEmptyStringPropertyPlaceholder(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"util/Stats.cfc": `component { function clearStatistics() {} }`,
		"Provider.cfc": `component accessors="true" {
	property name="stats" default="";

	function init() {
		variables.stats = "";
		return this;
	}

	/**
	 * @return util.Stats
	 */
	function getStats() {
		return variables.stats;
	}

	function reset() {
		variables.stats.clearStatistics();
		variables.stats.missingMethod();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Provider.cfc"), map[string]string{
		"variables.stats.clearStatistics": "",
		"variables.stats.missingMethod":   "method 'missingMethod' not found in util.Stats",
	})
}

func TestExistsGuardAcceptedOnBuiltinReceiver(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Server.cfc": `<cfcomponent>
<cffunction name="doRequest">
	<cfset var servlet = "" />
	<cfif isDefined("servlet.onRequestStart")>
		<cfset servlet.onRequestStart()>
	</cfif>
	<cfset servlet.unguardedCall()>
</cffunction>
</cfcomponent>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Server.cfc"), map[string]string{
		"servlet.onRequestStart": "",
		"servlet.unguardedCall":  "method 'unguardedCall' not found on builtin native.string",
	})
}

func TestThisStructMemberChainResolvesAgainstStruct(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Scopes.cfc": `component {
	this.NONE = "none";
	array function getValidScopes() {
		var ok = this.filter(function(k, v) { return isSimpleValue(v); }).keyArray();
		var bad = this.filter(function(k, v) { return isSimpleValue(v); }).notAStructMethod();
		return ok;
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Scopes.cfc"), map[string]string{
		"filter.keyArray":         "",
		"filter.notAStructMethod": "method 'notAStructMethod' not found on builtin native.struct",
	})
}

func TestNativeTypedArgumentChainChecksFirstHop(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"DateCheck.cfc": `component {
	boolean function isAfter(required date value) {
		var ok = arguments.value.toInstant().getEpochSecond();
		var bad = arguments.value.toInstant().notAnInstantMethod();
		return ok > 0;
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "DateCheck.cfc"), map[string]string{
		"arguments.value.toInstant":                    "",
		"arguments.value.toInstant.getEpochSecond":     "",
		"arguments.value.toInstant.notAnInstantMethod": "method 'notAnInstantMethod' not found on builtin native.instant",
	})
}

func TestCatchVariableResolvesThrowableAndStructMethods(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Catcher.cfc": `component {
	function run() {
		try {
			throw(message="boom");
		} catch ("Application" e) {
			var cls = e.getPageException().getClass().getName();
			var cause = e.getPageException().getCause();
			var ok = e.keyExists("message");
			e.notACatchMethod();
		}
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Catcher.cfc"), map[string]string{
		"e.getPageException":                  "",
		"e.getPageException.getClass":         "",
		"e.getPageException.getClass.getName": "",
		"e.getPageException.getCause":         "",
		"e.keyExists":                         "",
		"e.notACatchMethod":                   "method 'notACatchMethod' not found on builtin native.catchblock",
	})
}

func TestDirectCallbackGuardAllowsAssignAndReturn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Controller.cfc": `component {
	function run(required results, required obj) {
		if (structKeyExists(local.results.data, "$renderdata")) {
			local.results.data = local.results.data.$renderdata();
		}
		if (structKeyExists(arguments.obj, "render")) {
			return arguments.obj.render();
		}
		return arguments.obj.unguarded();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Controller.cfc"), map[string]string{
		"local.results.data.$renderdata": "",
		"arguments.obj.render":           "",
		"arguments.obj.unguarded":        "variable 'arguments.obj' has no component ref",
	})
}

func TestTagIslandCFQueryTypesLocalQueryVariable(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"QuerySpec.cfc": "component {\n\tfunction run() {\n\t\t```\n\t\t<cfquery name=\"local.testquery\" dbtype=\"query\">\n\t\t\tselect 1 as a from qs\n\t\t</cfquery>\n\t\t```\n\t\tvar x = testquery.getColumn(\"a\").get(1);\n\t\tvar y = testquery.notAQueryMethod();\n\t}\n}",
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "QuerySpec.cfc"), map[string]string{
		"testquery.getColumn":       "",
		"testquery.getColumn.get":   "",
		"testquery.notAQueryMethod": "method 'notAQueryMethod' not found on builtin native.query",
	})
}

func TestThreadAttributesPropagateLocalComponentType(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Worker.cfc": `component { function work() {} }`,
		"Runner.cfc": `component {
	function run() {
		var w = new Worker();
		var latch = createObject("java", "java.util.concurrent.CountDownLatch").init(1);
		thread name="t1" svc=w b=latch {
			attributes.svc.work();
			attributes.svc.missing();
			attributes.b.await();
		}
		attributes.svc.outside();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Runner.cfc"), map[string]string{
		"attributes.svc.work":    "",
		"attributes.svc.missing": "method 'missing' not found in Worker",
		"attributes.b.await":     "",
		"attributes.svc.outside": "variable 'attributes.svc' has no component ref",
	})
}

func TestComponentStructChainAfterMethodLookup(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Scope.cfc":  `component {}`,
		"Custom.cfc": `component { Result function filter(fn){} }`,
		"Result.cfc": `component { function finish(){} }`,
		"Page.cfc": `component {function run(fn){
 var scope=new Scope();
 scope.filter(fn).keyArray();
 scope.filter(fn).typo();
 var custom=new Custom();
 custom.filter(fn).finish();
 }}`,
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
		"scope.filter.keyArray": "",
		"scope.filter.typo":     "method 'typo' not found on builtin native.struct",
		"custom.filter.finish":  "",
	})
}
