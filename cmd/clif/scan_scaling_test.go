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

	// Scaling check on 2,000 malformed lines.
	big := []byte(strings.Repeat("function ( ) {{{ \n", 2000))

	tree := language.Parse(language.CFScript, big, nil)
	defer tree.Close()

	start := time.Now()
	errs := collectErrorNodes(nil, "bad.cfc", "cfscript", tree.RootNode(), big, 0)
	elapsed := time.Since(start)

	if len(errs) == 0 {
		t.Fatalf("expected parse errors on malformed input")
	}

	if elapsed > 2*time.Second {
		t.Fatalf("collectErrorNodes took %v on 2000 malformed lines; expected linear time", elapsed)
	}
}
