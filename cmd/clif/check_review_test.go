package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// check reads the templates that include a file it is given, as lint does.
func TestReviewCheckSeesAPartialsIncluder(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, ".clif.json"), `{"workspaceName":"t","linting":{"includes":["IMPLICIT_SCOPE"]}}`)
	writeTestFile(t, filepath.Join(dir, "parent.cfm"), "<cfset canCheck = false>\n<cfinclude template=\"partial.cfm\">\n")
	writeTestFile(t, filepath.Join(dir, "partial.cfm"), "<cfoutput><cfif canCheck>x</cfif></cfoutput>\n")

	for _, cmd := range []string{"lint", "check"} {
		out, code := runClif(t, dir, cmd, "partial.cfm")
		if code != 0 || strings.Contains(out, "canCheck") {
			t.Errorf("%s: exit %d\n%s", cmd, code, out)
		}
	}
}

func TestReviewAddedLinesFromCRLFDiff(t *testing.T) {
	diff := "diff --git a/a.cfm b/a.cfm\r\n--- a/a.cfm\r\n+++ b/a.cfm\r\n@@ -3,0 +4,2 @@ x\r\n+one\r\n+two\r\n"
	repo := filepath.FromSlash("/repo")

	if got := parseAddedLines(repo, diff); !got[filepath.Join(repo, "a.cfm")][4] {
		t.Errorf("added lines %v", got)
	}
}

func TestReviewUninstallUnsetsAHooksPathOutsideTheRepository(t *testing.T) {
	repo := gitRepo(t, map[string]string{"page.cfm": "x"})
	outside := filepath.Join(t.TempDir(), "hooks")

	if out, code := runClif(t, repo, "hook", "install", "--dir", outside); code != 0 {
		t.Fatalf("install: exit %d\n%s", code, out)
	}

	if got, _ := git(repo, "config", "--get", "core.hooksPath"); len(got) == 0 {
		t.Fatal("core.hooksPath not set")
	}

	if out, code := runClif(t, repo, "hook", "uninstall", "--dir", outside); code != 0 {
		t.Fatalf("uninstall: exit %d\n%s", code, out)
	}

	if got, _ := git(repo, "config", "--get", "core.hooksPath"); len(got) != 0 {
		t.Errorf("core.hooksPath = %q", got)
	}
}

// A path outside the workspace is answered the same whether or not it exists.
func TestReviewLiveExploreDoesNotSayWhatExistsOutside(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "there.txt"), "x")

	ws := newMCPWorkspace(root)

	answer := func(name string) string {
		_, err := mcpLiveExplore(ws, root, filepath.Join(outside, name), false)
		if err == nil {
			return "no error"
		}

		return strings.ReplaceAll(err.Error(), name, "NAME")
	}

	if there, missing := answer("there.txt"), answer("nope.txt"); there != missing {
		t.Errorf("exists: %q\nmissing: %q", there, missing)
	}
}

// TestReviewQuietCheckIsQuiet: the unresolved check printed its progress and
// the config again under --quiet.
func TestReviewQuietCheckIsQuiet(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, ".clif.json"), `{"workspaceName":"t"}`)
	writeTestFile(t, filepath.Join(dir, "a.cfm"), "<cfset x = 1>\n")

	out, code := runClif(t, dir, "check", "--quiet", "--checks", "unresolved", ".")
	if code != 0 || strings.Contains(out, "Indexing") || strings.Contains(out, "Using config") {
		t.Errorf("exit %d\n%s", code, out)
	}
}
