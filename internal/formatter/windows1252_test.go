package formatter

import (
	"strings"
	"testing"
)

// A file saved in Windows-1252 has bytes that are no character of UTF-8. The
// formatter lays it out as it does the same text in ASCII and copies each of
// those bytes; it used to write some as U+FFFD, which lost the letter or, with
// the whitespace guard on, had the file refused.
func TestFormatKeepsBytesThatAreNotUTF8(t *testing.T) {
	t.Parallel()

	const src = `<meta content="Cont~nt  pow">
<p title="a ~
  b">C~t   x</p>
<cf_foo ~T="1" B~="2">
<cfquery name="q">SELECT a~ AS B~, '~' FROM Soci~T~ WHERE COUNT(C~)=1</cfquery>
<cfscript>x="~ y";y=foo(a="~ b"); // ~
</cfscript>
`

	// With the guard on, a letter lost has the file refused.
	for _, guarded := range []bool{true, false} {
		opts := corpusOptions()
		opts.WhitespaceOnly = guarded

		in := strings.ReplaceAll(src, "~", "\xe9")

		out := mustFormatWith(t, in, &opts)
		if strings.Contains(out, "\ufffd") || strings.Count(out, "\xe9") != strings.Count(in, "\xe9") {
			t.Errorf("guard %v: got %q", guarded, out)
		}
	}
}

func TestLowerTextKeepsBytesThatAreNotUTF8(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{"A\xc9B": "a\xc9b", "AÉB": "aéb", "ab": "ab"} {
		if got := lowerText(in); got != want {
			t.Errorf("lowerText(%q) = %q, want %q", in, got, want)
		}
	}
}
