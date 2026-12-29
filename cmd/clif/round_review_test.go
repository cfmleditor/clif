package main

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A path in a report is given from the working directory, one reached through a
// symlink too, and one outside it in full.
func TestReportPathsAreGivenFromTheWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	inside, outside := filepath.Join(dir, "real", "sub", "a.cfm"), filepath.Join(dir, "b.cfm")
	writeTestFile(t, outside, "x")

	if err := os.MkdirAll(filepath.Dir(inside), 0o750); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, inside, "x")
	t.Chdir(filepath.Join(dir, "real"))

	dp := newPathDisplayer()

	for path, want := range map[string]string{inside: "sub/a.cfm", outside: filepath.ToSlash(outside), filepath.Join("sub", "a.cfm"): "sub/a.cfm"} {
		if got := dp.display(path); got != want {
			t.Errorf("%s is shown as %s, want %s", path, got, want)
		}
	}

	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}

	if got := dp.display(filepath.Join(dir, "link", "sub", "a.cfm")); got != "sub/a.cfm" {
		t.Errorf("through a symlink it is shown as %s", got)
	}
}

// The commit log is replaced through a file of its own name: one fixed name was
// shared by two commits at once, and blocked by whatever had it.
func TestTheCommitLogNeedsNoFixedTemporaryName(t *testing.T) {
	log := filepath.Join(t.TempDir(), "commits.log")
	writeTestFile(t, log, "2026-01-01 10:05:00 | - | -------- | PASS | app | --------\n")

	if err := os.Mkdir(log+".tmp", 0o750); err != nil {
		t.Fatal(err)
	}

	if err := fillCommitLog(log, "app", "abc1234", "done"); err != nil {
		t.Fatal(err)
	}

	if data, err := os.ReadFile(log); err != nil || !strings.Contains(string(data), "abc1234") {
		t.Errorf("log = %q (%v)", data, err)
	}
}

// A watcher stopped as it was about to rebuild the map said it was still
// rebuilding it.
func TestAStoppedMapWatcherIsNotSyncing(t *testing.T) {
	w := newMCPMapWatcher(t.TempDir(), "unused.db")
	w.stamps = w.snapshot()
	w.build = func() error {
		t.Error("the map was rebuilt")

		return nil
	}

	w.pending["changed.cfc"] = struct{}{}
	w.dirtySince = time.Now().Add(-time.Hour)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	w.tick(ctx)

	if w.syncing {
		t.Error("it is still marked as syncing")
	}
}

// A project below the server's is linted with its files as they are now, not as
// they were when it was first linted.
func TestMCPLintReadsANestedProjectAgain(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")

	if err := os.Mkdir(nested, 0o750); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(root, ".clif.json"), `{"workspaceName":"outer","workspacePaths":["."]}`)
	writeTestFile(t, filepath.Join(nested, ".clif.json"), `{"workspaceName":"nested","workspacePaths":["."],"linting":{"rules":{"UNRESOLVED":"warning"}}}`)
	writeTestFile(t, filepath.Join(nested, "Thing.cfc"), "component { function other() {} }")
	writeTestFile(t, filepath.Join(nested, "Use.cfc"), "component { function f() { new Thing().go(); } }")

	lint := newMCPLinterWithWorkspace(newMCPWorkspace(root), root)
	unresolved := func() bool {
		t.Helper()

		out, err := lint([]string{nested}, 50)
		if err != nil {
			t.Fatal(err)
		}

		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}

		return strings.Contains(string(data), "UNRESOLVED")
	}

	if !unresolved() {
		t.Fatal("a call of a method that is not there is not reported")
	}

	writeTestFile(t, filepath.Join(nested, "Thing.cfc"), "component { function go() {} }")

	if unresolved() {
		t.Error("the method is still reported as missing after it was added")
	}
}
