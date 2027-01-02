package formatter

import (
	"slices"
	"testing"
)

func TestRound5_LayoutKindsCoversObjectPatternAndQueryExpression(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"object_pattern", "query_expression"} {
		if !slices.Contains(layoutKinds, kind) {
			t.Errorf("layoutKinds missing %q", kind)
		}
	}
}
