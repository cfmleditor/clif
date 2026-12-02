package lint

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSegmentIndexMatchesBruteForce(t *testing.T) {
	segs := segments{
		{10, 100},
		{20, 50},
		{50, 90},
		{60, 75},
		{120, 200},
	}

	pts := []int{5, 15, 25, 55, 65, 80, 105, 150}
	idx := newSegmentIndex(segs, pts)

	bruteDominates := func(w, r int) bool {
		for _, seg := range segs {
			if seg[0] <= w && w < seg[1] && (r < seg[0] || r >= seg[1]) {
				return false
			}
		}

		return true
	}

	for _, w := range pts {
		for _, r := range []int{w + 1, 40, 70, 95, 110, 250} {
			if r <= w {
				continue
			}

			got := idx.minEnd(w) > r
			want := bruteDominates(w, r)

			if got != want {
				t.Fatalf("dominates(%d, %d) = %v, want %v (minEnd=%d)", w, r, got, want, idx.minEnd(w))
			}
		}
	}
}

func TestUnscopedRequestVariableScalesWithManyBlocks(t *testing.T) {
	var b strings.Builder

	b.WriteString("<cfset x = URL.id>\n")

	for i := range 300 {
		fmt.Fprintf(&b, "<cfif cond%d><cfset other%d = 1><cfelse><cfset other%d = 2></cfif>\n", i, i, i)
	}

	b.WriteString("<cfoutput>#id#</cfoutput>\n")

	fc := &FileContext{Path: "page.cfm", Content: []byte(b.String())}

	start := time.Now()
	_ = checkUnscopedRequestVariable(fc)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("checkUnscopedRequestVariable took %v on 300 cfif/cfelse blocks; expected fast indexed dominance", elapsed)
	}
}

func TestFindPageFormsLinearWithUnclosedForms(t *testing.T) {
	src := strings.Repeat(`<form action="page.cfm" method="post">`, 2000)

	start := time.Now()
	got := findPageForms(src)
	elapsed := time.Since(start)

	if len(got) != 0 {
		t.Fatalf("expected 0 closed forms, got %d", len(got))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("findPageForms took %v on 2000 unclosed <form> tags; expected O(N)", elapsed)
	}
}
