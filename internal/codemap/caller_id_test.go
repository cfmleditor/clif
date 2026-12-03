package codemap

import (
	"fmt"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestCallerIDBinarySearchMatchesLinear(t *testing.T) {
	const count = 500

	scopes := make([]parser.FuncScope, count)
	for i := range count {
		scopes[i] = parser.FuncScope{
			Name:  fmt.Sprintf("f%d", i),
			Start: i*10 + 2,
			End:   i*10 + 8,
		}
	}

	pr := &parser.ParseResult{Scopes: scopes}
	fg := &FileGraph{}

	for line := range uint32(count * 10) {
		got := fg.callerID(pr, "a.cfc", line)
		want := FileID("a.cfc")

		for _, sc := range scopes {
			if int(line) >= sc.Start && int(line) <= sc.End {
				want = FuncID("a.cfc", sc.Name)

				break
			}
		}

		if got != want {
			t.Fatalf("callerID(line=%d) = %q, want %q", line, got, want)
		}
	}
}

func TestCallerIDNestedScopesCreditOuterFunction(t *testing.T) {
	cases := []struct {
		name    string
		scopes  []parser.FuncScope
		maxLine uint32
	}{
		{
			name: "nested_in_outer",
			scopes: []parser.FuncScope{
				{Name: "outer", Start: 1, End: 50},
				{Name: "innerA", Start: 10, End: 20},
				{Name: "innerB", Start: 25, End: 35},
				{Name: "after", Start: 60, End: 80},
			},
			maxLine: 90,
		},
		{
			name: "unsorted_mixed_tag_and_script",
			scopes: []parser.FuncScope{
				{Name: "tagFn", Start: 40, End: 70},
				{Name: "scriptFn", Start: 5, End: 25},
				{Name: "innerScript", Start: 45, End: 55},
			},
			maxLine: 80,
		},
		{
			name: "shared_start_short_then_long",
			scopes: []parser.FuncScope{
				{Name: "short", Start: 10, End: 20},
				{Name: "long", Start: 10, End: 30},
			},
			maxLine: 40,
		},
		{
			name: "shared_start_long_then_short",
			scopes: []parser.FuncScope{
				{Name: "long", Start: 10, End: 30},
				{Name: "short", Start: 10, End: 20},
			},
			maxLine: 40,
		},
		{
			name: "partial_overlap",
			scopes: []parser.FuncScope{
				{Name: "first", Start: 10, End: 20},
				{Name: "second", Start: 15, End: 30},
			},
			maxLine: 40,
		},
		{
			name: "line_zero_scope",
			scopes: []parser.FuncScope{
				{Name: "zero", Start: 0, End: 0},
				{Name: "next", Start: 2, End: 5},
			},
			maxLine: 10,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pr := &parser.ParseResult{Scopes: tc.scopes}
			fg := &FileGraph{}

			for line := range tc.maxLine {
				got := fg.callerID(pr, "nested.cfc", line)
				want := FileID("nested.cfc")

				for _, sc := range tc.scopes {
					if int(line) >= sc.Start && int(line) <= sc.End {
						want = FuncID("nested.cfc", sc.Name)

						break
					}
				}

				if got != want {
					t.Fatalf("callerID(line=%d) = %q, want %q", line, got, want)
				}
			}
		})
	}
}
