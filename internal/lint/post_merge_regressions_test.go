package lint

import (
	"slices"
	"testing"
)

func TestBuildWriteDominanceKeepsWritesSortedAcrossChains(t *testing.T) {
	// Two chains sharing end=50 (< max existing write 122). If buildWriteDominance
	// appends chain[0].end (50) directly to ws without keeping ws sorted, then
	// slices.BinarySearch(ws, 50) for chain[1] misses the unsorted trailing 50
	// and appends a duplicate entry.
	writes := map[string][]int{
		"x": {12, 22, 112, 122},
	}
	chains := []ifChain{
		{
			branches: [][2]int{{10, 20}, {20, 30}},
			end:      50,
		},
		{
			branches: [][2]int{{10, 20}, {20, 30}},
			end:      50,
		},
	}

	_ = buildWriteDominance(writes, chains, nil)

	ws := writes["x"]
	want := []int{12, 22, 50, 112, 122}

	if !slices.Equal(ws, want) {
		t.Fatalf("writes[x] = %v, want %v", ws, want)
	}
}

func TestCheckScriptSwitchDefaultNestedInHeaderAndUnclosedParen(t *testing.T) {
	t.Run("nested_switch_in_header_closure", func(t *testing.T) {
		src := `component {
	function f(arr) {
		switch (arr.map(function(x) { switch (x) { case 1: break; } })) {
			default:
				break;
		}
	}
}`
		fc := &FileContext{Path: "test.cfc", Content: []byte(src)}
		issues := checkScriptSwitchDefault(fc, src, 0)

		if len(issues) != 1 {
			t.Fatalf("expected 1 issue for inner switch missing default, got %d: %+v", len(issues), issues)
		}
	})

	t.Run("unclosed_paren_does_not_hide_outer_default", func(t *testing.T) {
		src := `component {
	function f(a, b) {
		switch (a) {
			switch (b;
			default:
				break;
		}
	}
}`
		fc := &FileContext{Path: "test.cfc", Content: []byte(src)}
		issues := checkScriptSwitchDefault(fc, src, 0)

		if len(issues) != 0 {
			t.Fatalf("expected 0 issues when outer switch has default, got %d: %+v", len(issues), issues)
		}
	})
}
