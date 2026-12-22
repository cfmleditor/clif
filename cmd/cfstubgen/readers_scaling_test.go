package main

import (
	"strings"
	"testing"
	"time"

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

	runOnce := func(in string) time.Duration {
		start := time.Now()
		spans := scriptProperties(in)
		dur := time.Since(start)

		if len(spans) != 0 {
			t.Fatalf("expected 0 properties, got %d", len(spans))
		}

		return dur
	}

	_ = runOnce(smallIn)
	_ = runOnce(largeIn)

	// The fastest of three interleaved pairs.
	testutil.AssertCostRatio(t, "scriptProperties, 8x the input", 24, func() (small, large float64) {
		for range 3 {
			if d := float64(runOnce(smallIn)); small == 0 || d < small {
				small = d
			}

			if d := float64(runOnce(largeIn)); large == 0 || d < large {
				large = d
			}
		}

		return small, large
	})
}
