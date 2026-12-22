package main

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"
)

func TestScriptPropertiesLinearOnBracesAndEOF(t *testing.T) {
	// Valid properties after a brace-terminated non-property must still be found.
	src := "property x\n{\nproperty string name;\n}\nproperty y\n"
	got := scriptProperties(src)

	if len(got) != 1 || src[got[0][0]:got[0][1]] != "property string name;" {
		t.Fatalf("scriptProperties(%q) = %v, want single match for 'property string name;'", src, got)
	}

	// Scaling check: repeated unterminated `property` lines before `{` should scale linearly.
	smallIn := strings.Repeat("property x\n", 500) + "{"
	largeIn := strings.Repeat("property x\n", 4000) + "{"

	run := func(in string) {
		spans := scriptProperties(in)

		if len(spans) != 0 {
			t.Fatalf("expected 0 properties, got %d", len(spans))
		}
	}

	testutil.AssertCostRatio(t, "scriptProperties, 8x the input", 24, func() (small, large float64) {
		return testutil.NsPerRun(func() { run(smallIn) }), testutil.NsPerRun(func() { run(largeIn) })
	})
}
