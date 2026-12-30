package resolve

import "testing"

// A local collection holds what its function puts in it, however it does, and
// an unknown value or an unknown use leaves every element unknown.
func TestALocalCollectionHoldsWhatIsPutInIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc":  "component { }",
		"Order.cfc": "component { }",
		"Page.cfc": `component {
	function known( any q ){
		var keyed = {};
		keyed[ "a" ] = new User();
		keyed.a.member();
		for ( var k in keyed ) { keyed[ k ].any(); k.name(); }
		var literal = { user : new User(), "order" = new Order(), count : 1 };
		literal.user.literalUser();
		literal.order.literalOrder();
		literal.count.isNumber();
		var made = structNew();
		structInsert( made, "u", new User() );
		made.u.inserted();
		var rows = [];
		for ( var i = 1; i <= 3; i++ ) { rows[ i ] = new User(); }
		rows[ 2 ].indexed();
		for ( var row in rows ) row.looped();
		var two = [ new User() ];
		two.append( new User() );
		two.first().chained();
		var last = two.last();
		last.kept();
		var f = ( User u ) => u.typed();
		var one = list()[ 1 ];
		one.returned();
	}
	function list(){ var out = []; out.append( new User() ); return out; }
	function other( any q ){ var out = []; out.append( new User() ); if ( q ) return variables.out; return out; }
	function unknown( any q, struct given ){
		var a = { x : new User() }; fill( a ); a.x.passed();
		var b = { x : new User() }; var alias = b; alias.x = q; b.x.aliased();
		var c = { x : new User() }; c[ q ] = q; c.x.computed();
		var d = { x : new User() }; structAppend( d, given ); d.x.appended();
		var e = { x : new User(), y : q }; e[ q ].mixed();
		var g = {}; g.x.y = 1; g.x.deeper();
		loose = { x : new User() }; loose.x.notLocal();
		var h = []; h[ 1 ] = new User(); h[ 2 ] = q; h[ 1 ].half();
		var m = [ new User() ]; m[ 1 ] = q; m.first().replaced();
		var o = other( q )[ 1 ]; o.ambiguous();
	}
}`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Page.cfc")

	found := map[string]string{}

	for call, reason := range got {
		for _, comp := range []string{"User", "Order"} {
			for i := len(call) - 1; i >= 0; i-- {
				if call[i] == '.' {
					if reason == "method '"+call[i+1:]+"' not found in "+comp {
						found[call[i+1:]] = comp
					}

					break
				}
			}
		}
	}

	want := map[string]string{
		"member": "User", "any": "User", "literalUser": "User", "literalOrder": "Order", "inserted": "User",
		"indexed": "User", "looped": "User", "chained": "User", "kept": "User", "typed": "User", "returned": "User",
	}

	for method, comp := range want {
		if found[method] != comp {
			t.Errorf("%s: found in %q, want %q", method, found[method], comp)
		}
	}

	for method, comp := range found {
		if want[method] == "" {
			t.Errorf("%s: taken for a method of %s", method, comp)
		}
	}
}
