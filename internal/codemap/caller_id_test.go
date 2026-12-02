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
	scopes := []parser.FuncScope{
		{Name: "outer", Start: 1, End: 50},
		{Name: "innerA", Start: 10, End: 20},
		{Name: "innerB", Start: 25, End: 35},
		{Name: "after", Start: 60, End: 80},
	}

	pr := &parser.ParseResult{Scopes: scopes}
	fg := &FileGraph{}

	for line := range uint32(90) {
		got := fg.callerID(pr, "nested.cfc", line)
		want := FileID("nested.cfc")

		for _, sc := range scopes {
			if int(line) >= sc.Start && int(line) <= sc.End {
				want = FuncID("nested.cfc", sc.Name)

				break
			}
		}

		if got != want {
			t.Fatalf("callerID(line=%d) = %q, want %q", line, got, want)
		}
	}
}
