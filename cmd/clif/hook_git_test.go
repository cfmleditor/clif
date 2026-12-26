package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A .gitattributes that hides a file's diff does not hide its findings.
func TestChangedLinesOfAFileWithNoDiff(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		"page.cfm":       "<cfdump var=\"#old#\">\n",
		".gitattributes": "*.cfm -diff\n",
	})

	writeTestFile(t, filepath.Join(repo, "page.cfm"), "<cfdump var=\"#old#\">\n<cfdump var=\"#new#\">\n")
	gitIn(t, repo, "add", "-A")

	out, code := runClif(t, repo, "lint", "--staged", "--changed-lines", "-q")
	if code != exitCFLintFindings || !strings.Contains(out, "page.cfm:2:") || strings.Contains(out, "page.cfm:1:") {
		t.Errorf("exit %d, want %d and line 2 alone:\n%s", code, exitCFLintFindings, out)
	}
}

func TestHookInstallNamesTheHooksItStops(t *testing.T) {
	repo := gitRepo(t, map[string]string{"page.cfm": "x"})

	hook := filepath.Join(repo, ".git", "hooks", "pre-push")
	writeTestFile(t, hook, "#!/bin/sh\n")

	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}

	if out, code := runClif(t, repo, "hook", "install"); code != 0 || !strings.Contains(out, "No longer run: pre-push.") {
		t.Errorf("exit %d, want 0 and pre-push named:\n%s", code, out)
	}

	if out, _ := runClif(t, repo, "hook", "install"); strings.Contains(out, "No longer run") {
		t.Errorf("a second install stops nothing:\n%s", out)
	}
}

func TestAHookGitWouldIgnoreIsNotOK(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}

	repo := gitRepo(t, map[string]string{".cflintrc": "{}"})
	hook := filepath.Join(repo, ".githooks", "pre-commit")

	writeTestFile(t, hook, "#!/bin/sh\n")

	if err := os.Chmod(hook, 0o600); err != nil {
		t.Fatal(err)
	}

	if out, code := runClif(t, repo, "hook", "install", "--force"); code != 0 {
		t.Fatalf("install: exit %d\n%s", code, out)
	}

	if info, err := os.Stat(hook); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("mode = %v, %v; want it executable", info.Mode(), err)
	}

	if out, code := runClif(t, repo, "hook", "check"); code != 0 {
		t.Errorf("check: exit %d\n%s", code, out)
	}

	if err := os.Chmod(hook, 0o600); err != nil {
		t.Fatal(err)
	}

	if out, code := runClif(t, repo, "hook", "check"); code != exitCFLintFindings {
		t.Errorf("check of a hook git ignores: exit %d, want %d\n%s", code, exitCFLintFindings, out)
	}
}
