package parser

import "testing"

func TestSubstitutePlaceholderAndQuoteMatching(t *testing.T) {
	t.Parallel()

	subCases := []struct {
		tmpl     string
		n        int
		captured string
		want     string
	}{
		{"static.Comp", 1, "Ignored", "static.Comp"},
		{"models.$1", 1, "UserService", "models.UserService"},
		{"packages.acme.${1:lower}", 1, "Toolkit", "packages.acme.toolkit"},
		{"packages.${1:upper}.$1", 1, "User", "packages.USER.User"},
		{"models.${10:lower}.$10", 10, "Ten", "models.ten.Ten"},
	}

	for _, tc := range subCases {
		if got := substitutePlaceholder(tc.tmpl, tc.n, tc.captured); got != tc.want {
			t.Errorf("substitutePlaceholder(%q, %d, %q) = %q, want %q", tc.tmpl, tc.n, tc.captured, got, tc.want)
		}
	}

	if !equalFoldNormQuotes(`getBean("`, `getbean('`) {
		t.Error("equalFoldNormQuotes failed on double-quoted prefix")
	}

	if !equalFoldNormQuotes(`getBean('`, `getbean('`) {
		t.Error("equalFoldNormQuotes failed on single-quoted prefix")
	}

	if equalFoldNormQuotes(`getBean("x`, `getbean('y`) {
		t.Error("equalFoldNormQuotes matched mismatched strings")
	}

	if got := indexFoldNormQuotes(`UserService")`, `')`); got != 11 {
		t.Errorf("indexFoldNormQuotes double-quote suffix = %d, want 11", got)
	}

	if got := indexFoldNormQuotes(`UserService')`, `')`); got != 11 {
		t.Errorf("indexFoldNormQuotes single-quote suffix = %d, want 11", got)
	}

	if got := indexFoldNormQuotes(`UserService`, `')`); got != -1 {
		t.Errorf("indexFoldNormQuotes miss = %d, want -1", got)
	}
}
