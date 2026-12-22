package parser

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"
)

func TestStripOuterParensLinearAndExact(t *testing.T) {
	cases := []struct {
		expr string
		want int
	}{
		{"a + b", 3},
		{"(a + b)", 3},
		{"((a + b))", 3},
		{"(a) + (b)", 7},
		{"((a) + (b))", 7},
		{"()", 2},
		{"(())", 2},
		{"((a)", 4},
		{"(a))", 4},
		{"())(()", 6},
		{"()()", 4},
	}

	tokenize := func(expr string) []Token {
		var toks []Token

		for sc := NewScanner(expr); ; {
			tok := sc.NextSkipComments()
			if tok.Kind == TokEOF {
				break
			}

			toks = append(toks, tok)
		}

		return toks
	}

	for _, tc := range cases {
		if got := len(stripOuterParens(tokenize(tc.expr))); got != tc.want {
			t.Fatalf("stripOuterParens(%q) len = %d, want %d", tc.expr, got, tc.want)
		}
	}

	// Scaling check: 8x depth should scale roughly linearly (not ~64x).
	smallToks := tokenize(strings.Repeat("(", 500) + "x" + strings.Repeat(")", 500))
	largeToks := tokenize(strings.Repeat("(", 4000) + "x" + strings.Repeat(")", 4000))

	runOnce := func(toks []Token) time.Duration {
		start := time.Now()
		got := stripOuterParens(toks)
		dur := time.Since(start)

		if len(got) != 1 || got[0].Value != "x" {
			t.Fatalf("stripOuterParens = %v, want [x]", got)
		}

		return dur
	}

	_ = runOnce(smallToks)
	_ = runOnce(largeToks)

	// The fastest of three interleaved pairs.
	testutil.AssertCostRatio(t, "stripOuterParens, 8x the input", 24, func() (small, large float64) {
		for range 3 {
			if d := float64(runOnce(smallToks)); small == 0 || d < small {
				small = d
			}

			if d := float64(runOnce(largeToks)); large == 0 || d < large {
				large = d
			}
		}

		return small, large
	})
}
