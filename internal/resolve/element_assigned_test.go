package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestAnElementIsWhatItWasWrittenUnderTheSameKey: `pages[ i ] = f()` then
// `pages[ i ].m()` is a call on what f returns, as it would be on a plain
// variable. Read under another key, it is what every write puts in the
// struct; writes that disagree leave it untyped. A
// component path computed at run time and a Java object are dynamic.
func TestAnElementIsWhatItWasWrittenUnderTheSameKey(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Worker.cfc":   `component { function acquire(){} function acquireOther(){} function acquireKey(){} function acquireRebound(){} function acquireBranch(){} function acquireTag(){} }`,
		"models/Template.cfc": `component { function importPage(){} }`,
		"doc.cfc":             `component { models.Template function createTemplate(){ return new models.Template(); } }`,
		"svc/Script.cfc": `component {
	function makeWorker() { return new models.Worker(); }
	function loopPages() {
		var pages = [];
		for ( var i = 1; i <= 3; i++ ) {
			pages[ i ] = document.createTemplate();
			pages[ i ].importPage();
			pages[ i ].noSuchPageMethod();
		}
	}
	function keyed( name ) {
		var cache = {};
		cache[ name ] = makeWorker();
		cache[name].acquire();
		cache[ "other" ].acquireOther();
		cache[ name & "x" ].acquireKey();
	}
	function rebound( name ) {
		var held = {};
		held[ name ] = makeWorker();
		name = "changed";
		held[ name ].acquireRebound();
	}
	function branches( name, flag ) {
		var held = {};
		if ( flag ) {
			held[ name ] = makeWorker();
		} else {
			held[ name ] = {};
		}
		held[ name ].acquireBranch();
	}
	function computedPath( name ) {
		var k = {};
		k[ name ] = createObject( "component", "#request.mapping#Kernel" ).init();
		k[ name ].shutdown();
	}
}`,
		"svc/Tags.cfc": `<cfcomponent>
<cffunction name="getRun"><cfreturn createObject("component", "models.Worker")></cffunction>
<cffunction name="update">
	<cfargument name="runName" type="string">
	<cfset var run = StructNew()>
	<cfset run[ARGUMENTS.runName] = getRun()>
	<cfset run[ARGUMENTS.runName].acquireTag()>
	<cfset var patternKey = "p" & ARGUMENTS.runName>
	<cfset SERVER[patternKey] = createObject("java", "java.util.regex.Pattern").compile("x")>
	<cfset SERVER[patternKey].matcher("y")>
</cffunction>
</cfcomponent>`,
	})

	r := func() *Resolver {
		return &Resolver{Resolvers: []parser.Resolver{{Match: `^document(?:\(\))?$`, Resolve: "doc", Prefix: "document"}}}
	}

	got := reasonsWith(t, r(), dir, "svc/Script.cfc")

	expectReasons(t, got, map[string]string{
		"pages[].importPage": "",
		"cache[].acquire":    "",
		"k[].shutdown":       "",
	})

	if !strings.Contains(got["pages[].noSuchPageMethod"], "method 'noSuchPageMethod' not found") {
		t.Errorf("pages[].noSuchPageMethod: %q, want it checked against the template the element holds", got["pages[].noSuchPageMethod"])
	}

	// Under another key, the struct still holds only what was put in it.
	for _, k := range []string{"cache[].acquireOther", "cache[].acquireKey", "held[].acquireRebound"} {
		if reason, called := got[k]; reason != "" || !called {
			t.Errorf("%s: %q, want it found on the one component the struct holds", k, reason)
		}
	}

	if k := "held[].acquireBranch"; !strings.Contains(got[k], "has no component ref") {
		t.Errorf("%s: %q, want it left untyped", k, got[k])
	}

	expectReasons(t, reasonsWith(t, r(), dir, "svc/Tags.cfc"), map[string]string{
		"run[ARGUMENTS.runName].acquireTag": "",
		"SERVER[patternKey].matcher":        "",
	})
}

// TestAnArgumentForwardedFromAComputedKeyIsTypedByItsMembers: an untyped
// argument one caller passes on from its own untyped argument is typed by that
// caller's callers in turn. Those pass an element under a computed key,
// `request[ "sect" & which & "Table" ]`, which holds what every member of
// request the key can name is written in the file; when the members disagree,
// the argument stays untyped. An element written under the same key in the
// caller passes what it was written.
func TestAnArgumentForwardedFromAComputedKeyIsTypedByItsMembers(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Table.cfc": `component { function addTableRow(){} }`,
		"models/Panel.cfc": `component { function addPanelRow(){} }`,
		"page.cfm": `<cffunction name="addRow" output="false" returntype="void">
	<cfargument name="table" required="true" type="any">
	<cfset ARGUMENTS.table.addTableRow()>
</cffunction>
<cffunction name="addFullRow" output="false" returntype="void">
	<cfargument name="table" required="true" type="any">
	<cfset addRow(table=ARGUMENTS.table)>
</cffunction>
<cffunction name="addFromCache" output="false" returntype="void">
	<cfargument name="name" type="string">
	<cfset var held = {}>
	<cfset held[ARGUMENTS.name] = new models.Table()>
	<cfset addRow(table=held[ARGUMENTS.name])>
</cffunction>
<cffunction name="addBox" output="false" returntype="void">
	<cfargument name="box" required="true" type="any">
	<cfset ARGUMENTS.box.addPanelRow()>
</cffunction>
<cfscript>
	REQUEST.sectHeadTable = new models.Table();
	REQUEST.sectFootTable = new models.Table();
	t = new models.Table();
	addRow(table=t);
	addFullRow(table=REQUEST['sect' & which & 'Table']);

	REQUEST.boxLeftPanel = new models.Panel();
	REQUEST.boxRightPanel = new models.Table();
	addBox(box=REQUEST['box' & side & 'Panel']);
</cfscript>`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "page.cfm")

	expectReasons(t, got, map[string]string{"ARGUMENTS.table.addTableRow": ""})

	if !strings.Contains(got["ARGUMENTS.box.addPanelRow"], "has no component ref") {
		t.Errorf("ARGUMENTS.box.addPanelRow: %q, want it untyped: the members its key can name disagree", got["ARGUMENTS.box.addPanelRow"])
	}
}

func TestKeyPieces(t *testing.T) {
	for key, want := range map[string]string{
		`'objGroupSect' & objSection & 'Table'`: "objGroupSect|Table",
		`"a" & x`:                               "a|",
		`"a" & x & "b" & y & "c"`:               "a|b|c",
		`"a" & "b" & x`:                         "ab|",
		`x & "Table"`:                           "",
		`"a" & "b"`:                             "",
		`"a#x#" & y`:                            "",
		`name`:                                  "",
	} {
		pieces, ok := keyPieces(key)
		if g := strings.Join(pieces, "|"); g != want || ok != (want != "") {
			t.Errorf("keyPieces(%s) = %q, %v; want %q", key, g, ok, want)
		}
	}

	for _, c := range []struct {
		name   string
		pieces []string
		want   bool
	}{
		{"objGroupSectOutlineTable", []string{"objGroupSect", "Table"}, true},
		{"OBJGROUPSECTTABLE", []string{"objGroupSect", "Table"}, true},
		{"objGroupSectOutline", []string{"objGroupSect", "Table"}, false},
		{"rowTable", []string{"rowTable", "Table"}, false},
		{"aXbYc", []string{"a", "b", "c"}, true},
		{"aXcYb", []string{"a", "b", "c"}, false},
	} {
		if got := wildMatch(c.name, c.pieces); got != c.want {
			t.Errorf("wildMatch(%s, %v) = %v, want %v", c.name, c.pieces, got, c.want)
		}
	}
}
