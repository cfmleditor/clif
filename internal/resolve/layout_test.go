package resolve

import (
	"strings"
	"testing"
)

// What a loop's variable holds does not depend on whether the loop is written
// with braces.
func TestALoopWithoutBracesTypesItsVariable(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Item.cfc": `component { function go(){} }`,
		"Page.cfc": `component {
function f(){
	var list = [ new Item(), new Item() ];
	for ( var a in list ) use( a.go(), a.nopeA() );
	for ( var b in list )
		if ( x ) { b.nopeB(); } else { b.nopeC(); }
	for ( var c in list ) c.go();
	d = { e : 1 };
	c2.nopeD();
}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
		"a.go":     "",
		"a.nopeA":  "method 'nopeA' not found in Item",
		"b.nopeB":  "method 'nopeB' not found in Item",
		"b.nopeC":  "method 'nopeC' not found in Item",
		"c.go":     "",
		"c2.nopeD": "variable 'c2' has no component ref",
	})
}

// A chain is the same broken over lines.
func TestAStartupChainIsReadOverLines(t *testing.T) {
	for _, chain := range []string{
		"application.config.getManager( 1, \"a . b\" )",
		"application.config\n\t\t\t.getManager()",
		"application\n.config\n.getManager\n( 1 )",
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Application.cfc": "component { function onApplicationStart(){\n application.config = new Config();\n application.manager = " + chain + ";\n} }",
			"Config.cfc":      `component { function getManager(){ return new Manager(); } }`,
			"Manager.cfc":     `component { function go(){} }`,
			"page.cfm":        `<cfset application.manager.go()><cfset application.manager.nope()>`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
			"application.manager.go":   "",
			"application.manager.nope": "method 'nope' not found in Manager",
		})
	}
}

func TestJoinedChain(t *testing.T) {
	for in, want := range map[string]string{
		"a.b()":                         "a.b()",
		"a\n\t.b ( x . y )\n . c()":     "a.b( x . y ).c()",
		"new a.B()\n.init()":            "new a.B().init()",
		`"x . y" & a`:                   `"x . y" & a`,
		"createObject( 'a . b' ) .go()": "createObject( 'a . b' ).go()",
	} {
		if got := joinedChain(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestCallChainReadsOverLines(t *testing.T) {
	receiver, calls, ok := callChain("svc\n\t.list(\n\ta = 1\n)\n\t.first()")
	if !ok || receiver != "svc" || len(calls) != 2 || calls[0].name != "list" || strings.TrimSpace(calls[0].args) != "a = 1" || calls[1].name != "first" {
		t.Errorf("%q %+v %v", receiver, calls, ok)
	}
}

// The index reads an Application.cfc on its own, where `a.b()` could only be
// guessed to give a's component; the guess was believed.
func TestAnApplicationVariableHoldsWhatTheCallReturns(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Application.cfc": `component { function onApplicationStart(){
	application.config = new Config();
	application.manager = application.config.getManager();
	application.count = application.config.getCount();
	application.same = application.config.fluent();
} }`,
		"Config.cfc":  `component { function getManager(){ return new Manager(); } function getCount(){ return variables.x; } function fluent(){ return this; } }`,
		"Manager.cfc": `component { function go(){} }`,
		"page.cfm":    `<cfset application.manager.go()><cfset application.manager.nope()><cfset application.count.a()><cfset application.same.fluent()>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
		"application.manager.go":   "",
		"application.manager.nope": "method 'nope' not found in Manager",
		"application.count.a":      "variable 'application.count' has no component ref",
		"application.same.fluent":  "",
	})
}

// A chain in a <cfset> whose receiver is followed by a line break.
func TestATagChainIsReadWithItsReceiverOnALineOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Svc.cfc":  `component { any function getItem(){ return variables.items[ 1 ]; } }`,
		"Item.cfc": `component { function self(){ return this; } function go(){} }`,
		"page.cfm": "<cfset variables.svc = new Svc()>\n<cffunction name=\"f\">\n<cfset var a = \"\">\n<cfset a = variables.svc\n\t.getItem( 1 )\n\t.self()>\n<cfset a.go()>\n</cffunction>\n",
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
		"variables.svc.getItem": "",
		"a.go":                  "",
	})
}

// What a handler assigns over several lines is what its view is given.
func TestAViewReadsAMemberAssignedOverLines(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Item.cfc":   `component persistent="true" { function getName(){} }`,
		"models/Holder.cfc": `component persistent="true" { property name="items" fieldtype="one-to-many" cfc="Item"; }`,
		"admin/handlers/things.cfc": `component {
function index( event, rc, prc ){
	var holder = new models.Holder();
	prc.items = holder
		.getItems(
			a = 1
		);
	event.setView( "things/index" );
}
}`,
		"admin/views/things/index.cfm": `<cfloop array="#prc.items#" index="item"><cfoutput>#item.getName()# #item.nope()#</cfoutput></cfloop>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "admin/views/things/index.cfm"), map[string]string{
		"item.getName": "",
		"item.nope":    "method 'nope' not found in Item",
	})
}

// The slash that closes a <cfset> is not part of the value it sets.
func TestAListKeptInAFieldIsTheListWithATagsClosingSlash(t *testing.T) {
	for _, end := range []string{">", " />", "/>"} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Item.cfc": `component { function go(){} }`,
			"Svc.cfc": `<cfcomponent><cffunction name="getItem"><cfreturn createObject("component","Item") /></cffunction>
<cffunction name="getAll" returntype="array">
<cfset var list = arrayNew(1) /><cfset var b = "" />
<cfif arguments.useCache><cfreturn variables.c /></cfif>
<cfloop from="1" to="3" index="s"><cfset b = getItem() /><cfset arrayAppend(list,b) /></cfloop>
<cfset variables.c = list` + end + `
<cfreturn list />
</cffunction></cfcomponent>`,
			"page.cfm": `<cfset v = new Svc()><cfset xs = v.getAll()>
<cfloop from="1" to="3" index="i"><cfset x = xs[ i ]><cfset x.go()><cfset x.nope()></cfloop>`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
			"x.go":   "",
			"x.nope": "method 'nope' not found in Item",
		})
	}
}
