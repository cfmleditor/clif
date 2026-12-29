package dapsession

import "testing"

func TestCFMLLiteralQuotesNonDecimalNumbers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{"42", "42"},
		{"-3.14", "-3.14"},
		{"1e5", "1e5"},
		{"true", "true"},
		{"nan", `"nan"`},
		{"NaN", `"NaN"`},
		{"Inf", `"Inf"`},
		{"-inf", `"-inf"`},
		{"0x10", `"0x10"`},
		{"1_000", `"1_000"`},
	}

	for _, tc := range cases {
		if got := cfmlLiteral(tc.in); got != tc.want {
			t.Errorf("cfmlLiteral(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
