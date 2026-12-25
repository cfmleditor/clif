package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Mistakes in a config that left lint with nothing to check, and so passing,
// or reporting other than was asked.
func TestLintReportsConfigProblems(t *testing.T) {
	const page = "<cfdump var=\"#url.x#\">\n"

	for name, tc := range map[string]struct {
		config, want string
		code         int
	}{
		"missing folder":      {`{"workspacePaths": ["srcc"]}`, "srcc", 2},
		"one missing folder":  {`{"workspacePaths": ["src", "srcc"]}`, "srcc", 2},
		"misspelled rule":     {`{"linting": {"includes": ["AVOID_USING_CFDUMP"]}}`, "AVOID_USING_CFDUMP, which is not a rule", 0},
		"misspelled override": {`{"linting": {"rules": {"AVOID_USING_CFDUMP": "off"}}}`, "AVOID_USING_CFDUMP, which is not a rule", 1},
		"not a severity":      {`{"linting": {"rules": {"AVOID_USING_CFDUMP_TAG": "eror"}}}`, `"eror"`, 1},
		"not a level":         {`{"linting": {"minSeverity": "HIGH"}}`, `"HIGH"`, 1},
		"not a setting":       {`{"lintng": {}}`, `"lintng" is not a setting`, 1},
		"nothing wrong":       {`{"linting": {"includes": ["avoid_using_cfdump_tag"], "minSeverity": "info", "rules": {"AVOID_USING_CFDUMP_TAG": "error"}}}`, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "src"), 0o750); err != nil {
				t.Fatal(err)
			}

			for path, text := range map[string]string{".clif.json": tc.config, "src/page.cfm": page} {
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			for _, command := range []string{"lint", "check"} {
				out, code := runClif(t, dir, command, "-q", ".")
				if code != tc.code {
					t.Errorf("clif %s: exit %d, want %d\n%s", command, code, tc.code, out)
				}

				if !strings.Contains(out, tc.want) || tc.want == "" && strings.Contains(out, "warning: ") {
					t.Errorf("clif %s does not say %s, or says more:\n%s", command, tc.want, out)
				}
			}

			// What can be read is still linted, unless it is to be written down.
			if name == "one missing folder" {
				if out, _ := runClif(t, dir, "lint", "-q", "."); !strings.Contains(out, "AVOID_USING_CFDUMP_TAG") {
					t.Errorf("the folder that exists was not linted:\n%s", out)
				}

				report := filepath.Join(dir, "lint.txt")
				if out, code := runClif(t, dir, "lint", "--out", report, "."); code != 2 {
					t.Errorf("a report was written without a folder: exit %d\n%s", code, out)
				}

				if _, err := os.Stat(report); err == nil {
					t.Error("the report was written")
				}
			}
		})
	}
}
