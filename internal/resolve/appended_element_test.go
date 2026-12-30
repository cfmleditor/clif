package resolve

import "testing"

// An array a function starts empty and fills itself holds what it appends.
func TestAnArrayHoldsWhatTheFunctionAppendsToIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc":  "component { }",
		"Order.cfc": "component { }",
		"Page.cfc": `component {
	function run( any q ){
		var a = [];
		for ( var n in q ) { arrayAppend( a, new User( n ) ); }
		for ( var u in a ) { u.looped(); }
		a[ 1 ].indexed();
		local.b = arrayNew( 1 );
		var made = new User();
		local.b.append( made );
		for ( var v in local.b ) { v.member(); }
	}
	function both( any q ){
		var c = [];
		c.append( new User() );
		c.append( new Order() );
		for ( var w in c ) { w.either(); }
	}
	function unknown( any q ){
		var d = [];
		d.append( new User() );
		d.append( q );
		for ( var x in d ) { x.untyped(); }
	}
	function handedOn( any q ){
		var e = [];
		e.append( new User() );
		fill( e );
		for ( var y in e ) { y.filled(); }
	}
	function merged( any q ){
		var f = [];
		arrayAppend( f, new User() );
		arrayAppend( f, q, true );
		for ( var z in f ) { z.merged(); }
	}
	function round(){
		var g = [];
		var h = [];
		g.append( h[ 1 ] );
		h.append( g[ 1 ] );
		for ( var i in g ) { i.round(); }
	}
}`,
		"Tags.cfc": `<cfcomponent><cffunction name="run">
<cfset var list = arrayNew(1)>
<cfset arrayAppend( list, createObject( "component", "User" ) )>
<cfloop array="#list#" index="local.one"><cfset local.one.tagged()></cfloop>
</cffunction></cfcomponent>`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Page.cfc")
	expectReasons(t, got, map[string]string{
		"u.looped":    "method 'looped' not found in User",
		"a[].indexed": "method 'indexed' not found in User",
		"v.member":    "method 'member' not found in User",
		"x.untyped":   "variable 'x' has no component ref",
		"y.filled":    "variable 'y' has no component ref",
		"z.merged":    "variable 'z' has no component ref",
		"i.round":     "variable 'i' has no component ref",
	})

	if got["w.either"] == "" || got["w.either"] == "variable 'w' has no component ref" {
		t.Errorf("w.either: %q, want it checked on both components", got["w.either"])
	}

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Tags.cfc"), map[string]string{
		"local.one.tagged": "method 'tagged' not found in User",
	})
}
