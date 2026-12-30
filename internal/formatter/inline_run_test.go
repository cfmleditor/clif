package formatter

import (
	"strings"
	"testing"
)

// TestTextStaysAgainstItsMarkup covers text and the markup written against it.
// Each went on a line of its own, and the page showed the line break as a
// space: "3 item s ." for `#n# item<cfif n neq 1>s</cfif>.`.
func TestTextStaysAgainstItsMarkup(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, src, want string }{
		{"a cfif in a word", "<cfoutput>\nYou have #n# item<cfif n neq 1>s</cfif>.\n</cfoutput>", "    You have #n# item<cfif n neq 1>s</cfif>.\n"},
		{"in an element", "<div>\nSee <a href=\"x\">it</a>, <b>bold</b>text.\n</div>", "    <a href=\"x\">it</a>,\n    <b>bold</b>text.\n"},
		{"in a tag's body", "<cfif a>\nx<b>y</b>z\n</cfif>", "    x<b>y</b>z\n"},
		{"two inline elements", "<div>\n<b>a</b><i>b</i>\nc\n</div>", "    <b>a</b><i>b</i>\n"},
		{"a cfoutput", "<div>\n<cfoutput>#host#</cfoutput>/a.cfm\nc\n</div>", "    <cfoutput>#host#</cfoutput>/a.cfm c\n"},
		{"a cfset between", "<div>\na<cfset x = 1>b\nc\n</div>", "    a<cfset x = 1>b c\n"},
		{"a cfset after", "<div>\na<cfset x=1>\nc\n</div>", "    a\n    <cfset x = 1 />\n"},
		{"block elements", "<div>\na<div>b</div>c<br>\n</div>", "    a\n    <div>b</div>\n    c\n    <br />\n"},
		{"tags with nothing between", "<cfset a=1><cfset b=2>\n", "<cfset a = 1 />\n<cfset b = 2 />\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertContains(t, formatStable(t, tt.src+"\n"), tt.want)
		})
	}
}

// TestAStringInAnExpressionIsNotWrapped covers a long line of text with
// expressions in it. It was broken at any space, also one in a string that an
// expression passes on, and two spaces in a string became one.
func TestAStringInAnExpressionIsNotWrapped(t *testing.T) {
	t.Parallel()

	calls := make([]string, 8)
	for i := range calls {
		calls[i] = `#field( label = "First  name", wrap = "div class=controls" )#`
	}

	out := formatStable(t, "<cfoutput>\n"+strings.Join(calls, " and ")+"\n</cfoutput>\n")
	if n := strings.Count(out, calls[0]); n != len(calls) {
		t.Errorf("%d of %d calls are as written:\n%s", n, len(calls), out)
	}

	if strings.Count(out, "\n") < 5 {
		t.Errorf("the text is not wrapped:\n%s", out)
	}
}

// TestAPlainMailKeepsItsLines covers <cfmail>, whose line breaks are sent. They
// were joined, as in a page. In a mail that is HTML they are not shown.
func TestAPlainMailKeepsItsLines(t *testing.T) {
	t.Parallel()

	body := "\nHi #name#,\n\n  Total: 1\n  <cfif a>Paid</cfif>\n"

	for _, open := range []string{`<cfmail to="a" subject="b">`, `<cfmail to="a" type="#kind#">`, `<cfmailpart type="text/plain">`} {
		tag := strings.Fields(strings.Trim(open, "<>"))[0]
		assertContains(t, formatStable(t, open+body+"</"+tag+">\n"), open+body+"</"+tag+">")
	}

	assertContains(t, formatStable(t, "<cfmail to=\"a\" type=\"html\">\n<p>Hi</p>\n<b>x</b>\n</cfmail>\n"), "    <p>Hi</p>\n    <b>x</b>\n")
}
