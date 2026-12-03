package lex

import "testing"

func TestWildMatchAtNonASCIICaseFold(t *testing.T) {
	w := Wild{Accept: func(byte) bool { return true }}

	cases := []struct {
		text   string
		pieces []string
		want   bool
	}{
		{"aΣ", []string{"a", "σ"}, true},
		{"a_Ω_b", []string{"a", "ω", "b"}, true},
		{"xŸz", []string{"x", "ÿ", "z"}, true},
		{"pЯq", []string{"p", "я", "q"}, true},
		{"aZ", []string{"a", "σ"}, false},
		{"a_X_b", []string{"a", "ω", "b"}, false},
	}

	for _, tc := range cases {
		if _, ok := w.MatchAt(tc.text, tc.pieces, 0, nil, false); ok != tc.want {
			t.Fatalf("Wild.MatchAt(%q, %q) = %v, want %v", tc.text, tc.pieces, ok, tc.want)
		}
	}
}
