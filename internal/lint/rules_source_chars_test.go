package lint

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestInvalidSourceCharacter: each NUL, and each other C0 control character
// but tab, line feed, form feed and carriage return, is reported at its own
// line and column, saying how to write it as an escape; a line holding many
// reports the first three and counts the rest.
func TestInvalidSourceCharacter(t *testing.T) {
	src := "<cfoutput>\n" +
		"<script>\n" +
		"\tvar sep = \"a\x00b\";\n" + // line 3, column 14
		"\tvar esc = '\x1b';\n" + // line 4, column 13
		"\tvar ok = 'tab\there\fform';\r\n" + // tab, form feed, CRLF: fine
		"\x00\x00\x00\x00\x00\n" + // line 6: three reported, two counted
		"</script>\n" +
		"</cfoutput>\n"

	var got []string

	for _, iss := range runNativeRuleIssues(t, "page.cfm", "INVALID_SOURCE_CHARACTER", src) {
		for _, loc := range iss.Locations {
			got = append(got, fmt.Sprintf("%d:%d %s %s", loc.Line, loc.Column, iss.Severity, loc.Message))
		}
	}

	nul := `NUL byte (U+0000) in source; write it as an escape (\u0000 in JavaScript, Chr(0) in CFML).`
	want := []string{
		"3:14 ERROR " + nul,
		`4:13 ERROR Control character U+001B in source; write it as an escape (\u001b in JavaScript, Chr(27) in CFML).`,
		"6:1 ERROR " + nul,
		"6:2 ERROR " + nul,
		"6:3 ERROR " + nul[:len(nul)-1] + ". (2 more on this line not reported)",
	}

	if !slices.Equal(got, want) {
		t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}

	if issues := runNativeRuleIssues(t, "clean.cfc", "INVALID_SOURCE_CHARACTER", "component {\r\n\tx = \"\t\f\";\r}\n"); len(issues) != 0 {
		t.Errorf("a file with only tab, form feed and line breaks reported %d issues", len(issues))
	}
}

// TestParseErrorNamesAStrayControlCharacter: a NUL in a JavaScript string
// fails the <script> holding it, and the grammar reports the error at the
// tag. PARSE_ERROR keeps that position and says where the NUL is; a parse
// error in a file holding none keeps its plain message.
func TestParseErrorNamesAStrayControlCharacter(t *testing.T) {
	src := "<cfoutput>\n<div>\n<script>\n\tvar a = 1;\n\tvar s = \"x\x00y\";\n</script>\n</div>\n</cfoutput>\n"

	issues := runNativeRuleIssues(t, "page.cfm", "PARSE_ERROR", src)
	if len(issues) == 0 {
		t.Fatal("no PARSE_ERROR for a <script> holding a NUL; the grammar now parses it, so pick a sample that fails")
	}

	want := "Unable to parse CFML syntax: the file contains a NUL byte (U+0000) at line 5, column 12."

	for _, iss := range issues {
		loc := iss.Locations[0]
		if loc.Message != want || iss.Message != want {
			t.Errorf("message %q, want %q", loc.Message, want)
		}

		if loc.Line == 5 {
			t.Errorf("the error moved to the NUL's line; it should stay where the grammar put it")
		}
	}

	if got := issues[0].Locations[0]; got.Line != 3 || got.Column != 1 {
		t.Errorf("first error at %d:%d, want 3:1 (the <script> tag)", got.Line, got.Column)
	}

	plain := runNativeRuleIssues(t, "bad.cfm", "PARSE_ERROR", "<cfoutput>\n<cfif>unclosed\n</cfoutput>\n")
	if len(plain) == 0 {
		t.Fatal("no PARSE_ERROR for an unclosed <cfif>")
	}

	if got := plain[0].Locations[0].Message; got != "Unable to parse CFML syntax." {
		t.Errorf("a file with no control characters got message %q", got)
	}
}
