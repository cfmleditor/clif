package resolve

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestProducerUnwrapLinearAndExact(t *testing.T) {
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

	for _, tc := range cases {
		if got := len(producerUnwrap(producerTokens(tc.expr))); got != tc.want {
			t.Fatalf("producerUnwrap(%q) len = %d, want %d", tc.expr, got, tc.want)
		}
	}

	tokenize := func(expr string) []parser.Token {
		var toks []parser.Token

		for sc := parser.NewScanner(expr); ; {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			toks = append(toks, tok)
		}

		return toks
	}

	smallToks := tokenize(strings.Repeat("(", 500) + "x" + strings.Repeat(")", 500))
	largeToks := tokenize(strings.Repeat("(", 4000) + "x" + strings.Repeat(")", 4000))

	runOnce := func(toks []parser.Token) time.Duration {
		start := time.Now()
		got := producerUnwrap(toks)
		dur := time.Since(start)

		if len(got) != 1 || got[0].Value != "x" {
			t.Fatalf("producerUnwrap = %v, want [x]", got)
		}

		return dur
	}

	_ = runOnce(smallToks)
	_ = runOnce(largeToks)

	// The fastest of three interleaved pairs.
	testutil.AssertCostRatio(t, "producerUnwrap, 8x the input", 24, func() (small, large float64) {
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
