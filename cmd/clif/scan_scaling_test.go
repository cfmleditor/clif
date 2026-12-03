package main

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/language"
)

func TestLineAtStartsExactAndFast(t *testing.T) {
	src := []byte("  first line  \r\nsecond line\n\tthird")
	starts := buildLineStarts(src)

	cases := []struct {
		row  uint
		want string
	}{
		{0, "first line"},
		{1, "second line"},
		{2, "third"},
		{3, ""},
	}

	for _, tc := range cases {
		if got := lineAtStarts(src, starts, tc.row); got != tc.want {
			t.Fatalf("lineAtStarts(row=%d) = %q, want %q", tc.row, got, tc.want)
		}
	}

	// Scaling check: 8x input size should scale roughly linearly (not ~64x).
	smallSrc := []byte(strings.Repeat("function ( ) {{{ \n", 250))
	largeSrc := []byte(strings.Repeat("function ( ) {{{ \n", 2000))

	smallTree := language.Parse(language.CFScript, smallSrc, nil)
	defer smallTree.Close()

	largeTree := language.Parse(language.CFScript, largeSrc, nil)
	defer largeTree.Close()

	runOnce := func(run func() int) time.Duration {
		start := time.Now()
		n := run()
		dur := time.Since(start)

		if n == 0 {
			t.Fatalf("expected parse errors on malformed input")
		}

		return dur
	}

	smallFn := func() int {
		return len(collectErrorNodes(nil, "bad.cfc", "cfscript", smallTree.RootNode(), smallSrc, 0))
	}
	largeFn := func() int {
		return len(collectErrorNodes(nil, "bad.cfc", "cfscript", largeTree.RootNode(), largeSrc, 0))
	}

	// Warm up both sizes, then interleave 3 pairs and take the minimum of each
	// to reduce scheduler/thermal skew between sizes.
	_ = runOnce(smallFn)
	_ = runOnce(largeFn)

	var small, large time.Duration

	for range 3 {
		dSmall := runOnce(smallFn)
		if small == 0 || dSmall < small {
			small = dSmall
		}

		dLarge := runOnce(largeFn)
		if large == 0 || dLarge < large {
			large = dLarge
		}
	}

	if small > 0 && large > small*24 {
		t.Fatalf("collectErrorNodes 8x scaling ratio too high: 250 lines=%v, 2000 lines=%v (ratio=%.1fx; expected roughly linear)",
			small, large, float64(large)/float64(small))
	}
}
