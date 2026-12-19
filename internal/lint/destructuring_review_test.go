package lint

import "testing"

func TestReviewDestructuringDefaultsAreUses(t *testing.T) {
	for label, src := range map[string]string{
		"struct default":  "component { function f(obj, fallback) { var { a = fallback } = obj; return a; } }",
		"array default":   "component { function f(arr, fallback) { var [ a = arguments.fallback ] = arr; return a; } }",
		"nested default":  "component { function f(arr, fallback) { var [ { a } = fallback ] = arr; return a; } }",
		"renamed default": "component { function f(obj, fallback) { var { k: a = \"#fallback#\" } = obj; return a; } }",
		"local default":   "component { function f(obj) { var other = 1; var { a = other } = obj; return a; } }",
	} {
		for _, code := range []string{"UNUSED_METHOD_ARGUMENT", "UNUSED_LOCAL_VARIABLE"} {
			if got := runNativeRule(t, "a.cfc", code, src); len(got) != 0 {
				t.Errorf("%s: %q", label, got)
			}
		}
	}
}
