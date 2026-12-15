package lint

import "testing"

func TestDestructuringScopeRules(t *testing.T) {
	src := `component {
	function run( data, items ) {
		var { name, email: userEmail, role = "member", ...extra } = data;
		var [ first, ...tail ] = items;
		name = trim(name);
		return name & userEmail & role & structCount(extra) & first & arrayLen(tail);
	}
}`

	if got := runNativeRule(t, "Destruct.cfc", "MISSING_VAR", src); len(got) != 0 {
		t.Fatalf("expected 0 MISSING_VAR findings for destructured locals, got %v", got)
	}

	if got := runNativeRule(t, "Destruct.cfc", "UNUSED_LOCAL_VARIABLE", src); len(got) != 0 {
		t.Fatalf("expected 0 UNUSED_LOCAL_VARIABLE findings when all destructured locals are used, got %v", got)
	}

	unusedSrc := `component {
	function run( data ) {
		var { used, unusedLocal } = data;
		return used;
	}
}`
	if got := runNativeRule(t, "DestructUnused.cfc", "UNUSED_LOCAL_VARIABLE", unusedSrc); len(got) != 1 {
		t.Fatalf("expected 1 UNUSED_LOCAL_VARIABLE finding for unusedLocal, got %v", got)
	}
}
