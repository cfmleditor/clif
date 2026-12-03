package lint

import (
	"slices"
	"testing"
)

func TestBuildWriteDominanceKeepsWritesSortedAcrossChains(t *testing.T) {
	// Two unconditional-on-all-branches if-chains in descending end-offset order.
	// If buildWriteDominance appends chain[0].end (200) into ws without keeping
	// ws sorted, the subsequent BinarySearch/chainWritesIndexed for chain[1] (end=50)
	// runs against an unsorted slice.
	writes := map[string][]int{
		"x": {12, 22, 112, 122},
	}
	chains := []ifChain{
		{
			branches: [][2]int{{110, 120}, {120, 130}},
			end:      200,
		},
		{
			branches: [][2]int{{10, 20}, {20, 30}},
			end:      50,
		},
	}

	_ = buildWriteDominance(writes, chains, nil)

	ws := writes["x"]
	if !slices.IsSorted(ws) {
		t.Fatalf("writes[x] is not sorted: %v", ws)
	}

	if _, ok := slices.BinarySearch(ws, 50); !ok {
		t.Fatalf("writes[x] missing chain end 50: %v", ws)
	}

	if _, ok := slices.BinarySearch(ws, 200); !ok {
		t.Fatalf("writes[x] missing chain end 200: %v", ws)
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
