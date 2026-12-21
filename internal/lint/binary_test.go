package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// TestABinaryFileIsNotLinted: a zip archive called theme.zip.cfm is not
// source, on disk or as an editor's buffer, while the text beside it is linted.
func TestABinaryFileIsNotLinted(t *testing.T) {
	const text = "<cfset x = 1>\n<cfabort>\n<cfdump var=\"#x#\">\n"

	dir := t.TempDir()
	sources := []report.Source{
		{Path: filepath.Join(dir, "page.cfm"), Content: []byte(text)},
		{Path: filepath.Join(dir, "theme.zip.cfm"), Content: []byte("PK\x03\x04\x00\x00" + strings.Repeat("\xfb\x01\x8e", 20) + text)},
	}

	files := make([]string, 0, len(sources))

	for _, s := range sources {
		if err := os.WriteFile(s.Path, s.Content, 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, s.Path)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")

	for name, lint := range map[string]func() (*report.Run, error){
		"files":   func() (*report.Run, error) { return runner.Lint(context.Background(), files) },
		"content": func() (*report.Run, error) { return runner.LintContent(context.Background(), sources) },
	} {
		run, err := lint()
		if err != nil {
			t.Fatal(err)
		}

		if len(run.Issues) == 0 {
			t.Errorf("%s: the text file has no findings", name)
		}

		if run.TotalFiles != 1 {
			t.Errorf("%s: %d files linted, want 1", name, run.TotalFiles)
		}

		for i := range run.Issues {
			for _, loc := range run.Issues[i].Locations {
				if filepath.Base(loc.File) != "page.cfm" {
					t.Errorf("%s: %s reported in %s", name, run.Issues[i].ID, loc.File)
				}
			}
		}
	}
}

// TestAStrayNULIsStillSource: INVALID_SOURCE_CHARACTER reports a NUL in a
// template, so holding one is not enough to skip the file, nor is being text
// in an older encoding as well.
func TestAStrayNULIsStillSource(t *testing.T) {
	for _, content := range []string{
		"<cfset x = \"a\x00b\">\n",
		"<cfset x = \"caf\xe9\x00\">\n",
		"",
	} {
		if notSource([]byte(content)) {
			t.Errorf("%q taken for a binary file", content)
		}
	}
}
