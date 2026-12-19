package lint

import (
	"strings"
	"testing"
)

// An apostrophe in page text opens no string, so it hides no comment after it.
func TestReview655ApostropheInMarkup(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		line int
	}{
		"before a script block":   {"<p>don't upload image/* here</p>\n<cfscript>\n/*\n @CFLintIgnore MISSING_VAR\n*/\ny = 'a';\n</cfscript>\n", 6},
		"before a js block":       {"<p>don't upload image/* here</p>\n<script>\n/*\n @CFLintIgnore MISSING_VAR\n*/\nvar y = 'a';\n</script>\n", 6},
		"on the comment's line":   {"<p>the students' files, image/*</p> <!-- x --> <script> /*\n @CFLintIgnore MISSING_VAR\n*/\nvar y = 'a';\n</script>\n", 4},
		"after a quote left open": {"<p>rock 'n roll image/*</p>\n<script>\n/*\n @CFLintIgnore MISSING_VAR\n*/\nvar y = 'a';\n</script>\n", 6},
	} {
		if !ParseSuppressions(tc.src).IsSuppressed(tc.line, "MISSING_VAR") {
			t.Errorf("%s: line %d not suppressed", name, tc.line)
		}
	}
}

// A script string may run over lines, and a "/*" in it opens nothing.
func TestReview655SlashStarInALongScriptString(t *testing.T) {
	src := "component {\n\ta = \"one\n /* two\";\n\tb = 1;\n/*\n @CFLintIgnore MISSING_VAR\n*/\n\ty = 2;\n}\n"

	s := ParseSuppressions(src)
	if s.IsSuppressed(4, "MISSING_VAR") || !s.IsSuppressed(8, "MISSING_VAR") {
		t.Errorf("line 4 %v, line 8 %v", s.IsSuppressed(4, "MISSING_VAR"), s.IsSuppressed(8, "MISSING_VAR"))
	}
}

// A suppression above a paired tag covers its body past a stray "<!---".
func TestReview655SuppressedBodyAfterAStrayOpener(t *testing.T) {
	src := "<cfset p = find(\"<!---\", s)>\n<!--- @CFLintIgnore CFQUERYPARAM_REQ --->\n" +
		"<cfquery name=\"q\">\nselect * from t\nwhere a = #url.a#\n</cfquery>\n"

	if !ParseSuppressions(src).IsSuppressed(5, "CFQUERYPARAM_REQ") {
		t.Error("the query's body is not suppressed")
	}
}

// Tags that never end, each holding a long value, are not each read to the end
// of the longest tag allowed.
func TestReview655UnclosedTagsWithLongValuesScaleLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling benchmark under -short")
	}

	page := func(n int) string {
		return strings.Repeat(`<input name="password" value="#session.password#" data-x="`+strings.Repeat("x", 1000)+`" `, n)
	}

	assertLinearScaling(t, page(250), page(2000), func(s string) {
		var out []markupTag

		scanMarkupTagsInChunk(s, 0, func(string) bool { return true }, &out, markupChunk)
	})

	// And with every rule: a value here runs to the end of the file.
	assertLinearScaling(t, page(250), page(2000), func(s string) { runAllNativeRulesOnSource(t, "page.cfm", s) })
}
