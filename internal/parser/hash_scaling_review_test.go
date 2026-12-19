package parser

import (
	"strings"
	"testing"
)

// A '#' is read no further than the hash window, on one line or many.
func TestReviewHashExpressionIsReadNoFurtherThanTheWindow(t *testing.T) {
	short := `#` + strings.Repeat("a", hashAwareWindow-2) + `#`
	if got := hashExprEnd(short, 0, '"'); got != len(short)-1 {
		t.Errorf("within the window: %d", got)
	}

	if got := hashExprEnd(`#`+strings.Repeat("a", 2*hashAwareWindow)+`#`, 0, '"'); got != -1 {
		t.Errorf("past the window: %d", got)
	}
}
