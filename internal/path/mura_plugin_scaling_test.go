package path

import (
	"strings"
	"testing"
	"time"
)

func TestMuraPluginTagsLinearOnUnclosedTags(t *testing.T) {
	// Stray apostrophe in a tag falls back to ending at '>' so following tags parse.
	stray := muraPluginTags(`<a '><b id="1">`)
	if len(stray) != 2 || stray[0].name != "a" || stray[1].name != "b" {
		t.Fatalf("muraPluginTags(stray quote) = %+v, want [a, b]", stray)
	}

	// Repeated unclosed tags with quotes should scale linearly rather than rescanning to EOF.
	build := func(n int) string {
		return strings.Repeat(`<tag attr="`, n)
	}

	smallIn := build(500)
	largeIn := build(4000)

	runOnce := func(in string, want int) time.Duration {
		start := time.Now()
		tags := muraPluginTags(in)
		dur := time.Since(start)

		if len(tags) != want {
			t.Fatalf("expected %d tags, got %d", want, len(tags))
		}

		return dur
	}

	_ = runOnce(smallIn, 251)
	_ = runOnce(largeIn, 2001)

	var small, large time.Duration

	for range 3 {
		if d := runOnce(smallIn, 251); small == 0 || d < small {
			small = d
		}

		if d := runOnce(largeIn, 2001); large == 0 || d < large {
			large = d
		}
	}

	if small > 0 && large > small*24 {
		t.Fatalf("muraPluginTags 8x scaling ratio too high: 500=%v, 4000=%v (ratio=%.1fx; expected roughly linear)",
			small, large, float64(large)/float64(small))
	}
}
