package resolve

import "testing"

// A function held in a variable returns what its body does, wherever the
// variable is written: only one inside another closure, with an arrow and a
// single `return new X();` for its body, was read.
func TestALocalFunctionsResultIsWhatItsBodyReturns(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc":  "component { function ok(){ return this; } }",
		"Order.cfc": "component { }",
		"Page.cfc": `component {
	function run( any q ){
		var make = function( n ){ return new User(); };
		var a = make( 1 );
		a.inLiteral();
		make( 1 ).chained();
		make( 1 ).ok().further();
		var arrow = () => new User();
		arrow().inArrow();
		var saved = q.found ?: throw( "none" );
		var held = new User();
		var kept = held ?: throw( "none" );
		kept.orThrown();
	}
	function twice( any q ){
		var pick = function(){ return new User(); };
		if ( q ) { pick = function(){ return new Order(); }; }
		pick().either();
	}
	function branches( any q ){
		var pick = function(){ if ( q ) { return new User(); } return q; };
		pick().unknown();
	}
	function itself(){
		var again = () => again();
		again().round();
	}
	function handed( any make ){
		make().passed();
	}
}`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Page.cfc")
	expectReasons(t, got, map[string]string{
		"a.inLiteral":     "method 'inLiteral' not found in User",
		"make.chained":    "method 'chained' not found in User",
		"make.ok.further": "method 'further' not found in User",
		"arrow.inArrow":   "method 'inArrow' not found in User",
		"kept.orThrown":   "method 'orThrown' not found in User",
		"pick.either":     "variable 'pick' has no component ref",
		"pick.unknown":    "variable 'pick' has no component ref",
		"again.round":     "variable 'again' has no component ref",
		"make.passed":     "variable 'make' has no component ref",
	})
}

// What a static method returns is typed as any other method's result: it was
// unknown when assigned, and never checked when a call was chained on it.
func TestAStaticMethodsResultIsTyped(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc":       "component { function ok(){ return this; } }",
		"models/Svc.cfc": "component { static function build(){ return new User(); } static function plain( x ){ return x; } }",
		"Maker.cfc":      "component { static function build(){ return new User(); } }",
		"Page.cfc": `import software.amazon.AwsCredentials;
component {
	function run(){
		var a = Maker::build( 1 );
		a.assigned();
		var b = models.Svc::build().ok();
		b.further();
		Maker::build().chained();
		Maker::build().ok().chainedTwice();
		var c = models.Svc::plain( 1 );
		c.anything();
		AwsCredentials::create().getClass().getName();
	}
}`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Page.cfc")
	expectReasons(t, got, map[string]string{
		"a.assigned":                             "method 'assigned' not found in User",
		"b.further":                              "method 'further' not found in User",
		"AwsCredentials.create.getClass":         "",
		"AwsCredentials.create.getClass.getName": "",
		"Maker.build.chained":                    "method 'chained' not found in User",
		"Maker.build.ok.chainedTwice":            "method 'chainedTwice' not found in User",
	})
}
