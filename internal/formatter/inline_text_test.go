package formatter

import (
	"strings"
	"testing"
)

// Text and the expressions beside it stay together in the body of any tag. In
// a loop or a <cftry> each was put on a line of its own, which put a space into
// a URL, a CSV row or JSON.
func TestTextStaysWithItsExpressions(t *testing.T) {
	for _, tag := range []string{
		"cfloop from=\"1\" to=\"2\" index=\"i\"", "cftry", "cftransaction", "cflock name=\"a\" timeout=\"1\"",
		"cfif a", "cfoutput",
	} {
		name, _, _ := strings.Cut(tag, " ")
		src := "<cfoutput>\n<" + tag + ">\n<p>a</p>\n\"#base#/#slug#\",\nkey:#key#<br>\n</" + name + ">\n</cfoutput>\n"
		opts := testOpts()

		got := formatTwice(t, src, &opts)
		for _, want := range []string{"\"#base#/#slug#\", key:#key#\n"} {
			if !strings.Contains(got, want) {
				t.Errorf("<%s>: no %q in\n%s", tag, want, got)
			}
		}
	}
}

// An expression by itself on several lines keeps them. In an element or a
// <cfif> its arguments were filled like prose.
func TestALoneExpressionKeepsItsLines(t *testing.T) {
	src := "<cfoutput>\n\t<cfif a>\n\n\t\t#render(\n\t\t\tone = 1,\n\t\t\ttwo = 2\n\t\t)#\n\n\t</cfif>\n</cfoutput>\n"
	opts := testOpts()
	opts.UseTabs = true

	if got := formatTwice(t, src, &opts); got != src {
		t.Errorf("got\n%s\nwant\n%s", got, src)
	}
}

// With selfCloseTags off, what follows an unclosed <br> in a tag is not its
// content: it goes on a line of its own the first time, not the second.
func TestWhatFollowsAVoidElementIsNotInIt(t *testing.T) {
	src := "<cfoutput>\n<cfloop array=\"#a#\" item=\"i\">\n<input name=\"a\">\n<input name=\"b\">\nx<br>\n<cfdump var=\"#i#\">\n<cfif i>\nb\n</cfif>\n</cfloop>\n</cfoutput>\n"
	opts := testOpts()
	opts.SelfCloseTags = false

	got := formatTwice(t, src, &opts)
	for line := range strings.Lines(got) {
		if strings.Count(line, "<") > 1 {
			t.Errorf("two tags on the line %q in\n%s", line, got)
		}
	}
}
