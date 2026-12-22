package config

import (
	"strings"
	"testing"
)

// TestOnlyTheEnginesThatRunCFLintAreDeprecated: the notice names the engine
// asked for, however it is spelled, and the default is never warned about. An
// unknown name is an error elsewhere, not a deprecated one.
func TestOnlyTheEnginesThatRunCFLintAreDeprecated(t *testing.T) {
	for name, want := range map[string]string{
		"cflint": "the cflint lint engine is deprecated", "HYBRID": "the hybrid lint engine is deprecated",
		"native": "", "": "", "cflnt": "",
	} {
		got := LintEngineDeprecation(name)
		if (got == "") != (want == "") || !strings.HasPrefix(got, want) {
			t.Errorf("%q: notice %q, want it to start %q", name, got, want)
		}
	}
}
