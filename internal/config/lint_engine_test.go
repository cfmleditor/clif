package config

import (
	"strings"
	"testing"
)

// The engines that ran CFLint are gone, and a config still naming one lints
// with native and is told so; a misspelt name is refused.
func TestARemovedEngineLintsWithNative(t *testing.T) {
	for name, want := range map[string]string{
		"cflint": "the cflint lint engine was removed", "HYBRID": "the hybrid lint engine was removed",
		"native": "", "": "",
	} {
		if n, ok := NormalizeLintEngine(name); !ok || n != LintEngineNative {
			t.Errorf("NormalizeLintEngine(%q) = %q, %v, want native", name, n, ok)
		}

		if got := LintEngineRemoved(name); (want == "") != (got == "") || !strings.HasPrefix(got, want) {
			t.Errorf("LintEngineRemoved(%q) = %q, want %q", name, got, want)
		}
	}

	if _, ok := NormalizeLintEngine("natve"); ok || LintEngineRemoved("natve") != "" {
		t.Error("a misspelt engine was accepted")
	}
}
