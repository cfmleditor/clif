package lint

import "testing"

// The words of `models.Svc::build()`, `Svc::MAX` and `java:Double::NaN` name a
// component, a class and a static member. None is a variable.
func TestAStaticCallNamesNoVariable(t *testing.T) {
	t.Parallel()

	const static = `component {
	function run( required numeric n ) {
		Svc::build();
		models.Svc::build( 1 );
		variables.a = Svc::build( Svc::Max_Size );
		java:Double::valueOf( 1 );
		if ( n > 1 ) Svc::build();
		var x = n > 1 ? Svc::Limit : models.deep.Svc::Limit;
		return x;
	}
}`

	for _, code := range []string{"IMPLICIT_SCOPE", "VAR_INVALID_NAME", "VAR_ALLCAPS_NAME"} {
		if got := runNativeRule(t, "Static.cfc", code, static); len(got) != 0 {
			t.Errorf("%s: %q, want nothing", code, got)
		}
	}

	// A variable beside one is still read.
	const mixed = "component { function run() { return Svc::build( Bad_Name ); } }"

	for _, code := range []string{"IMPLICIT_SCOPE", "VAR_INVALID_NAME"} {
		if got := runNativeRule(t, "Mixed.cfc", code, mixed); len(got) != 1 {
			t.Errorf("%s: %q, want Bad_Name alone", code, got)
		}
	}
}
