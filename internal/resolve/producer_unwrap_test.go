package resolve

import (
	"strings"
	"testing"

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

	run := func(toks []parser.Token) {
		got := producerUnwrap(toks)

		if len(got) != 1 || got[0].Value != "x" {
			t.Fatalf("producerUnwrap = %v, want [x]", got)
		}
	}

	testutil.AssertCostRatio(t, "producerUnwrap, 8x the input", 24, func() (small, large float64) {
		return testutil.NsPerRun(func() { run(smallToks) }), testutil.NsPerRun(func() { run(largeToks) })
	})
}
