package formatter

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/language"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestQueryParenthesizedNestedFormattingScales(t *testing.T) {
	const depth = 120

	src := []byte("<cfquery name=\"q\">\nSELECT * FROM t WHERE " +
		strings.Repeat("(", depth) + "a = 1" + strings.Repeat(")", depth) +
		"\n</cfquery>\n")

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	opts := DefaultOptions()
	opts.QueryFormat = true
	opts.ParseQuery = func(b []byte) *sitter.Tree { return language.Parse(language.CFQuery, b, nil) }

	start := time.Now()
	_, err := Format(src, tree, &opts)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("Format error: %v", err)
	}

	if elapsed > 2*time.Second {
		t.Fatalf("Format took %v on %d-deep nested query parens", elapsed, depth)
	}
}
