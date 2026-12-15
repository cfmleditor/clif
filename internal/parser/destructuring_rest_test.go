package parser

import "testing"

func TestRestParameterParsing(t *testing.T) {
	src := `component {
	numeric function sum( required numeric first, ...rest ) {
		return first;
	}
}`

	pr := Parse(testURI, src)
	if len(pr.Funcs) != 1 {
		t.Fatalf("expected 1 function, got %d", len(pr.Funcs))
	}

	args := pr.Funcs[0].Arguments
	if len(args) != 2 {
		t.Fatalf("expected 2 arguments, got %d: %+v", len(args), args)
	}

	if args[0].Name != "first" || args[0].Type != "numeric" || !args[0].Required {
		t.Errorf("arg[0] = %+v, want required numeric first", args[0])
	}

	if args[1].Name != "rest" || args[1].Type != "array" {
		t.Errorf("arg[1] = %+v, want array rest", args[1])
	}
}

func TestDestructuringVarDeclBindings(t *testing.T) {
	src := `component {
	function run( data, items ) {
		var { name, email: userEmail, role = "member", profile: { city }, ...extra } = data;
		var [ first, second = 10, ...tail ] = items;
		return name;
	}
}`

	pr := Parse(testURI, src)

	vars := pr.AllVars()
	got := map[string]Scope{}

	for _, v := range vars {
		got[v.Name] = v.Scope
	}

	want := []string{"name", "userEmail", "role", "city", "extra", "first", "second", "tail"}
	for _, w := range want {
		if sc, ok := got[w]; !ok || sc != ScopeLocal {
			t.Errorf("expected destructured local %q (got scope=%v, present=%v); all vars=%+v", w, sc, ok, vars)
		}
	}

	// Renamed source key ("email", "profile") must not be declared as a local variable.
	for _, notVar := range []string{"email", "profile"} {
		if _, ok := got[notVar]; ok {
			t.Errorf("source key %q should not be declared as a local variable", notVar)
		}
	}
}
