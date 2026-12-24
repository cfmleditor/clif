package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// A file is written back with the line breaks it has, in the comments and
// queries the formatter copies as in the lines it lays out, and formatting it
// again changes nothing.
func TestFormatOneFileKeepsLineBreaks(t *testing.T) {
	const (
		messy = "<cfif x>\n<!--- a\nb --->\n<cfquery name=\"q\">select 1\nfrom t</cfquery>\n<cfscript>\nx=1; // one\n/* c\nd */\n</cfscript>\n</cfif>\n"
		odd   = "<cfset x=1>\n"
	)

	formatted := func(src string) string {
		path := writeTemp(t, "page.cfm", src)

		for range 2 {
			if err := formatOneFile(path, new(cliOpts()), true, symlinkRule{}); err != nil {
				t.Fatalf("formatOneFile(%q): %v", src, err)
			}
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		content, out, err := formatFile(path, new(cliOpts()))
		if err != nil || !bytes.Equal(content, out) {
			t.Errorf("formatting the result again changes it (%v): %q", err, out)
		}

		return string(after)
	}

	want := formatted(messy)
	if want == messy || strings.Contains(want, "\r") {
		t.Fatalf("the \\n file was not formatted as one: %q", want)
	}

	for _, lineBreak := range []string{"\r\n", "\r"} {
		if got := formatted(strings.ReplaceAll(messy, "\n", lineBreak)); got != strings.ReplaceAll(want, "\n", lineBreak) {
			t.Errorf("with %q got %q", lineBreak, got)
		}
	}

	// A file with both has the one most of its lines have.
	mixed := formatted(strings.ReplaceAll(messy, "\n", "\r\n") + odd)
	if mixed != strings.ReplaceAll(formatted(messy+odd), "\n", "\r\n") {
		t.Errorf("mixed line breaks came out as %q", mixed)
	}
}

func TestFirstDifferentLineCountsEveryLineBreak(t *testing.T) {
	for _, lineBreak := range []string{"\n", "\r\n", "\r"} {
		a, b := strings.Join([]string{"a", "b", "c"}, lineBreak), strings.Join([]string{"a", "b", "d"}, lineBreak)
		if got := firstDifferentLine([]byte(a), []byte(b)); got != 3 {
			t.Errorf("with %q got line %d, want 3", lineBreak, got)
		}
	}
}
