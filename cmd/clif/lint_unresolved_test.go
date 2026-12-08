package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLintRuleUnresolved: with UNRESOLVED named in linting.rules, `clif lint`
// reports the calls `clif unresolved` reports, an @CFLintIgnore UNRESOLVED
// silences one, `clif check` counts them, and a report `lint --write` keeps
// is their baseline like any rule's. Without it lint reports none.
func TestLintRuleUnresolved(t *testing.T) {
	const page = `<cfset svc = new Service() />
<cfset svc.run() />
<cfset svc.missing() />
<!--- @CFLintIgnore UNRESOLVED --->
<cfset svc.silenced() />
`

	project := func(t *testing.T, linting string) string {
		t.Helper()

		dir := t.TempDir()
		files := map[string]string{
			"Service.cfc": `component { function run() {} }`,
			"page.cfm":    page,
			".clif.json":  `{"workspaceName": "w", "linting": {` + linting + `}, "knownIssues": {"files": [{"file": "lint.txt", "generate": "cflint"}]}}`,
		}

		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		return dir
	}

	const finding = "svc.missing (method 'missing' not found in Service)"

	dir := project(t, `"rules": {"UNRESOLVED": "warning"}`)

	out, code := runClif(t, dir, "lint", "--min-severity", "WARNING", "page.cfm")
	if code != exitCFLintFindings || !strings.Contains(out, "UNRESOLVED] "+finding) {
		t.Errorf("lint with the rule on: exit %d, want %d and %q; output:\n%s", code, exitCFLintFindings, finding, out)
	}

	if strings.Contains(out, "silenced") {
		t.Errorf("lint reported the suppressed call:\n%s", out)
	}

	if out, code := runClif(t, dir, "check", "--checks", "cflint", "--no-baseline", dir); code != exitCheckFailed || !strings.Contains(out, finding) {
		t.Errorf("check with the rule on: exit %d, want %d; output:\n%s", code, exitCheckFailed, out)
	}

	if out, code := runClif(t, dir, "lint", "--write", dir); code != 0 {
		t.Fatalf("lint --write: exit %d; output:\n%s", code, out)
	}

	if report, err := os.ReadFile(filepath.Join(dir, "lint.txt")); err != nil || !strings.Contains(string(report), finding) {
		t.Fatalf("lint --write: the report lacks %q (%v):\n%s", finding, err, report)
	}

	if out, code := runClif(t, dir, "check", "--checks", "cflint", dir); code != 0 {
		t.Errorf("check against the written baseline: exit %d, want 0; output:\n%s", code, out)
	}

	off := project(t, `"rules": {"MISSING_VAR": "warning"}`)
	if out, _ := runClif(t, off, "lint", "page.cfm"); strings.Contains(out, "UNRESOLVED") {
		t.Errorf("lint without the rule reported UNRESOLVED:\n%s", out)
	}
}
