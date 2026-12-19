package lint

import (
	"slices"
	"strings"
	"testing"
)

// A '#' that opens no expression must not swallow the tags after it.
func TestReviewFix_StrayHashKeepsLaterTags(t *testing.T) {
	input := "\n<cfoutput><input type=\"password\" value=\"#form.pw#\"></cfoutput>"

	for _, before := range []string{
		`<th title="Ref #:">Ref</th>`,
		`<body bgcolor=#ffffff>`,
		`<a href="x.cfm#tab=">x</a>`,
		`<th title="# of items">n</th>`,
	} {
		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "a.cfm", before+input); len(got) != 1 {
			t.Errorf("after %q: %d findings, want 1", before, len(got))
		}
	}

	bare := "<body bgcolor=#ffffff>\n<input type=password value=#form.pw#>"
	if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "a.cfm", bare); len(got) != 1 {
		t.Errorf("unquoted values: %d findings, want 1", len(got))
	}
}

// A stray '#' whose next '#' lies past the end of its tag, or past a string it
// seems to open, is still a stray.
func TestReviewFix_StrayHashOverATagEnd(t *testing.T) {
	const input = `<input type="password" value="#form.pw#">`

	for _, before := range []string{
		"<div data-x=#foo>\nNo. # of items\n",
		"<a href=\"page.cfm#?x:\">x</a>\n",
		"<a href=\"page.cfm#(a=\">x</a>\n",
	} {
		if got := runSecurityRule(t, "SECRET_IN_FORM_VALUE", "a.cfm", before+input); len(got) != 1 {
			t.Errorf("after %q: %d findings, want 1", before, len(got))
		}
	}
}

// An apostrophe in an unquoted value is a character, not a string.
func TestReviewFix_ApostropheInAnUnquotedValue(t *testing.T) {
	src := "<cfoutput>\n<table><td data-x=it's>a</td></table>\n<a href=\"#encodeForHTML(url.x)#\">x</a>\n</cfoutput>"

	got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "a.cfm", src)
	want := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "a.cfm", strings.Replace(src, "it's", "its", 1))

	if !slices.Equal(got, want) {
		t.Errorf("findings %q, without the apostrophe %q", got, want)
	}
}
