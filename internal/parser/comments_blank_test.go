package parser

import (
	"strings"
	"testing"
)

// TestBlankCFMLCommentsKeepsOffsets: every comment, nested ones included,
// becomes spaces with its line breaks kept, so the text is as long as before
// and on as many lines; text with no comment comes back unchanged.
func TestBlankCFMLCommentsKeepsOffsets(t *testing.T) {
	sp := func(s string) string { return strings.Repeat(" ", len(s)) }
	nested := "<!--- <!--- in ---> out --->"

	cases := map[string]string{
		"<cfset x = 1>":                          "<cfset x = 1>",
		"<cfset x =<!--- a\r\nb ---> f()>":       "<cfset x =" + sp("<!--- a") + "\r\n" + sp("b --->") + " f()>",
		"<cfset x = f(" + nested + "1)>":         "<cfset x = f(" + sp(nested) + "1)>",
		"<cfset x = 1 <!--- never closed":        "<cfset x = 1 " + sp("<!--- never closed"),
		"<cfset x = 1 <!--- a ---> <!--- b --->": "<cfset x = 1 " + sp("<!--- a --->") + " " + sp("<!--- b --->"),
	}

	for in, want := range cases {
		if got := BlankCFMLComments(in); got != want || len(got) != len(in) {
			t.Errorf("BlankCFMLComments(%q) = %q, want %q", in, got, want)
		}
	}
}
