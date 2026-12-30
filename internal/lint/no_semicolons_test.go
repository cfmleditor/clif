package lint

import (
	"slices"
	"strings"
	"testing"
)

// CFScript needs no semicolons, and a rule reports the same without them.
func TestRulesReadStatementsWithNoSemicolons(t *testing.T) {
	body := func(s string) string {
		return "component {\n\tfunction f( required any a ){\n" + s + "\n\t}\n}\n"
	}

	for _, tc := range []struct {
		name, code, src string
		want            bool
	}{
		{"two simple conditions", "COMPLEX_BOOLEAN_CHECK", body("x = a && b && c && d;\ny = d && e && f && g;"), false},
		{"one long condition", "COMPLEX_BOOLEAN_CHECK", body("x = a && b && c && d\n&& e && f && g && h;"), true},
		{"a comparison alone", "COMPARE_INSTEAD_OF_ASSIGN", body("var b = 1;\nb == 4;\nreturn b;"), true},
		{"a comparison returned", "COMPARE_INSTEAD_OF_ASSIGN", body("var b = 1;\nreturn b == 4;"), false},
		{"a comparison over two lines", "COMPARE_INSTEAD_OF_ASSIGN", body("var b = c\n== 4;\nreturn b;"), false},
		{"a write in a case's block", "MISSING_VAR", body("switch ( a ) {\ncase 1:\nlocal.x = 1;\nbreak;\ncase 2: {\ncount = 2;\n}\n}"), true},
		{"a write in a default's block", "MISSING_VAR", body("switch ( a ) {\ncase 1:\nbreak;\ndefault: {\ncount = 2;\n}\n}"), true},
		{"a struct's default key", "MISSING_VAR", body("local.x = 1;\nlocal.y = {\ndefault: { count: 2 } };"), false},
	} {
		with := runNativeRule(t, "Thing.cfc", tc.code, tc.src)
		without := runNativeRule(t, "Thing.cfc", tc.code, strings.ReplaceAll(tc.src, ";", ""))

		if len(with) > 0 != tc.want || !slices.Equal(with, without) {
			t.Errorf("%s: with %q, without %q, want a finding: %v", tc.name, with, without, tc.want)
		}
	}
}
