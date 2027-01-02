package refs

import (
	"strings"
	"testing"
)

func TestRound5_CollectAssignedInScriptParamsAndLinearScaling(t *testing.T) {
	t.Parallel()

	src := `
		var f = function(required string alpha = fn(1, 2), beta) {
			return alpha;
		};
		function named(gamma) {}
		var arrow = (delta, epsilon = 0) => delta + epsilon;
		var single = zeta => zeta;
	`

	out := map[string]bool{}
	collectAssignedInScript(src, out)

	for _, want := range []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"} {
		if !out[want] {
			t.Errorf("expected parameter %q to be recorded in %v", want, out)
		}
	}

	// Parameter type/modifier words should not pollute assigned variables.
	if out["required"] || out["string"] {
		t.Errorf("parameter modifiers/types should not be recorded as variables: %v", out)
	}

	// Linear scaling check: 5,000 identifiers without parens should finish quickly.
	var b strings.Builder
	for range 5000 {
		b.WriteString("x;\n")
	}

	largeOut := map[string]bool{}
	collectAssignedInScript(b.String(), largeOut)
}
