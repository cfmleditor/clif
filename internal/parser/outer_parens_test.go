package parser

import (
	"strings"
	"testing"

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

	run := func(toks []Token) {
		got := stripOuterParens(toks)

		if len(got) != 1 || got[0].Value != "x" {
			t.Fatalf("stripOuterParens = %v, want [x]", got)
		}
	}

	testutil.AssertCostRatio(t, "stripOuterParens, 8x the input", 24, func() (small, large float64) {
		return testutil.NsPerRun(func() { run(smallToks) }), testutil.NsPerRun(func() { run(largeToks) })
	})
}
