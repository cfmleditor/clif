package parser

import (
	"strings"
	"testing"
)

// The assignment marked § is for other code when something outside its function
// or callback reads the variable without setting it.
func TestReadElsewhere(t *testing.T) {
	for src, want := range map[string]bool{
		`component { function setup() { §x = 1; log( x ); } function test() { return x; } }`:                                  true,
		`component { function setup() { §x = 1; log( x ); } function test() { return variables.x; } }`:                        true,
		`component { function setup() { §x = 1; log( x ); } function test() { x = 2; return x; } }`:                           false,
		`component { function setup() { §x = 1; log( x ); } function test() { for ( x in y ) { log( x ); } } }`:               false,
		`component { function setup() { §x = 1; log( x ); } function test() { try { a(); } catch ( any x ) { log( x ); } } }`: false,
		`component { function setup() { §x = 1; log( x ); } function test() { query name="x" {} log( x ); } }`:                false,
		`component { function setup() { §x = 1; log( x ); } function test() { log( y.x ); log( x = 1 ); } }`:                  false,
		`component { function setup() { §x = 1; if ( x == 1 ) { log( x ); } } }`:                                              false,

		`component { function run() { beforeEach( function() { §x = 1; log( x ); } ); it( "a", function() { log( x ); } ); } }`:                                              true,
		`component { function run() { beforeEach( () => { §x = 1; log( x ); } ); it( "a", () => { log( x ); } ); } }`:                                                        true,
		`component { function run() { beforeEach( () => { §x = 1; log( x ); } ); log( x ); } }`:                                                                              true,
		`component { function run() { x = 0; beforeEach( () => { §x = 1; log( x ); } ); it( "a", () => log( x ) ); } }`:                                                      true,
		`component { function run() { it( "a", () => { §x = 1; log( x ); } ); it( "b", () => { x = 2; log( x ); } ); } }`:                                                    false,
		`component { function run() { it( "a", () => { §x = 1; list.each( () => { log( x ); } ); } ); } }`:                                                                   false,
		`component { function run() { §x = 1; list.each( () => { log( x ); } ); } }`:                                                                                         false,
		`<cfcomponent><cffunction name="a"><cfset §x = 1><cfreturn x></cffunction><cffunction name="b"><cfreturn x></cffunction></cfcomponent>`:                              true,
		`<cfcomponent><cffunction name="a"><cfset §x = 1><cfreturn x></cffunction><cffunction name="b"><cfquery name="x">a</cfquery><cfreturn x></cffunction></cfcomponent>`: false,
	} {
		at := strings.Index(src, "§")
		code := strings.Replace(src, "§", "", 1)
		spans := Parse("file:///A.cfc", code).FunctionSpans()

		var fn *FunctionSpan

		for i := range spans {
			if at > spans[i].Start && at < spans[i].End {
				fn = &spans[i]
			}
		}

		if got := ReadElsewhere(code, VarOccurrence{Start: at, End: at + 1}, fn, spans, nil); got != want {
			t.Errorf("%s: %v, want %v", src, got, want)
		}
	}
}
