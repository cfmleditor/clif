package config

import (
	"strings"
	"testing"
)

func TestRound4_ProblemsCaseInsensitiveKeysValidated(t *testing.T) {
	t.Parallel()

	// Mixed-case JSON key `CFMLEngine` must still trigger cfmlEngine validation.
	probs := Problems([]byte(`{"CFMLEngine": "invalid-engine", "Formatting": {"BraceStyle": "invalid-style"}}`), ".clif.json")
	if len(probs) < 2 {
		t.Fatalf("expected >= 2 validation problems for mixed-case keys, got %v", probs)
	}

	hasEngine, hasBrace := false, false

	for _, p := range probs {
		if strings.Contains(p, "cfmlEngine") {
			hasEngine = true
		}

		if strings.Contains(p, "formatting.braceStyle") {
			hasBrace = true
		}
	}

	if !hasEngine || !hasBrace {
		t.Fatalf("expected both cfmlEngine and formatting.braceStyle errors, got %v", probs)
	}
}
