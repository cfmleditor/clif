package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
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

// CFML allows a space between a function's name and its parenthesis, and CFScript
// a statement with no semicolon. Neither changes what a value holds.
func TestAValueIsTheSameHoweverItIsWritten(t *testing.T) {
	bodies := map[string]string{
		"tag": `<cfcomponent>
<cffunction name="made"><cfset var b = createObject( "component", "Bean" )><cfreturn b></cffunction>
<cffunction name="straight"><cfreturn createObject( "component", "Bean" )></cffunction>
</cfcomponent>`,
		"tag, spaced": `<cfcomponent>
<cffunction name="made"><cfset var b = createObject ( "component", "Bean" )><cfreturn b></cffunction>
<cffunction name="straight"><cfreturn createObject ( "component", "Bean" )></cffunction>
</cfcomponent>`,
		"script": `component {
function made(){ var b = createObject( "component", "Bean" ); return b; }
function straight(){ return createObject( "component", "Bean" ); }
}`,
		"script, spaced": `component {
function made (){ var b = createObject ( "component", "Bean" ); return b; }
function straight (){ return createObject ( "component", "Bean" ); }
}`,
		"no semicolons": `component {
function made(){
	var b = createObject( "component", "Bean" )
	return b
}
function straight(){
	return createObject( "component", "Bean" )
}
}`,
		"an empty return": `<cfcomponent>
<cffunction name="made"><cfset var b = createObject( "component", "Bean" )><cfif x><cfreturn></cfif><cfreturn b></cffunction>
<cffunction name="straight"><cfif x><cfreturn /></cfif><cfif y><cfreturn/></cfif><cfreturn createObject( "component", "Bean" )></cffunction>
</cfcomponent>`,
		"an empty script return": `component {
function made(){ var b = createObject( "component", "Bean" ); if ( x ) { return; } return b; }
function straight(){ if ( x ) return; return createObject( "component", "Bean" ); }
}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Bean.cfc": `component { function go(){} }`,
				"Svc.cfc":  body,
				"page.cfm": `<cfset svc = new Svc()><cfset a = svc.made()><cfset b = svc.straight()><cfset a.go()><cfset a.nopeA()><cfset b.nopeB()>`,
			})

			expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
				"a.go":    "",
				"a.nopeA": "method 'nopeA' not found in Bean",
				"b.nopeB": "method 'nopeB' not found in Bean",
			})
		})
	}
}

// What init() stores is the argument its callers pass, with a comment after
// the statement, without a semicolon, and over two lines.
func TestAConstructorArgumentIsStoredHoweverItIsWritten(t *testing.T) {
	for _, stored := range []string{
		"variables.helpers = arguments.helpers;",
		"variables.helpers = arguments.helpers; // kept",
		"/* kept */ variables.helpers = arguments.helpers;",
		"variables.helpers = arguments.helpers",
		"variables.helpers =\n\t\targuments.helpers;",
		"variables.helpers = /* the */ arguments.helpers;",
		"setHelpers( arguments.helpers ); // kept",
		"this.setHelpers(\n\t\targuments.helpers\n\t)",
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Helpers.cfc": `component { function go(){} }`,
			"Cli.cfc": "component accessors=true {\nproperty name=\"helpers\";\nfunction init( required helpers ){\n\t" + stored + "\n\treturn this;\n}\n" +
				"function run(){ variables.helpers.go(); variables.helpers.nope(); }\n}",
			"Use.cfc": `component { function f(){ return new Cli( new Helpers() ); } }`,
		})

		got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Cli.cfc")
		if got["variables.helpers.nope"] != "method 'nope' not found in Helpers" {
			t.Errorf("%q: %q", stored, got["variables.helpers.nope"])
		}
	}
}

// A value of init()'s that is only made from the argument is not the argument.
func TestAConstructorArgumentIsStoredWhole(t *testing.T) {
	for _, stored := range []string{
		"variables.helpers = arguments.helpers.inner;",
		"variables.helpers = wrap( arguments.helpers );",
		"variables.helpers = arguments.helpers ?: other;",
		"setHelpers( arguments.helpers, 1 );",
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Helpers.cfc": `component { function go(){} }`,
			"Cli.cfc": "component accessors=true {\nproperty name=\"helpers\";\nfunction init( required helpers ){\n\t" + stored + "\n\treturn this;\n}\n" +
				"function run(){ variables.helpers.nope(); }\n}",
			"Use.cfc": `component { function f(){ return new Cli( new Helpers() ); } }`,
		})

		if got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Cli.cfc")["variables.helpers.nope"]; got == "method 'nope' not found in Helpers" {
			t.Errorf("%q: typed as the argument", stored)
		}
	}
}

// An application variable's value ends where its statement does, with no
// semicolon in the file or one only further on.
func TestAStartupValueEndsWithItsLine(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Application.cfc": `component { function onApplicationStart(){ include "start.cfm"; } }`,
		"start.cfm": "<cfscript>\napplication.config = new Config()\napplication.manager = application.config.getManager()\nlog( 1 )\n" +
			"application.other = [ 1 ];\napplication.last = application.config.getManager()\n</cfscript>",
		"Config.cfc":  `component { function getManager(){ return new Manager() } }`,
		"Manager.cfc": `component { function go(){} }`,
		"page.cfm":    `<cfset application.manager.nope()><cfset application.last.nope()>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
		"application.manager.nope": "method 'nope' not found in Manager",
		"application.last.nope":    "method 'nope' not found in Manager",
	})
}

// A page's own variable, and a mock, with a space before the parenthesis.
func TestASpacedCallIsTheCall(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Bean.cfc": `component { function go(){} function init(){ return this; } }`,
		"Svc.cfc":  `component { function made(){ return getMockBox ().createMock ( "Bean" ); } }`,
		"page.cfm": `<cfset request.e = createObject ( "component", "Bean" )><cfset request.e.nope()>
<cfset variables.svc = new Svc()><cfset variables.m = variables.svc.made()><cfset variables.m.anything()>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
		"request.e.nope":       "method 'nope' not found in Bean",
		"variables.m.anything": "method 'anything' not found in Bean",
	})
}

func TestStatementEnds(t *testing.T) {
	for in, want := range map[string]int{
		"a = 1; b = 2":              3,
		"a = 1\nb = 2":              3,
		"a = f( 1 )\nb = 2":         6,
		"a = f( 1 )\n.g()\nb":       10,
		"a = b\nand c\nd":           5,
		"a = b +\nc\nd":             5,
		"if ( x )\ny = 1\nz":        7,
		"for ( x in y )\nz = 1 }":   9,
		"s.if( x )\ny = 1":          6,
		"return\nx\ny":              2,
		"catch ( any e )\nlog( 1 )": 9,
	} {
		tokens := significantTokens(in)

		got := 1
		for !statementEnds(tokens, got) {
			got++
		}

		if got != want {
			t.Errorf("%q: ends at token %d, want %d", in, got, want)
		}
	}
}

func TestABlockThatExitsNeedsNoSemicolons(t *testing.T) {
	for in, want := range map[string]bool{
		"log( 1 )\nreturn\n}":     true,
		"log( 1 ); return; }":     true,
		"x = 1\nthrow( 'no' )\n}": true,
		"if ( x )\nreturn\n}":     false,
		"if ( x )\nreturn; }":     false,
	} {
		if _, got := blockExits(parser.NewScriptScanner(in)); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

// A function's last `return x` ends at the function's brace with no semicolon,
// and what the array it built holds is still known.
func TestABuiltArrayNeedsNoSemicolons(t *testing.T) {
	for _, semi := range []string{";", ""} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Acc.cfc": `component { function name(){} }`,
			"Cfg.cfc": strings.ReplaceAll(`component {
	function all(){
		var out = [];
		for ( var n in x ) {
			arrayAppend( out, new Acc( n ) );
		}
		return out;
	}
	function one(){
		for ( var acc in all() ) {
			acc.nope();
		}
	}
}`, ";", semi),
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Cfg.cfc"), map[string]string{"acc.nope": "method 'nope' not found in Acc"})
	}
}

func TestReturnExprEndsWithItsStatement(t *testing.T) {
	for in, want := range map[string]int{
		"x; }":               1,
		"x }":                1,
		"x\n}":               1,
		"x\ny = 1":           1,
		"x\n.y()\n}":         5,
		"{ a: 1 }\n}":        5,
		"variables.x\n}\n }": 3,
	} {
		tokens := significantTokens(in)
		if got := len(returnExpr(tokens, 0, len(tokens))); got != want {
			t.Errorf("%q: %d tokens, want %d", in, got, want)
		}
	}
}

// A line starting with `.` or an operator goes on with the statement.
func TestAStatementGoesOnOverALineBreak(t *testing.T) {
	for in, want := range map[string]int{
		"a = b\n.c()\nd = 1":  7,
		"a = b\nand c\nd = 1": 5,
		"a = b\nd = 1":        3,
		"a = b; d = 1":        4,
	} {
		if got := skipSimpleStmt(significantTokens(in), 0); got != want {
			t.Errorf("skipSimpleStmt(%q) = %d, want %d", in, got, want)
		}
	}
}
