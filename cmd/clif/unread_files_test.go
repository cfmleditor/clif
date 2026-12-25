package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A file that cannot be read does not hide what the others hold, and does not
// pass for a clean one.
func TestAFileThatCannotBeReadDoesNotStopTheRest(t *testing.T) {
	dir := t.TempDir()

	const src = "<cfset x = 1>\n<cfdump var=\"#x#\">\n<cfif x>\n"

	if err := os.WriteFile(filepath.Join(dir, "a.cfm"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("nowhere.cfm", filepath.Join(dir, "gone.cfm")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"lint --format text .", exitCFLintError, "AVOID_USING_CFDUMP_TAG"},
		{"lint .", exitCFLintError, "AVOID_USING_CFDUMP_TAG"},
		{"check --no-baseline --checks lint .", exitCheckError, "AVOID_USING_CFDUMP_TAG"},
		{"scan .", 1, "a.cfm:"},
	} {
		out, code := runClif(t, dir, strings.Fields(c.args)...)
		if code != c.code || !strings.Contains(out, c.want) || !strings.Contains(out, "gone.cfm") {
			t.Errorf("clif %s: exit %d, want %d with %s and the file named:\n%s", c.args, code, c.code, c.want, out)
		}
	}

	// A baseline is not written from part of the files.
	report := filepath.Join(dir, "known.txt")
	if out, code := runClif(t, dir, "lint", "--out", report, "."); code != exitCFLintError {
		t.Errorf("lint --out: exit %d:\n%s", code, out)
	}

	if _, err := os.Stat(report); err == nil {
		t.Error("lint --out wrote a report without the unread file")
	}
}

// `clif format a.cfc > b.cfc` on a full disk leaves part of a file: the exit
// status has to say so.
func TestFormatFailsWhenItsOutputCannotBeWritten(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /dev/full")
	}

	path := filepath.Join(t.TempDir(), "a.cfc")
	if err := os.WriteFile(path, []byte("component {\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skip(err)
	}

	defer func() { _ = full.Close() }()

	stdout := os.Stdout
	os.Stdout = full

	defer func() { os.Stdout = stdout }()

	if err := formatOneFile(path, new(cliOpts()), false, symlinkRule{}); err == nil {
		t.Error("no error for output that was not written")
	}
}
