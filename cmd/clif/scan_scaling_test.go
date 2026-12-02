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
	measure := func(lines int) time.Duration {
		big := []byte(strings.Repeat("function ( ) {{{ \n", lines))

		tree := language.Parse(language.CFScript, big, nil)
		defer tree.Close()

		// Warm up once, then take the median of 3 runs to reduce noise.
		_ = collectErrorNodes(nil, "bad.cfc", "cfscript", tree.RootNode(), big, 0)

		var best time.Duration

		for range 3 {
			start := time.Now()
			errs := collectErrorNodes(nil, "bad.cfc", "cfscript", tree.RootNode(), big, 0)
			dur := time.Since(start)

			if len(errs) == 0 {
				t.Fatalf("expected parse errors on malformed input")
			}

			if best == 0 || dur < best {
				best = dur
			}
		}

		return best
	}

	small := measure(250)
	large := measure(2000)

	if small > 0 && large > small*24 {
		t.Fatalf("collectErrorNodes 8x scaling ratio too high: 250 lines=%v, 2000 lines=%v (ratio=%.1fx; expected roughly linear)",
			small, large, float64(large)/float64(small))
	}
}
