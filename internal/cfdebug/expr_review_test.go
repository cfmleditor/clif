package cfdebug

import (
	"strings"
	"testing"
)

// However deeply an expression nests, it is refused, not recursed into.
func TestReviewExpressionDepthIsBounded(t *testing.T) {
	for _, src := range []string{
		strings.Repeat("(", 100000) + "1" + strings.Repeat(")", 100000),
		strings.Repeat("not ", 100000) + "x",
		strings.Repeat("-", 100000) + "1",
		strings.Repeat("a ? b : ", 100000) + "c",
	} {
		if _, err := parseExpr(src); err == nil || !strings.Contains(err.Error(), "nest") {
			t.Errorf("%.20q…: %v", src, err)
		}
	}

	if _, err := parseExpr(strings.Repeat("(", 30) + "1" + strings.Repeat(")", 30)); err != nil {
		t.Errorf("thirty parentheses: %v", err)
	}
}

// "does" without "contain" after it is not eaten.
func TestReviewDoesWithoutContainIsLeft(t *testing.T) {
	for _, src := range []string{"does not equal", "does x"} {
		p := &exprParser{src: src}
		if op, ok := p.compareOp(); ok || p.pos != 0 {
			t.Errorf("%q: op %q ok %v, read to %d", src, op, ok, p.pos)
		}
	}
}
