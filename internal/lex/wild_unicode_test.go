package lex

import "testing"

func TestWildMatchAtNonASCIICaseFold(t *testing.T) {
	w := Wild{Accept: func(byte) bool { return true }}

	cases := []struct {
		text   string
		pieces []string
	}{
		{"aΣ", []string{"a", "σ"}},
		{"a_Ω_b", []string{"a", "ω", "b"}},
		{"xŸz", []string{"x", "ÿ", "z"}},
		{"pЯq", []string{"p", "я", "q"}},
	}

	for _, tc := range cases {
		if _, ok := w.MatchAt(tc.text, tc.pieces, 0, nil, false); !ok {
			t.Fatalf("Wild.MatchAt(%q, %q) = false, want true", tc.text, tc.pieces)
		}
	}
}
