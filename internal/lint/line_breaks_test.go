package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestABareCarriageReturnEndsALine: a file with classic Mac line endings (a
// CR alone) has as many lines to the lint report as to CFLint and the editor,
// which the LSP has end at \r, \n or \r\n. It was one line, every finding on
// line 1 at a column counted from the top of the file. A CRLF still ends one
// line, not two, and the same file with any of the three endings reports the
// same position and line count.
func TestABareCarriageReturnEndsALine(t *testing.T) {
	lines := []string{
		"component {",
		"\tfunction f(x) {",
		"\t\tif (x) return 1;",
		"\t\treturn 0;",
		"\t}",
		"}",
	}

	for _, eol := range []string{"\n", "\r\n", "\r"} {
		dir := t.TempDir()
		rc := `{"inheritParent": false, "includes": [{"code": "IF_WITHOUT_BRACES"}]}`

		if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
			t.Fatal(err)
		}

		file := filepath.Join(dir, "c.cfc")
		if err := os.WriteFile(file, []byte(strings.Join(lines, eol)+eol), 0o600); err != nil {
			t.Fatal(err)
		}

		run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		if len(run.Issues) != 1 {
			t.Fatalf("eol %q: %d issues, want 1", eol, len(run.Issues))
		}

		if loc := run.Issues[0].Locations[0]; loc.Line != 3 || loc.Column != 3 {
			t.Errorf("eol %q: finding at %d:%d, want 3:3", eol, loc.Line, loc.Column)
		}

		if run.TotalLines != len(lines) {
			t.Errorf("eol %q: %d lines, want %d", eol, run.TotalLines, len(lines))
		}
	}
}

// TestNormalizeLineBreaksLeavesCRLFUncopied: a file with no bare CR, the
// usual case, is linted from its own bytes; one with a bare CR gets a line
// feed in its place and keeps every offset.
func TestNormalizeLineBreaksLeavesCRLFUncopied(t *testing.T) {
	crlf := []byte("a\r\nb\r\n")
	if got := normalizeLineBreaks(crlf); &got[0] != &crlf[0] {
		t.Error("a CRLF file was copied")
	}

	if got := string(normalizeLineBreaks([]byte("a\r\nb\rc\r"))); got != "a\r\nb\nc\n" {
		t.Errorf("normalizeLineBreaks = %q, want %q", got, "a\r\nb\nc\n")
	}
}
