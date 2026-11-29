package cflint

import (
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// TestReportsSplitByDirectoryAndCarryTheRule covers the report the CLI and the
// server both write: each target gets the issues under its own directory,
// the deepest when they nest, with the rule and severity as the entry's tag,
// and an issue under no target is counted rather than written.
func TestReportsSplitByDirectoryAndCarryTheRule(t *testing.T) {
	root := filepath.FromSlash("/work")
	top := filepath.Join(root, ".cfmleditor-cflint.txt")
	web := filepath.Join(root, "acmeweb", ".cfmleditor-cflint.txt")

	issue := func(line uint32, code, msg string) protocol.Diagnostic {
		return protocol.Diagnostic{
			Range:    protocol.Range{Start: protocol.Position{Line: line, Character: 2}},
			Severity: protocol.DiagnosticSeverityWarning,
			Code:     protocol.String(code),
			Message:  protocol.String(msg),
		}
	}

	found := map[string][]protocol.Diagnostic{
		filepath.Join(root, "acmeweb", "a.cfc"): {issue(9, "MISSING_VAR", "x")},
		filepath.Join(root, "portal", "b.cfm"):  {issue(0, "IMPLICIT_SCOPE", "y")},
		filepath.FromSlash("/elsewhere/c.cfm"):  {issue(0, "X", "z")},
	}

	reports, left := Reports(found, []string{top, web}, "test", "native")
	if left != 1 || len(reports) != 2 {
		t.Fatalf("left %d, reports %d", left, len(reports))
	}

	for _, c := range []struct {
		r    Report
		want string
	}{
		{reports[0], "portal/b.cfm:1:3: [warning IMPLICIT_SCOPE] y\n"},
		{reports[1], "a.cfc:10:3: [warning MISSING_VAR] x\n"},
	} {
		if c.r.Entries != 1 || !strings.HasSuffix(c.r.Content, c.want) {
			t.Errorf("%s: %d entries, content\n%s", c.r.Path, c.r.Entries, c.r.Content)
		}

		if !strings.Contains(c.r.Content, RegenerateHint) {
			t.Errorf("%s: header does not say how to regenerate it", c.r.Path)
		}
	}
}

// TestReportEngine: a report names the engine that wrote it; one from before
// engines were recorded is CFLint's; a file that is no generated report names
// none.
func TestReportEngine(t *testing.T) {
	reports, _ := Reports(nil, []string{filepath.Join(t.TempDir(), "lint.txt")}, "test", "hybrid")

	for _, tc := range []struct{ name, content, want string }{
		{"written now", reports[0].Content, "hybrid"},
		{"legacy", "# CFLint issues across the project, one per line.\n# 1 entries; clif v1.\na.cfm:1:1: [warning X] y\n", "cflint"},
		{"hand-written", "a.cfm:1:1: [warning X] y\n", ""},
		{"header after entries is not read", "a.cfm:1:1: [warning X] y\n# Lint engine: native.\n", ""},
	} {
		if got := ReportEngine(tc.content); got != tc.want {
			t.Errorf("%s: ReportEngine = %q, want %q", tc.name, got, tc.want)
		}
	}
}
