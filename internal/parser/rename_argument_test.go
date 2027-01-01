package parser

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// renameArgumentText renames the argument x of the first function of src to N.
func renameArgumentText(src string) (string, error) {
	spans := FunctionSpansOf("t.cfc", src)

	plan, err := PlanArgumentRename(src, spans, &spans[0], "x")
	if err != nil {
		return "", err
	}

	for _, r := range slices.Backward(plan.Ranges) {
		src = src[:r[0]] + "N" + src[r[1]:]
	}

	return src, nil
}

func TestPlanArgumentRename(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"its uses", `string function f( required string x = "a", y = x & arguments.x ) { return x & arguments.x & o.x & request.arguments.x & g( x = x ); }`, `string function f( required string N = "a", y = N & arguments.N ) { return N & arguments.N & o.x & request.arguments.x & g( x = N ); }`},
		{"its keys", `function f( x ) { if ( structKeyExists( arguments, "x" ) && arguments.keyExists( 'x' ) && isNull( arguments[ "x" ] ) ) return arguments[ 1 ] + arguments[ "y" ]; }`, `function f( N ) { if ( structKeyExists( arguments, "N" ) && arguments.keyExists( 'N' ) && isNull( arguments[ "N" ] ) ) return arguments[ 1 ] + arguments[ "y" ]; }`},
		{"a name built with it", `function f( x ) { return isDefined( "a.#arguments.x#.b" ) && structKeyExists( a, "b#x#" ); }`, `function f( N ) { return isDefined( "a.#arguments.N#.b" ) && structKeyExists( a, "b#N#" ); }`},
		{"a callback that reads it", `function f( x ) { a.each( function( v ) { b( v, x ); } ); }`, `function f( N ) { a.each( function( v ) { b( v, N ); } ); }`},
		{"its doc comment", "/**\n * @x the x\n * @x.hint h\n * @xy no\n * @param x yes\n * a@x\n */\nfunction f( x ) {}", "/**\n * @N the x\n * @N.hint h\n * @xy no\n * @param N yes\n * a@x\n */\nfunction f( N ) {}"},
		{"what evaluates a string", `function f( x ) { return isDefined( "arguments.x" ) && evaluate( "x" ) & evaluate( a ) & iif( x, de( "x" ), "#x#" ); }`, `function f( N ) { return isDefined( "arguments.x" ) && evaluate( "x" ) & evaluate( a ) & iif( N, de( "x" ), "#N#" ); }`},
		{"one it calls", `function f( x ) { x( 1 ); }`, `function f( N ) { N( 1 ); }`},
		{"tags", `<cffunction name="f"><cfargument name="x" hint="x"><cfargument name="y" default="#arguments.x#"><cfif structKeyExists( arguments, "x" )><cfreturn x + arguments.x></cfif><cfquery name="q">select x from x where x = <cfqueryparam value="#arguments.x#"></cfquery></cffunction>`, `<cffunction name="f"><cfargument name="N" hint="x"><cfargument name="y" default="#arguments.N#"><cfif structKeyExists( arguments, "N" )><cfreturn N + arguments.N></cfif><cfquery name="q">select x from x where x = <cfqueryparam value="#arguments.N#"></cfquery></cffunction>`},
	} {
		src, want := "component {\n"+c.src+"\n}", "component {\n"+c.want+"\n}"
		if strings.HasPrefix(c.src, "<") {
			src, want = "<cfcomponent>"+c.src+"</cfcomponent>", "<cfcomponent>"+c.want+"</cfcomponent>"
		}

		if got, err := renameArgumentText(src); err != nil || got != want {
			t.Errorf("%s: %v\n got %s\nwant %s", c.name, err, got, want)
		}
	}
}

func TestPlanArgumentRenameRefuses(t *testing.T) {
	for _, c := range []struct{ body, why string }{
		{`g( argumentCollection = arguments );`, "whole arguments scope"},
		{`arguments.each( g );`, "whole arguments scope"},
		{`return arguments[ k ];`, "whole arguments scope"},
		{`g( arguments, "x" );`, "whole arguments scope"},
		{`var x = 1;`, "local variable"},
		{`local.x = 1;`, "local variable"},
		{`g( "x" );`, "in a string"},
		{`g( isDefined( a ), "x" );`, "in a string"},
		{`g( function( x ) {} );`, "its own argument"},
		{`g( function() { arguments.x = 1; } );`, "own argument"},
		{`h( 1 ); x( 2 ); } function x() {`, "function of that name"},
		{`queryExecute( "select * from arguments.x", {}, { dbtype : "query" } );`, "query of queries"},
	} {
		if got, err := renameArgumentText("component {\nfunction f( x ) { " + c.body + " }\n}"); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want a refusal with %q\n%s", c.body, err, c.why, got)
		}
	}
}

// An iterator passes a closure's arguments in order, so no caller names them.
func TestRenameTheArgumentOfAnIteratedClosure(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`a.each( function( ¦x, i ) { b( x, x = 1 ); } ); x = 1;`, `a.each( function( N, i ) { b( N, x = 1 ); } ); x = 1;`},
		{`return arrayMap( a, ( x ) => ¦x.id );`, `return arrayMap( a, ( N ) => N.id );`},
		{`return a.filter( x => ¦x.id ).map( x => x.y );`, `return a.filter( N => N.id ).map( x => x.y );`},
		{`b( 1, a.reduce( function( r, x ) { return r + ¦x; }, 0 ) );`, `b( 1, a.reduce( function( r, N ) { return r + N; }, 0 ) );`},
	} {
		got, err := renameLocal(t, "component {\nfunction f() { "+c.src+" }\n}")
		if want := "component {\nfunction f() { " + c.want + " }\n}"; err != nil || got != want {
			t.Errorf("%v\n got %s\nwant %s", err, got, want)
		}
	}

	for _, src := range []string{
		`var g = function( ¦x ) { b( x ); };`,
		`run( function( ¦x ) { b( x ); } );`,
		`a.each( { g : function( ¦x ) { b( x ); } } );`,
	} {
		if got, err := renameLocal(t, "component {\nfunction f() { "+src+" }\n}"); err == nil {
			t.Errorf("renamed: %s", got)
		}
	}
}

func TestCallArguments(t *testing.T) {
	for src, want := range map[string]string{
		`( 1, 2 )`: "[] false true",
		`( a = 1, b : { c = 1 }, "d" = [ e = 1 ])`: "[a b d] false true",
		`( argumentCollection = a, b = 1 )`:        "[b] true true",
		`( a ? b : c, d == 1, e.f )`:               "[] false true",
		`( /* x = */ a = 1 )`:                      "[a] false true",
		`( a = 1`:                                  "[] false false",
		` = 1`:                                     "[] false false",
		``:                                         "[] false false",
	} {
		named, collection, ok := CallArguments(src, 0)

		names := make([]string, 0, len(named))
		for _, a := range named {
			names = append(names, a.Name)

			if src[a.Start:a.End] != a.Name {
				t.Errorf("%s: %s is placed on %q", src, a.Name, src[a.Start:a.End])
			}
		}

		if got := fmt.Sprint(names, collection, ok); got != want {
			t.Errorf("%s: %s, want %s", src, got, want)
		}
	}
}

func TestRenamingAnArgumentBeingTypedDoesNotPanic(*testing.T) {
	const src = "component {\n/**\n * @param x\n */\nfunction f( x, y = arguments.x ) { return structKeyExists( arguments, \"x\" ) && arguments[ \"x\" ] && a.each( ( x ) => x ) && arguments.keyExists( \"x\" ); }\n}"

	for end := range len(src) {
		text := src[:end]
		spans := FunctionSpansOf("t.cfc", text)

		for i := range spans {
			_, _ = PlanArgumentRename(text, spans, &spans[i], "x")
		}

		_, _ = PlanLocalRename(text, spans, end)
		_, _, _ = CallArguments(text, end/2)
	}
}
