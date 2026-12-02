package server

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLineEditsLinearOnReindentedFile(t *testing.T) {
	const lines = 20000

	var before, after strings.Builder

	before.Grow(lines * 24)
	after.Grow(lines * 28)

	for i := range lines {
		fmt.Fprintf(&before, "  line_%05d = %d;\n", i, i)
		fmt.Fprintf(&after, "    line_%05d = %d;\n", i, i)
	}

	start := time.Now()
	edits := lineEdits(before.String(), after.String())
	elapsed := time.Since(start)

	if len(edits) != 1 {
		t.Fatalf("expected 1 merged edit, got %d", len(edits))
	}

	if edits[0].NewText != after.String() {
		t.Fatalf("merged edit NewText mismatch (got len %d, want len %d)", len(edits[0].NewText), after.Len())
	}

	if elapsed > 2*time.Second {
		t.Fatalf("lineEdits took %v on %d reindented lines; expected linear time", elapsed, lines)
	}
}

func TestFindDocumentColorsLinearWithUnclosedQuotes(t *testing.T) {
	var b strings.Builder

	const unclosedTags = 8000

	for range unclosedTags {
		b.WriteString("<div data-x=\"a\" ")
	}

	b.WriteString("data-unclosed='unterminated ")
	b.WriteString(`<span style="color: #ff0000">red</span>`)

	start := time.Now()
	colors := findDocumentColors(b.String())
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("findDocumentColors took %v on %d unclosed tags; expected linear time", elapsed, unclosedTags)
	}

	if len(colors) != 1 {
		t.Fatalf("expected 1 color match, got %d", len(colors))
	}
}

func TestFindDocumentColorsLongSingleLine(t *testing.T) {
	var b strings.Builder

	const count = 4000

	b.WriteString("<style>")

	for i := range count {
		fmt.Fprintf(&b, ".c%d{color:#%06x}", i, i&0xffffff)
	}

	b.WriteString("</style>")

	start := time.Now()
	colors := findDocumentColors(b.String())
	elapsed := time.Since(start)

	if len(colors) != count {
		t.Fatalf("expected %d colors, got %d", count, len(colors))
	}

	if elapsed > 2*time.Second {
		t.Fatalf("findDocumentColors took %v on single-line stylesheet with %d colors", elapsed, count)
	}
}

func TestInOutputSpansBinarySearch(t *testing.T) {
	spans := make([][2]int, 1000)
	for i := range spans {
		spans[i] = [2]int{i * 10, i*10 + 5}
	}

	for i := range spans {
		if inOutputSpans(spans, i*10-1) {
			t.Fatalf("offset %d should be outside spans", i*10-1)
		}

		if !inOutputSpans(spans, i*10) || !inOutputSpans(spans, i*10+4) {
			t.Fatalf("offsets in span %d should be inside", i)
		}

		if inOutputSpans(spans, i*10+5) {
			t.Fatalf("end offset %d should be exclusive", i*10+5)
		}
	}
}
