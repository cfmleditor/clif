package parser

import (
	"strings"
	"testing"
)

func TestTheCursorsPlaceInScript(t *testing.T) {
	for _, tc := range []struct {
		src           string
		code, comment bool
	}{
		{"component { x = |1; }", true, false},
		{"component { x = \"a|b\"; }", false, false},
		{"component { /* a|b */ }", true, true},
		{"component { // a|\n }", true, true},
		{"component { /* a */|  }", true, false},
		{"component { x = \"// a|b\"; }", false, false},
		{"<!--- a|b ---><cfset x = 1>", false, true},
		{"<!--- ab ---|><cfset x = 1>", false, true},
		{"<!--- ab --->|<cfset x = 1>", false, false},
		{"<!-- a|b --><cfset x = 1>", false, false},
	} {
		at := strings.IndexByte(tc.src, '|')
		src := tc.src[:at] + tc.src[at+1:]
		line, char := PositionAt(src, at)
		pr := Parse("file:///a.cfm", src)

		if got := pr.InScriptCode(src, line, char); got != tc.code {
			t.Errorf("InScriptCode at %q = %v", tc.src, got)
		}

		if got := pr.InComment(src, line, char); got != tc.comment {
			t.Errorf("InComment at %q = %v", tc.src, got)
		}

		if pr.InComment(src+" ", line, char) {
			t.Errorf("InComment answers for another text than its own, at %q", tc.src)
		}
	}
}
