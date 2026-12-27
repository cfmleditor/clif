package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/knownissues"
	"github.com/cfmleditor/clif/internal/unresolved"
	"github.com/cfmleditor/clif/internal/vfs"
)

// checkProject writes a project with one page and, when cfg is not empty, a
// .clif.json holding it, and returns its directory and the page's path.
func checkProject(t *testing.T, cfg, page string) (dir, file string) {
	t.Helper()

	dir = t.TempDir()
	file = filepath.Join(dir, "page.cfm")

	if err := os.WriteFile(file, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}

	if cfg != "" {
		if err := os.WriteFile(filepath.Join(dir, ".clif.json"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir, file
}

// fakeCFLint writes a CFLint stand-in that prints a JSON report holding one
// issue in file per entry of rules, or none, and returns the environment that
// makes clif run it.
func fakeCFLint(t *testing.T, file string, rules ...string) []string {
	t.Helper()

	issues := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		issues = append(issues, map[string]any{
			"severity": "WARNING",
			"id":       r,
			"message":  r,
			"locations": []map[string]any{{
				"file": file, "line": 1, "column": 1, "message": r + " here",
			}},
		})
	}

	report, err := json.Marshal(map[string]any{"version": "fake", "issues": issues, "counts": map[string]int{"totalFiles": 1}})
	if err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	out := filepath.Join(bin, "report.json")

	if err := os.WriteFile(out, report, 0o600); err != nil {
		t.Fatal(err)
	}

	script, body := filepath.Join(bin, "cflint"), "#!/bin/sh\ncat '"+out+"'\n"
	if runtime.GOOS == "windows" {
		script, body = filepath.Join(bin, "cflint.cmd"), "@type \""+out+"\"\r\n"
	}

	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	return []string{"CLIF_CFLINT=" + script}
}

const cleanPage = "<cfset x = 1 />\n"

// cflintEngine is a config that picks the CFLint engine, for the tests that
// drive a fakeCFLint: native is the default and never runs it.
const cflintEngine = `{"workspaceName": "w", "linting": {"engine": "cflint"}}`

// TestCheckRunsCFLintByDefault: with no check block, lint is the check, a
// finding fails it with 1, and none passes.
func TestCheckRunsCFLintByDefault(t *testing.T) {
	dir, file := checkProject(t, cflintEngine, cleanPage)

	out, code := runClifEnv(t, dir, fakeCFLint(t, file, "MISSING_VAR"), "check", dir)
	if code != exitCheckFailed || !strings.Contains(out, "[lint MISSING_VAR]") || !strings.Contains(out, "lint        FAIL") {
		t.Errorf("a lint finding: exit %d, want %d naming it; output:\n%s", code, exitCheckFailed, out)
	}

	out, code = runClifEnv(t, dir, fakeCFLint(t, file), "check", dir)
	if code != 0 || !strings.Contains(out, "check passed") {
		t.Errorf("no lint findings: exit %d, want 0; output:\n%s", code, out)
	}
}

// TestCheckSelection: the config's checks list replaces the default, so lint
// (which would fail here, being unavailable) does not run, and --checks
// replaces the config's list.
func TestCheckSelection(t *testing.T) {
	dir, _ := checkProject(t, `{"workspaceName": "w", "linting": {"engine": "cflint"}, "check": {"checks": ["scan"]}}`, cleanPage)
	noCFLint := []string{"CLIF_CFLINT=" + filepath.Join(dir, "missing")}

	out, code := runClifEnv(t, dir, noCFLint, "check", dir)
	if code != 0 || !strings.Contains(out, "scan ") || strings.Contains(out, "lint ") {
		t.Errorf("checks [scan]: exit %d, want 0 with only scan run; output:\n%s", code, out)
	}

	out, code = runClifEnv(t, dir, noCFLint, "check", "--checks", "scan,cflint", dir)
	if code != exitCheckError || !strings.Contains(out, "lint        ERROR") {
		t.Errorf("--checks scan,cflint (legacy alias) with linter missing: exit %d, want %d; output:\n%s", code, exitCheckError, out)
	}

	if out, code := runClif(t, dir, "check", "--checks", "bogus", dir); code != exitCheckError || !strings.Contains(out, "no check named bogus") {
		t.Errorf("an unknown check: exit %d, want %d naming it; output:\n%s", code, exitCheckError, out)
	}

	empty, _ := checkProject(t, `{"check": {"checks": []}}`, cleanPage)
	if out, code := runClif(t, empty, "check", empty); code != exitCheckError || !strings.Contains(out, "nothing to check") {
		t.Errorf("an empty checks list: exit %d, want %d; output:\n%s", code, exitCheckError, out)
	}
}

// TestCheckThresholds: scan fails on a parse error unless maxFindings allows
// it, and format fails on a file it would change.
func TestCheckThresholds(t *testing.T) {
	broken := "<cfif x>\n<cfset y = >\n"

	dir, _ := checkProject(t, `{"workspaceName": "w"}`, broken)
	if out, code := runClif(t, dir, "check", "--checks", "scan", dir); code != exitCheckFailed || !strings.Contains(out, "[scan cfml]") {
		t.Errorf("a parse error: exit %d, want %d; output:\n%s", code, exitCheckFailed, out)
	}

	dir, _ = checkProject(t, `{"workspaceName": "w", "check": {"scan": {"maxFindings": 100}}}`, broken)
	if out, code := runClif(t, dir, "check", "--checks", "scan", dir); code != 0 {
		t.Errorf("a parse error under maxFindings: exit %d, want 0; output:\n%s", code, out)
	}

	dir, _ = checkProject(t, `{"workspaceName": "w"}`, "<CFSET x = 1>\n")
	if out, code := runClif(t, dir, "check", "--checks", "format", dir); code != exitCheckFailed || !strings.Contains(out, "page.cfm:1: [format] would be reformatted") {
		t.Errorf("an unformatted file: exit %d, want %d; output:\n%s", code, exitCheckFailed, out)
	}

	dir, _ = checkProject(t, `{"workspaceName": "w"}`, cleanPage)
	if out, code := runClif(t, dir, "check", "--checks", "format", dir); code != 0 {
		t.Errorf("a formatted file: exit %d, want 0; output:\n%s", code, out)
	}
}

// Read failures make a scan untrustworthy, even when its findings fit the
// threshold. Keep inspecting other files so their findings are still reported.
func TestCheckScanReadFailureIsAnError(t *testing.T) {
	dir, _ := checkProject(t, `{"check":{"scan":{"maxFindings":100}}}`, "<cfif x>\n<cfset y = >\n")
	large := filepath.Join(dir, "a-large.cfm")

	f, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}

	if err := f.Truncate(vfs.MaxFileSize + 1); err != nil {
		_ = f.Close()

		t.Fatal(err)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	out, code := runClif(t, dir, "check", "-q", "--checks", "scan", "--format", "json", dir)
	if code != exitCheckError {
		t.Errorf("scan exit %d, want %d; output:\n%s", code, exitCheckError, out)
	}

	var report struct {
		Checks []checkResult `json:"checks"`
		Passed bool          `json:"passed"`
	}

	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v; output:\n%s", err, out)
	}

	if report.Passed || len(report.Checks) != 1 {
		t.Fatalf("report = %+v, want one unsuccessful check", report)
	}

	res := &report.Checks[0]
	if res.Status != checkError || res.Skipped != 1 || res.Files != 2 || len(res.Findings) == 0 {
		t.Errorf("scan = %+v, want error, one skipped file, and the other file's findings", res)
	}

	if !strings.Contains(res.Error, large) || !strings.Contains(res.Error, vfs.ErrTooLarge.Error()) {
		t.Errorf("scan error %q does not identify the file and read failure", res.Error)
	}
}

// A directory the scan cannot enumerate must not disappear from coverage and
// leave a passing result, even when the files it can read are clean.
func TestCheckScanWalkFailureIsAnError(t *testing.T) {
	dir, _ := checkProject(t, "", cleanPage)

	blocked := filepath.Join(dir, "blocked")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(blocked, "broken.cfm"), []byte("<cfif x>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })

	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}

	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("this account can read directories without permission")
	}

	out, code := runClif(t, dir, "check", "-q", "--checks", "scan", "--format", "json", dir)
	if code != exitCheckError {
		t.Errorf("scan exit %d, want %d; output:\n%s", code, exitCheckError, out)
	}

	var report struct {
		Checks []checkResult `json:"checks"`
		Passed bool          `json:"passed"`
	}

	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v; output:\n%s", err, out)
	}

	if report.Passed || len(report.Checks) != 1 {
		t.Fatalf("report = %+v, want one unsuccessful check", report)
	}

	res := &report.Checks[0]
	if res.Status != checkError || res.Files != 1 || !strings.Contains(res.Error, blocked) {
		t.Errorf("scan = %+v, want error naming the unreadable directory and one readable file", res)
	}
}

// TestCheckCFLintBaseline: a finding the generated CFLint report lists is not
// counted; --no-baseline and "baseline": "none" count it; a named baseline
// that does not exist is an error.
func TestCheckCFLintBaseline(t *testing.T) {
	cfg := `{"workspaceName": "w", "linting": {"engine": "cflint"}, "knownIssues": {"files": [{"file": "cflint.txt", "generate": "cflint"}]}}`
	dir, file := checkProject(t, cfg, cleanPage)
	env := fakeCFLint(t, file, "MISSING_VAR")

	if err := os.WriteFile(filepath.Join(dir, "cflint.txt"), []byte("page.cfm:1:1: [warning MISSING_VAR] MISSING_VAR here\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, code := runClifEnv(t, dir, env, "check", dir)
	if code != 0 || !strings.Contains(out, "1 more in the baseline") {
		t.Errorf("a baselined finding: exit %d, want 0; output:\n%s", code, out)
	}

	if out, code := runClifEnv(t, dir, env, "check", "--no-baseline", dir); code != exitCheckFailed {
		t.Errorf("--no-baseline: exit %d, want %d; output:\n%s", code, exitCheckFailed, out)
	}

	dir, file = checkProject(t, `{"workspaceName": "w", "linting": {"engine": "cflint"}, "check": {"cflint": {"baseline": "missing.txt"}}}`, cleanPage)
	if out, code := runClifEnv(t, dir, fakeCFLint(t, file), "check", dir); code != exitCheckError || !strings.Contains(out, "baseline") {
		t.Errorf("a missing baseline: exit %d, want %d; output:\n%s", code, exitCheckError, out)
	}
}

// TestCheckFollowsTheBaselineEngine: a config that names no engine lints
// with native, unless its lint baseline was written by CFLint (a report from
// before engines were recorded): then check lints with CFLint, so findings
// match the baseline's wording, and warns how to move to native.
func TestCheckFollowsTheBaselineEngine(t *testing.T) {
	cfg := `{"workspaceName": "w", "knownIssues": {"files": [{"file": "lint.txt", "generate": "lint"}]}}`
	dir, file := checkProject(t, cfg, cleanPage)
	env := fakeCFLint(t, file, "MISSING_VAR")

	legacy := "# CFLint issues across the project, one per line: path:line:col: [severity RULE] message.\n" +
		"page.cfm:1:1: [warning MISSING_VAR] MISSING_VAR here\n"
	if err := os.WriteFile(filepath.Join(dir, "lint.txt"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	out, code := runClifEnv(t, dir, env, "check", dir)
	if code != 0 || !strings.Contains(out, "1 more in the baseline") || !strings.Contains(out, "written by the cflint engine") {
		t.Errorf("a CFLint baseline, no engine configured: exit %d, want 0 linting with cflint and a warning; output:\n%s", code, out)
	}

	native := strings.Replace(legacy, "message.\n", "message.\n# Lint engine: native.\n", 1)
	if err := os.WriteFile(filepath.Join(dir, "lint.txt"), []byte(native), 0o600); err != nil {
		t.Fatal(err)
	}

	// Native ignores the fake CFLint, and its own finding on this page is
	// not the baselined one.
	out, _ = runClifEnv(t, dir, env, "check", dir)
	if strings.Contains(out, "written by the") || strings.Contains(out, "MISSING_VAR") {
		t.Errorf("a native baseline: want native with no warning; output:\n%s", out)
	}
}

// TestCheckJSONOutput: --format json is one document saying whether the run
// passed, with each check's findings.
func TestCheckJSONOutput(t *testing.T) {
	dir, file := checkProject(t, cflintEngine, cleanPage)

	out, code := runClifEnv(t, dir, fakeCFLint(t, file, "A", "B"), "check", "-q", "--format", "json", dir)
	if code != exitCheckFailed {
		t.Fatalf("exit %d, want %d; output:\n%s", code, exitCheckFailed, out)
	}

	// The child's stderr is in the output too; the document is the last line.
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("no JSON in output:\n%s", out)
	}

	var doc struct {
		Checks []checkResult `json:"checks"`
		Passed bool          `json:"passed"`
	}

	if err := json.Unmarshal([]byte(out[start:]), &doc); err != nil {
		t.Fatalf("%v; output:\n%s", err, out)
	}

	if doc.Passed || len(doc.Checks) != 1 || doc.Checks[0].Status != checkFail || len(doc.Checks[0].Findings) != 2 {
		t.Errorf("doc = %+v, want cflint failed with two findings", doc)
	}
}

func TestGithubAnnotationEscapes(t *testing.T) {
	got := githubAnnotation("cflint", &checkFinding{File: "a,b.cfm", Line: 3, Column: 2, Rule: "R", Message: "50% off\nnow"})

	want := "::error file=a%2Cb.cfm,line=3,col=2,title=clif cflint R::50%25 off%0Anow"
	if got != want {
		t.Errorf("githubAnnotation = %q, want %q", got, want)
	}
}

// TestSubtractUnresolvedMatchesByTextNotLine: a call the baseline lists is
// dropped wherever it now is, and each entry drops one call.
func TestSubtractUnresolvedMatchesByTextNotLine(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.cfc")

	calls := []unresolved.Call{
		{File: file, Line: 9, Variable: "svc", Function: "go", Reason: "no ref"},
		{File: file, Line: 20, Variable: "svc", Function: "go", Reason: "no ref"},
		{File: file, Line: 30, Function: "other", Reason: "not found"},
	}
	baseline := knownissues.Parse("a.cfc:2: svc.go (no ref)\n", dir)

	kept, matched := subtractUnresolved(calls, baseline)
	if matched != 1 || len(kept) != 2 || kept[1].Function != "other" {
		t.Errorf("kept %+v, matched %d; want one svc.go dropped", kept, matched)
	}
}

// TestAKnownUnresolvedCallStaysKnownAcrossAnEdit: a call added under a base
// that does not resolve changed the text of the entry for that base, and a new
// call like a known one was reported at the known one's line.
func TestAKnownUnresolvedCallStaysKnownAcrossAnEdit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "#x", "a.cfc")

	before := []unresolved.Call{
		{File: file, Line: 0, Function: "a.Base", Reason: "base component does not resolve; 2 inherited calls not checked"},
		{File: file, Line: 9, Variable: "svc", Function: "go", Reason: "no ref"},
		{File: file, Line: 12, Variable: "[x] y", Function: "go", Reason: "no ref"},
	}

	var written strings.Builder

	unresolved.WriteKnownIssues(&written, before, dir, false, "", "")
	baseline := knownissues.Parse(written.String(), dir)

	after := slices.Clone(before)
	after[0].Reason = "base component does not resolve; 3 inherited calls not checked"
	after = slices.Insert(after, 1, unresolved.Call{File: file, Line: 2, Variable: "svc", Function: "go", Reason: "no ref"})
	after = append(after, unresolved.Call{File: file, Line: 40, Variable: "svc", Function: "go", Reason: "no ref"})

	kept, matched := subtractUnresolved(after, baseline)
	if matched != 3 || len(kept) != 2 || kept[0].Line != 2 || kept[1].Line != 40 {
		t.Errorf("matched %d, kept %+v; want the calls on lines 2 and 40\n%s", matched, kept, written.String())
	}
}
