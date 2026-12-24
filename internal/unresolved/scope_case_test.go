package unresolved

import (
	"strings"
	"testing"
)

// A scope's name means the same in any letter case: `VARIABLES.cache[ k ]` is
// the element `variables.cache[ k ]` is, here one of a value nothing types.
func TestAScopeInUpperCaseIsReadAsInLower(t *testing.T) {
	const src = `component {
	property name="svc" inject="Zed@zz";
	property name="cache" type="struct";
	function init() { variables.cache = {}; }
	function load() { variables.cache = variables.svc.getCache(); }
	function run( name ) {
		var config = variables.cache[ arguments.name ];
		config.onDeactivateXyz();
	}
}`

	upper := strings.NewReplacer("variables.", "VARIABLES.", "arguments.", "ARGUMENTS.").Replace(src)

	for name, text := range map[string]string{"lower": src, "upper": upper} {
		if names, _ := scanSuppressed(t, "Scopes.cfc", text, false); len(names) != 0 {
			t.Errorf("%s: %v reported, want none", name, names)
		}
	}
}
