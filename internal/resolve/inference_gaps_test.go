package resolve

import "testing"

func inferenceGapComponents(page string) map[string]string {
	return map[string]string{
		"Other.cfc":   `component { function ok(){} Product function next( n ){ return new Product(); } }`,
		"Product.cfc": `component { function prod(){} }`,
		"CustomCollection.cfc": `component {
			Product function map( fn ) { return new Product(); }
			Product function reduce( fn, init ) { return new Product(); }
		}`,
		"Page.cfc": page,
	}
}

// Gap 4: negative isInstanceOf early-exit and else-branch guards.
func TestNegativeInstanceOfEarlyExitGuard(t *testing.T) {
	const (
		notOther = "method 'missing' not found in Other"
		unknown  = "variable 'v' has no component ref"
	)

	for name, tc := range map[string]struct {
		body string
		want map[string]string
	}{
		"script return no braces": {
			`if ( !isInstanceOf( v, "Other" ) ) return; v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script return braced": {
			`if ( !isInstanceOf( v, "Other" ) ) { return; } v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script not keyword throw": {
			`if ( not isInstanceOf( v, "Other" ) ) { throw( "bad" ); } v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script equals false": {
			`if ( isInstanceOf( v, "Other" ) == false ) return; v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script disjunction exits": {
			`if ( !isInstanceOf( v, "Other" ) || flag ) { return; } v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script closure inside exiting then does not spoil post-if": {
			`if ( !isInstanceOf( v, "Other" ) ) { log( function(){} ); return; } v.ok(); v.missing();`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script conjunction does not prove": {
			`if ( !isInstanceOf( v, "Other" ) && flag ) { return; } v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script conditional return inside then does not prove": {
			`if ( !isInstanceOf( v, "Other" ) ) { if ( flag ) return; } v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script condition tail escape does not prove": {
			`if ( !isInstanceOf( v, "Other" ) || mutate( v ) ) return; v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script else if does not prove": {
			`if ( flag ) { a = 1; } else if ( !isInstanceOf( v, "Other" ) ) { return; } v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script inner block does not leak": {
			`if ( flag ) { if ( !isInstanceOf( v, "Other" ) ) return; v.ok(); } v.missing();`,
			map[string]string{"v.ok": "", "v.missing": unknown},
		},
		"script switch case does not leak": {
			`switch ( flag ) { case 1: if ( !isInstanceOf( v, "Other" ) ) return; v.ok(); case 2: v.missing(); }`,
			map[string]string{"v.ok": "", "v.missing": unknown},
		},
		"script reassigned after guard": {
			`if ( !isInstanceOf( v, "Other" ) ) return; v = flag; v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script non-exiting if does not prove": {
			`if ( !isInstanceOf( v, "Other" ) ) { a = 1; } v.ok();`,
			map[string]string{"v.ok": unknown},
		},
		"script non-exiting if with else proves else": {
			`if ( !isInstanceOf( v, "Other" ) ) { a = 1; } else { v.ok(); v.missing(); }`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"script loop continue": {
			`for ( var i = 1; i <= 2; i++ ) { if ( !isInstanceOf( v, "Other" ) ) continue; v.ok(); v.missing(); }`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("component {\n\tfunction f( v, flag ) {\n\t\t"+tc.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), tc.want)
		})
	}
}

func TestNegativeInstanceOfTagEarlyExitGuard(t *testing.T) {
	const (
		notOther = "method 'missing' not found in Other"
		unknown  = "variable 'v' has no component ref"
	)

	for name, tc := range map[string]struct {
		body string
		want map[string]string
	}{
		"tag cfreturn": {
			`<cfif not isInstanceOf( v, "Other" )><cfreturn></cfif><cfset v.ok()><cfset v.missing()>`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"tag cfthrow": {
			`<cfif !isInstanceOf( v, "Other" )><cfthrow message="bad"></cfif><cfset v.ok()><cfset v.missing()>`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"tag cfelse": {
			`<cfif not isInstanceOf( v, "Other" )><cfset a = 1><cfelse><cfset v.ok()><cfset v.missing()></cfif>`,
			map[string]string{"v.ok": "", "v.missing": notOther},
		},
		"tag non-exiting": {
			`<cfif not isInstanceOf( v, "Other" )><cfset a = 1></cfif><cfset v.ok()>`,
			map[string]string{"v.ok": unknown},
		},
		"tag inner cfif does not leak": {
			`<cfif flag><cfif not isInstanceOf( v, "Other" )><cfreturn></cfif><cfset v.ok()></cfif><cfset v.missing()>`,
			map[string]string{"v.ok": "", "v.missing": unknown},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("<cfcomponent>\n<cffunction name=\"f\">\n<cfargument name=\"v\"><cfargument name=\"flag\">\n"+tc.body+"\n</cffunction>\n</cfcomponent>"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), tc.want)
		})
	}
}

// Gap 3: elements after filter() (including local and inline array literals).
func TestArrayLiteralAndFilterElements(t *testing.T) {
	const notOther = "method 'missing' not found in Other"

	for name, tc := range map[string]struct {
		body string
		want map[string]string
	}{
		"array literal filter each": {
			`var list = [ new Other() ]; list.filter( function( x ){ return true; } ).each( function( y ){ y.ok(); y.missing(); } );`,
			map[string]string{"y.ok": "", "y.missing": notOther},
		},
		"array literal filter identifier callback each": {
			`var list = [ new Other() ]; list.filter( f ).each( function( y ){ y.ok(); y.missing(); } );`,
			map[string]string{"y.ok": "", "y.missing": notOther},
		},
		"inline array literal filter each": {
			`[ new Other() ].filter( f ).each( function( y ){ y.ok(); y.missing(); } );`,
			map[string]string{"y.ok": "", "y.missing": notOther},
		},
		"inline array literal indexed call": {
			`[ new Other() ][ 1 ].ok(); [ new Other() ][ 1 ].missing();`,
			map[string]string{"ok": "", "missing": notOther},
		},
		"array literal indexed read": {
			`var list = [ new Other(), new Other() ]; var y = list[ 1 ]; y.ok(); y.missing();`,
			map[string]string{"y.ok": "", "y.missing": notOther},
		},
		"array literal createObject": {
			`var list = [ createObject( "component", "Other" ) ]; list.filter( f ).each( function( y ){ y.ok(); y.missing(); } );`,
			map[string]string{"y.ok": "", "y.missing": notOther},
		},
		"array literal union of two components": {
			`var list = [ new Other(), new Product() ]; list.filter( f ).each( function( y ){ y.ok(); y.prod(); y.missing(); } );`,
			map[string]string{"y.ok": "", "y.prod": "", "y.missing": "method 'missing' not found in Other|Product"},
		},
		"mutated array literal stays unknown": {
			`var list = [ new Other() ]; list.append( f ); list.filter( f ).each( function( y ){ y.ok(); } );`,
			map[string]string{"y.ok": "variable 'y' has no component ref"},
		},
		"heterogeneous array literal stays unknown": {
			`var list = [ new Other(), 1 ]; list.filter( f ).each( function( y ){ y.ok(); } );`,
			map[string]string{"y.ok": "variable 'y' has no component ref"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("component {\n\tfunction run( f ) {\n\t\t"+tc.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), tc.want)
		})
	}
}

// Gap 1: what map() returns.
func TestMapReturnElementInference(t *testing.T) {
	const notOther = "method 'missing' not found in Other"

	for name, tc := range map[string]struct {
		body string
		want map[string]string
	}{
		"direct array literal map indexed call": {
			`[ 1 ].map( function( n ){ return new Other(); } )[ 1 ].ok(); [ 1 ].map( function( n ){ return new Other(); } )[ 1 ].missing();`,
			map[string]string{"ok": "", "missing": notOther},
		},
		"assigned map indexed and iterated": {
			`var mapped = [ 1 ].map( function( n ){ return new Other(); } ); var a = mapped[ 1 ]; a.ok(); a.missing(); mapped.each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"a.ok": "", "a.missing": notOther, "b.ok": "", "b.missing": notOther},
		},
		"assigned map expression arrow": {
			`var mapped = list.map( ( n ) => new Other() ); mapped.each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"assigned map bare-param arrow": {
			`var mapped = list.map( n => new Other() ); mapped.each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"assigned map braced arrow": {
			`var mapped = list.map( ( n ) => { return new Other(); } ); mapped.each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"chained map each": {
			`list.map( function( n ){ return new Other(); } ).each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"for-in over map": {
			`for ( var b in list.map( ( n ) => new Other() ) ) { b.ok(); b.missing(); }`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"named callback function": {
			`list.map( makeOther ).each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"global arrayMap": {
			`var mapped = arrayMap( list, function( n ){ return new Other(); } ); mapped.each( function( b ){ b.ok(); b.missing(); } );`,
			map[string]string{"b.ok": "", "b.missing": notOther},
		},
		"custom component map is not overridden": {
			`var c = new CustomCollection(); var r = c.map( ( n ) => new Other() ); r.prod(); r.ok();`,
			map[string]string{"r.prod": "", "r.ok": "method 'ok' not found in Product"},
		},
		"map returning unknown stays unknown": {
			`var mapped = list.map( function( n ){ return unknownVal; } ); mapped.each( function( b ){ b.ok(); } );`,
			map[string]string{"b.ok": "variable 'b' has no component ref"},
		},
		"map returning mixed unknown branch stays unknown": {
			`var mapped = list.map( function( n ){ if ( n ) return new Other(); return unknownVal; } ); mapped.each( function( b ){ b.ok(); } );`,
			map[string]string{"b.ok": "variable 'b' has no component ref"},
		},
		"map with non-exhaustive conditional return stays unknown": {
			`var mapped = list.map( function( n ){ if ( n ) return new Other(); } ); mapped.each( function( b ){ b.ok(); } );`,
			map[string]string{"b.ok": "variable 'b' has no component ref"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("component {\n\tOther function makeOther( n ) { return new Other(); }\n\tfunction run( list, unknownVal ) {\n\t\t"+tc.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), tc.want)
		})
	}
}

// Gap 2: what reduce() returns (the initial value's component) and callback parameters.
func TestReduceReturnComponentInference(t *testing.T) {
	const (
		notOther   = "method 'missing' not found in Other"
		notProduct = "method 'missing' not found in Product"
		notEither  = "method 'missing' not found in Other|Product"
		unknown    = "variable 'res' has no component ref"
	)

	for name, tc := range map[string]struct {
		body string
		want map[string]string
	}{
		"assigned member reduce": {
			`var res = list.reduce( function( acc, item ){ acc.ok(); return acc; }, new Other() ); res.ok(); res.missing();`,
			map[string]string{"acc.ok": "", "res.ok": "", "res.missing": notOther},
		},
		"chained member reduce": {
			`list.reduce( function( acc, item ){ return acc; }, new Other() ).ok(); list.reduce( function( acc, item ){ return acc; }, new Other() ).missing();`,
			map[string]string{"list.reduce.ok": "", "list.reduce.missing": notOther},
		},
		"direct array literal reduce": {
			`[ 1 ].reduce( function( acc, item ){ return acc; }, new Other() ).ok(); [ 1 ].reduce( function( acc, item ){ return acc; }, new Other() ).missing();`,
			map[string]string{"ok": "", "missing": notOther},
		},
		"reduce callback types both acc and item": {
			`[ new Product() ].reduce( function( acc, item ){ acc.ok(); item.prod(); item.missing(); return acc; }, new Other() );`,
			map[string]string{"acc.ok": "", "item.prod": "", "item.missing": notProduct},
		},
		"named initialValue argument": {
			`var res = list.reduce( callback = function( acc, item ){ return acc; }, initialValue = new Other() ); res.ok(); res.missing();`,
			map[string]string{"res.ok": "", "res.missing": notOther},
		},
		"global arrayReduce": {
			`var res = arrayReduce( list, function( acc, item ){ return acc; }, new Other() ); res.ok(); res.missing();`,
			map[string]string{"res.ok": "", "res.missing": notOther},
		},
		"chained global arrayReduce": {
			`arrayReduce( list, function( acc, item ){ return acc; }, new Other() ).ok(); arrayReduce( list, function( acc, item ){ return acc; }, new Other() ).missing();`,
			map[string]string{"arrayReduce.ok": "", "arrayReduce.missing": notOther},
		},
		"reduce with local variable initial value": {
			`var initVal = new Other(); var res = list.reduce( function( acc, item ){ return acc; }, initVal ); res.ok(); res.missing();`,
			map[string]string{"res.ok": "", "res.missing": notOther},
		},
		"custom component reduce is not overridden": {
			`var c = new CustomCollection(); var res = c.reduce( function( acc, item ){ return acc; }, new Other() ); res.prod(); res.ok();`,
			map[string]string{"res.prod": "", "res.ok": "method 'ok' not found in Product"},
		},
		// The callback's result replaces the initial value, so a call only that
		// result has is not missing.
		"callback returns another component": {
			`var res = list.reduce( function( acc, item ){ return new Product(); }, new Other() ); res.prod(); res.ok(); res.missing();`,
			map[string]string{"res.prod": "", "res.ok": "", "res.missing": notEither},
		},
		"arrow callback returns another component": {
			`var res = arrayReduce( list, ( acc, item ) => new Product( acc ), new Other() ); res.prod(); res.missing();`,
			map[string]string{"res.prod": "", "res.missing": notEither},
		},
		"callback returns an unknown value": {
			`var res = list.reduce( function( acc, item ){ return item; }, new Other() ); res.prod();`,
			map[string]string{"res.prod": unknown},
		},
		"callback returns either parameter": {
			`var res = list.reduce( function( acc, item ){ if ( item.x ) { return item; } return acc; }, new Other() ); res.prod();`,
			map[string]string{"res.prod": unknown},
		},
		"callback reassigns the accumulator": {
			`var res = list.reduce( function( acc, item ){ acc = item; return acc; }, new Other() ); res.prod();`,
			map[string]string{"res.prod": unknown},
		},
		"callback returns a method on the accumulator": {
			`var res = list.reduce( function( acc, item ){ return acc.next( item ); }, new Other() ); res.prod(); res.missing();`,
			map[string]string{"res.prod": "", "res.missing": notEither},
		},
		"named callback": {
			`var res = list.reduce( makeProduct, new Other() ); res.prod(); res.missing();`,
			map[string]string{"res.prod": "", "res.missing": notEither},
		},
		"reduce without initial value stays unknown": {
			`var res = list.reduce( function( acc, item ){ return acc; } ); res.ok();`,
			map[string]string{"res.ok": "variable 'res' has no component ref"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, inferenceGapComponents("component {\n\tProduct function makeProduct( acc, item ) { return new Product(); }\n\tfunction run( list ) {\n\t\t"+tc.body+"\n\t}\n}"))
			expectReasons(t, reasonsIn(t, dir, "Page.cfc"), tc.want)
		})
	}
}
