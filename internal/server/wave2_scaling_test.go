package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

func TestBuildDocumentSymbolsScalesWithManyFunctions(t *testing.T) {
	const count = 1500

	var b strings.Builder

	b.WriteString("component {\n")

	for i := range count {
		fmt.Fprintf(&b, "  function f%d() {\n    return %d;\n  }\n", i, i)
	}

	b.WriteString("}\n")

	docURI := uri.URI("file:///many_funcs.cfc")
	pr := parser.ParseWithOptions(docURI, b.String(), &parser.ParseOptions{Shallow: true})

	start := time.Now()
	syms := buildDocumentSymbols(docURI, pr)
	elapsed := time.Since(start)

	if len(syms) != 1 || len(syms[0].Children) != count {
		t.Fatalf("expected 1 component with %d method symbols, got %d top-level", len(syms), count)
	}

	if elapsed > 2*time.Second {
		t.Fatalf("buildDocumentSymbols took %v for %d functions; expected linear scaling", elapsed, count)
	}
}

func TestUTF16ColumnsNonASCIICursorExactAndLinear(t *testing.T) {
	const count = 8000

	var b strings.Builder

	b.WriteString("// 😀 café ")

	offsets := make([]int, 0, count)
	for i := range count {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "x%04d=1;", i)
	}

	content := b.String()
	lines := parser.NewLineTable(content)
	cols := newUTF16Columns(content, lines)

	// Spot-check forward, backward, and jump accuracy against lex.UTF16Len.
	probes := []int{0, 3, 7, offsets[0], offsets[10], offsets[100], offsets[50], offsets[0], offsets[count-1]}
	for _, off := range probes {
		if got, want := cols.column(0, off), lex.UTF16Len(content[:off]); got != want {
			t.Fatalf("column(0, %d) = %d, want %d", off, got, want)
		}
	}

	// Sequential scan across all offsets on a non-ASCII line must be linear.
	cols = newUTF16Columns(content, lines)
	start := time.Now()

	for _, off := range offsets {
		_ = cols.column(0, off)
	}

	elapsed := time.Since(start)
	if elapsed > 1*time.Second {
		t.Fatalf("utf16Columns.column took %v for %d offsets on a non-ASCII line; expected O(T + L)", elapsed, count)
	}
}
