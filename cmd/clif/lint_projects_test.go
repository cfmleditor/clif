package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeLintProject(t *testing.T, dir, config string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	for name, text := range map[string]string{".clif.json": config, "page.cfm": "<cfdump var=\"#url.x#\">\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A report printed for two projects held the first one's findings only, and
// the first one's lint settings went for both without a word.
func TestLintOfTwoProjectsReportsBoth(t *testing.T) {
	dir := t.TempDir()
	writeLintProject(t, filepath.Join(dir, "one"), "{}")
	writeLintProject(t, filepath.Join(dir, "two"), `{"linting": {"minSeverity": "ERROR"}}`)

	out, _ := runClif(t, dir, "lint", "-q", "one", "two")
	if !strings.Contains(out, "\npage.cfm:1:1: ") || !strings.Contains(out, "\n../two/page.cfm:1:1: ") {
		t.Errorf("not both projects' findings:\n%s", out)
	}

	unused := filepath.Join("two", ".clif.json") + " are not used"
	if !strings.Contains(out, unused) {
		t.Errorf("does not say two's settings are not used:\n%s", out)
	}

	// one's config has no lint settings to miss, and a run on two uses its own.
	for _, args := range [][]string{{"two", "one"}, {"two"}, {"one"}} {
		if out, _ := runClif(t, dir, append([]string{"lint", "-q"}, args...)...); strings.Contains(out, "are not used") {
			t.Errorf("lint %v warns:\n%s", args, out)
		}
	}
}

// git gives a repository's real path, so in a project reached through a
// symlink a staged finding was under no report: the hook blocked the commit and
// said nothing of why.
func TestLintStagedThroughASymlinkShowsTheFinding(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "real", "app")
	writeLintProject(t, project, `{"linting": {"minSeverity": "WARNING"}}`)

	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}

	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", project}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	linked := filepath.Join(dir, "link", "app")

	// The path is named outright as well as being the working directory, whose
	// name a process may be given resolved.
	for _, args := range [][]string{{linked}, {project}} {
		out, code := runClif(t, linked, append([]string{"lint", "--staged"}, args...)...)
		if code != 1 || !strings.Contains(out, "\npage.cfm:1:1: ") || strings.Contains(out, "are not used") {
			t.Errorf("lint --staged %v: exit %d\n%s", args, code, out)
		}
	}
}
