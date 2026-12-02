package parser

import (
	"strings"
	"testing"
	"time"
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
	}

	for _, tc := range cases {
		var toks []Token

		for sc := NewScanner(tc.expr); ; {
			tok := sc.NextSkipComments()
			if tok.Kind == TokEOF {
				break
			}

			toks = append(toks, tok)
		}

		if got := len(stripOuterParens(toks)); got != tc.want {
			t.Fatalf("stripOuterParens(%q) len = %d, want %d", tc.expr, got, tc.want)
		}
	}

	const depth = 5000

	big := strings.Repeat("(", depth) + "x" + strings.Repeat(")", depth)

	var toks []Token

	for sc := NewScanner(big); ; {
		tok := sc.NextSkipComments()
		if tok.Kind == TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	start := time.Now()
	got := stripOuterParens(toks)
	elapsed := time.Since(start)

	if len(got) != 1 || got[0].Value != "x" {
		t.Fatalf("stripOuterParens(depth=%d) = %v, want [x]", depth, got)
	}

	if elapsed > 1*time.Second {
		t.Fatalf("stripOuterParens took %v for depth %d; expected O(N)", elapsed, depth)
	}
}
