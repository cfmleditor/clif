package formatter

import (
	"bytes"
	"testing"
	"time"
)

func TestApplyPreformatEditsLinearAndExact(t *testing.T) {
	const count = 10000

	unit := []byte("<br>\n")
	src := bytes.Repeat(unit, count)
	edits := make([]preformatEdit, count)

	for i := range count {
		base := uint(i * len(unit))
		edits[i] = preformatEdit{
			start:       base,
			end:         base + 4,
			replacement: "<br />",
		}
	}

	start := time.Now()
	got := applyPreformatEdits(src, edits)
	elapsed := time.Since(start)

	want := bytes.Repeat([]byte("<br />\n"), count)
	if !bytes.Equal(got, want) {
		t.Fatalf("applyPreformatEdits output mismatch (got len %d, want len %d)", len(got), len(want))
	}

	if elapsed > 2*time.Second {
		t.Fatalf("applyPreformatEdits took %v for %d edits; expected O(N + K)", elapsed, count)
	}
}
