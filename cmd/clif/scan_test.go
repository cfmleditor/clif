package main

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"
)

func TestWriteScanMarkdownAndJSON(t *testing.T) {
	errs := []scanError{
		{
			file:    "views/broken.cfm",
			lang:    "cfml",
			message: `parse error near "<cfif>"`,
			source:  "<cfif>unclosed",
			line:    2,
			col:     1,
		},
	}

	var md bytes.Buffer
	if err := writeScanMarkdown(&md, errs, 5); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"# Parse Errors", "Scanned 5 files: 1 parse error(s) in 1 file(s).", "## `views/broken.cfm` (1)", "`views/broken.cfm:2:1`", "<cfif>unclosed"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown report missing %q:\n%s", want, md.String())
		}
	}

	var raw bytes.Buffer
	if err := writeScanJSON(&raw, errs, 5); err != nil {
		t.Fatal(err)
	}

	var decoded struct {
		Scanned     int `json:"scanned"`
		FailedFiles int `json:"failedFiles"`
		Errors      []struct {
			File   string `json:"file"`
			Line   int    `json:"line"`
			Col    int    `json:"col"`
			Source string `json:"source"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, raw.String())
	}

	if decoded.Scanned != 5 || decoded.FailedFiles != 1 || len(decoded.Errors) != 1 || decoded.Errors[0].Source != "<cfif>unclosed" {
		t.Errorf("unexpected json output: %+v", decoded)
	}
}

// TestParseErrorsNameAStrayControlCharacter: a NUL in a JavaScript string
// fails the <script> holding it, and the error is reported at the tag. clif
// scan keeps that position and adds where the NUL is. The comment keeps the
// NUL past the window in which a NUL makes the file binary, as in the page
// this was found in, where it sat a thousand lines down.
func TestParseErrorsNameAStrayControlCharacter(t *testing.T) {
	src := "<!--- " + strings.Repeat("x", 9000) + " --->\n" +
		"<cfoutput>\n<div>\n<script>\n\tvar a = 1;\n\tvar s = \"x\x00y\";\n</script>\n</div>\n</cfoutput>\n"

	errs := parseErrors("page.cfm", []byte(src))
	if len(errs) == 0 {
		t.Fatal("no parse error for a <script> holding a NUL; the grammar now parses it, so pick a sample that fails")
	}

	const hint = "; the file contains a NUL byte (U+0000) at line 6, column 12"

	for i := range errs {
		if !strings.HasSuffix(errs[i].message, hint) {
			t.Errorf("message %q does not end %q", errs[i].message, hint)
		}
	}

	if errs[0].line != 4 || errs[0].col != 1 {
		t.Errorf("first error at %d:%d, want 4:1 (the <script> tag)", errs[0].line, errs[0].col)
	}

	for _, e := range parseErrors("bad.cfm", []byte("<cfoutput>\n<cfif>unclosed\n</cfoutput>\n")) {
		if strings.Contains(e.message, "the file contains") {
			t.Errorf("a file with no control characters got message %q", e.message)
		}
	}
}
