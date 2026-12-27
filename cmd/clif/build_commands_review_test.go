package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

const dumpRule = `{"rule":[],"includes":[{"code":"AVOID_USING_CFDUMP_TAG"}]}`

const dumpLine = "<cfdump var=\"#x#\">\n"

// A baseline covers the whole project. A run over some of it cannot say that
// the rest of its entries are gone.
func TestABaselineEntryIsGoneOnlyWhenItWasLookedFor(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		".cflintrc": dumpRule, "a.cfm": dumpLine, "b.cfm": dumpLine, "c.cfm": dumpLine,
	})
	base := filepath.Join(repo, "base.txt")

	if out, code := runClif(t, repo, "lint", "--out", base, repo); code != 0 {
		t.Fatalf("writing the baseline: exit %d\n%s", code, out)
	}

	writeTestFile(t, filepath.Join(repo, "a.cfm"), "<cfset x = 1>\n")
	gitIn(t, repo, "add", "a.cfm")

	for _, c := range []struct {
		args []string
		want string
		not  []string
	}{
		{[]string{"--staged"}, "a.cfm:1:", []string{"b.cfm:1:", "c.cfm:1:"}},
		{[]string{"b.cfm"}, "", []string{"no longer found"}},
		{[]string{"--staged", "--changed-lines"}, "", []string{"no longer found"}},
		{[]string{"--rules", "MISSING_VAR", "."}, "", []string{"no longer found"}},
		{[]string{"--min-severity", "ERROR", "."}, "", []string{"no longer found"}},
		{[]string{"."}, "clif lint --out", []string{"b.cfm:1:", "clif cflint"}},
	} {
		out, code := runClif(t, repo, append([]string{"lint", "--baseline", base, "--format", "text"}, c.args...)...)
		if code != 0 || !strings.Contains(out, c.want) {
			t.Errorf("%v: exit %d, want 0 and %q:\n%s", c.args, code, c.want, out)
		}

		for _, n := range c.not {
			if strings.Contains(out, n) {
				t.Errorf("%v: says %q:\n%s", c.args, n, out)
			}
		}
	}

	if err := os.Remove(filepath.Join(repo, "c.cfm")); err != nil {
		t.Fatal(err)
	}

	if out, _ := runClif(t, repo, "lint", "--baseline", base, "--format", "text", "."); !strings.Contains(out, "c.cfm:1:") {
		t.Errorf("the entry of a deleted file is not listed as gone:\n%s", out)
	}
}

// A baseline reached through a symlink lists the same files.
func TestABaselineMatchesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	link := filepath.Join(dir, "link")

	writeTestFile(t, filepath.Join(app, ".cflintrc"), dumpRule)
	writeTestFile(t, filepath.Join(app, "a.cfm"), dumpLine)

	if err := os.Symlink(app, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	if out, code := runClif(t, app, "lint", "--out", filepath.Join(app, "base.txt"), app); code != 0 {
		t.Fatalf("writing the baseline: exit %d\n%s", code, out)
	}

	if out, code := runClif(t, dir, "lint", "--baseline", filepath.Join(link, "base.txt"), app); code != 0 {
		t.Errorf("every finding is new through a link: exit %d\n%s", code, out)
	}
}

// The user's git settings change what git diff says; a run is the same under
// any of them.
func TestStagedLintDoesNotDependOnGitSettings(t *testing.T) {
	lines := strings.Repeat("line\n", 30)
	repo := gitRepo(t, map[string]string{
		".cflintrc": dumpRule, "near.cfm": "one\n" + dumpLine + "three\n", "old.cfm": dumpLine + lines,
	})

	writeTestFile(t, filepath.Join(repo, "near.cfm"), "ONE\n"+dumpLine+"THREE\n")
	gitIn(t, repo, "mv", "old.cfm", "new.cfm")
	writeTestFile(t, filepath.Join(repo, "new.cfm"), dumpLine+lines+"more\n")
	gitIn(t, repo, "add", "-A")

	for _, set := range [][2]string{
		{"diff.interHunkContext", "9"},
		{"diff.renames", "false"},
		{"diff.renames", "copies"},
		{"diff.noprefix", "true"},
		{"diff.mnemonicPrefix", "true"},
		{"diff.context", "5"},
		{"color.ui", "always"},
	} {
		gitIn(t, repo, "config", set[0], set[1])

		if out, code := runClif(t, repo, "lint", "--staged", "--changed-lines"); code != 0 {
			t.Errorf("%s=%s: exit %d for findings on lines not changed:\n%s", set[0], set[1], code, out)
		}

		gitIn(t, repo, "config", "--unset", set[0])
	}
}

// A symlink replaced by a file has the file's content to lint.
func TestStagedLintReadsAFileThatWasASymlink(t *testing.T) {
	repo := gitRepo(t, map[string]string{".cflintrc": dumpRule, "a.cfm": "x\n"})
	path := filepath.Join(repo, "b.cfm")

	if err := os.Symlink("a.cfm", path); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "link")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, path, dumpLine)
	gitIn(t, repo, "add", "-A")

	for _, args := range [][]string{{"--staged"}, {"--staged", "--changed-lines"}} {
		if out, code := runClif(t, repo, append([]string{"lint"}, args...)...); code != exitCFLintFindings || !strings.Contains(out, "b.cfm:1:") {
			t.Errorf("%v: exit %d, want the finding in b.cfm:\n%s", args, code, out)
		}
	}
}

// Every form of suppression the native engine honours is counted, under one
// name for a rule however it is written.
func TestSuppressionsCountsCFLintDisable(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.cfm"), "<!--- CFLINT-DISABLE MISSING_VAR, GLOBAL_VAR --->\n<cfset x = 1>\n<!--- cflint-disable --->\n<cfset y = 1>\n<!--- @CFLintIgnore missing_var --->\n")

	out, code := runClif(t, dir, "suppressions", "--format=json", dir)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}

	var got report.Suppressions
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	if got.Total != 4 || got.Rules["MISSING_VAR"] != 2 || got.Rules["GLOBAL_VAR"] != 1 || got.Rules["LINE"] != 1 {
		t.Errorf("counts = %+v", got)
	}

	// A baseline from before the names were put in capitals still holds.
	base := filepath.Join(dir, "base.json")
	writeTestFile(t, base, `{"total":4,"files":1,"byRule":{"MISSING_VAR":1,"missing_var":1,"GLOBAL_VAR":1,"LINE":1}}`)

	if out, code := runClif(t, dir, "suppressions", "--baseline="+base, dir); code != 0 {
		t.Errorf("exit %d against a baseline with the same counts\n%s", code, out)
	}
}

func TestUnresolvedDiffLinesUpTwoCheckouts(t *testing.T) {
	dir := t.TempDir()

	for _, c := range []string{"old", "new"} {
		writeTestFile(t, filepath.Join(dir, c, "src", "a.cfc"), "component { function f() { zork( 1 ); } }\n")

		file := filepath.ToSlash(filepath.Join(dir, c, "src", "a.cfc"))
		writeTestFile(t, filepath.Join(dir, c+".json"), `[{"file":"`+file+`","line":0,"function":"zork","reason":"no qualifier, not in file","text":""}]`)
	}

	t.Chdir(dir)

	// Relative roots, as they are typed.
	out := captureStdout(t, func() { cmdUnresolvedDiff([]string{"--root", "old", "--root", "new", "old.json", "new.json"}) })
	if !strings.Contains(out, "removed     0  added     0") {
		t.Errorf("two checkouts of one project differ:\n%s", out)
	}
}

// Columns count what an editor counts, not bytes, on a line with a dash or an
// accented letter before the place.
func TestScanColumnsCountCharacters(t *testing.T) {
	errs := parseErrors("a.cfm", []byte("<cfset a = \"é — ü\"><cfscript>b = \"é\"; if ( { </cfscript>\n"))
	if len(errs) == 0 {
		t.Fatal("no parse error")
	}

	const before = "<cfset a = \"é — ü\"><cfscript>b = \"é\"; "

	for _, e := range errs {
		if e.lang == "cfscript" && (e.line != 1 || e.col < len([]rune(before))-12 || e.col > len([]rune(before))+10 || !strings.HasPrefix(e.source, "<cfset")) {
			t.Errorf("reported at %d:%d (%s), want column about %d of the file's own line", e.line, e.col, e.source, len([]rune(before)))
		}
	}
}
