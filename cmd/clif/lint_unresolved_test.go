package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/testutil"
	"github.com/cfmleditor/clif/internal/vfs"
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

// TestLintRuleUnresolvedMatchesTheReport: the lint rule UNRESOLVED reports, for
// every file of a workspace, exactly the calls `clif unresolved` reports there,
// with the report's own text. Both are built by loadUnresolvedWorkspace; the
// rule's own copy of that setup had drifted from the report's once. The
// project types an argument only from its caller, so the rule must infer
// arguments as the report does by default.
func TestLintRuleUnresolvedMatchesTheReport(t *testing.T) {
	inferred := t.TempDir()

	for name, content := range map[string]string{
		".clif.json":  `{"workspaceName": "parity"}`,
		"Service.cfc": `component { function run() {} }`,
		"Worker.cfc":  "component {\n function work(svc) {\n  arguments.svc.run();\n  arguments.svc.missing();\n }\n}\n",
		"page.cfm":    "<cfset w = new Worker() />\n<cfset w.work(new Service()) />\n",
	} {
		if err := os.WriteFile(filepath.Join(inferred, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for name, root := range map[string]string{"inferred argument": inferred, "testdata": testutil.Testdata()} {
		t.Run(name, func(t *testing.T) {
			want, got := unresolvedReportAndLint(t, root)

			if len(want) == 0 {
				t.Fatal("the report found nothing: the comparison would prove nothing")
			}

			if !slices.Equal(got, want) {
				t.Errorf("the lint rule and the report differ\nlint:\n  %s\nreport:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
			}
		})
	}
}

// unresolvedReportAndLint gives what `clif unresolved` reports over root and
// what the lint rule UNRESOLVED reports for each of its files, alike spelled
// and sorted.
func unresolvedReportAndLint(t *testing.T, root string) (report, lint []string) {
	t.Helper()

	rep, _, _ := scanUnresolved([]string{root}, &unresolvedFlags{})
	if rep.Err != nil {
		t.Fatal(rep.Err)
	}

	for i := range rep.Calls {
		c := &rep.Calls[i]
		report = append(report, fmt.Sprintf("%s:%d: %s (%s)", c.File, c.Line+1, c.CallText(), c.Reason))
	}

	check := lintUnresolved([]string{root})

	for _, file := range cfpath.CollectCFML(vfs.OS{}, []string{root}) {
		content, err := vfs.ReadRegular(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, f := range check(file, content) {
			if f.Pending == nil || f.Pending() {
				lint = append(lint, fmt.Sprintf("%s:%d: %s", file, f.Line, f.Message))
			}
		}
	}

	slices.Sort(report)
	slices.Sort(lint)

	return report, lint
}
