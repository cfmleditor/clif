package main

import (
	"strings"
	"testing"
	"time"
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

	var small, large time.Duration

	for range 3 {
		if d := runOnce(smallIn); small == 0 || d < small {
			small = d
		}

		if d := runOnce(largeIn); large == 0 || d < large {
			large = d
		}
	}

	if small > 0 && large > small*24 {
		t.Fatalf("scriptProperties 8x scaling ratio too high: 500=%v, 4000=%v (ratio=%.1fx; expected roughly linear)",
			small, large, float64(large)/float64(small))
	}
}
