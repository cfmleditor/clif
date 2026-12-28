package lint

import "testing"

// TestNewEngineRefusesAnUnknownName: a misspelt engine is an error; the
// removed ones are not, so a config still naming one keeps linting.
func TestNewEngineRefusesAnUnknownName(t *testing.T) {
	if _, err := NewEngine("natve", "", "test"); err == nil {
		t.Error(`NewEngine("natve") succeeded, want an error`)
	}

	for _, name := range []string{"", "native", " Native ", "cflint", "hybrid"} {
		if e, err := NewEngine(name, "", "test"); err != nil || e == nil {
			t.Errorf("NewEngine(%q) = %v, %v, want the runner", name, e, err)
		}
	}
}
