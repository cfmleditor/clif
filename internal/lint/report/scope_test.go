package report

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCFLintLintsOnlyTheDirectoriesGiven(t *testing.T) {
	ws := filepath.FromSlash("/acmedev")
	acmeweb := filepath.Join(ws, "acmeweb")
	migrations := filepath.Join(ws, "migrations")
	portal := filepath.Join(ws, "portal")

	cases := []struct {
		name      string
		roots     []string
		configDir string
		folders   []string
		want      []string
	}{
		{
			// migrations has no config of its own; the workspace's lists every repo.
			name: "a project under the workspace config", roots: []string{migrations},
			configDir: ws, folders: []string{acmeweb, migrations, portal}, want: []string{migrations},
		},
		{
			name: "the workspace config's own directory", roots: []string{ws},
			configDir: ws, folders: []string{acmeweb, migrations, portal}, want: []string{acmeweb, migrations, portal},
		},
		{
			// acmeweb's own config lists its siblings for resolution.
			name: "a project whose config lists its siblings", roots: []string{acmeweb},
			configDir: acmeweb, folders: []string{portal, migrations, acmeweb}, want: []string{acmeweb},
		},
		{
			name: "a config listing no folders", roots: []string{ws},
			configDir: ws, want: []string{ws},
		},
		{
			name: "several directories", roots: []string{migrations, portal},
			configDir: ws, folders: []string{acmeweb, migrations, portal}, want: []string{migrations, portal},
		},
	}

	for _, c := range cases {
		if got := ScanRoots(c.roots, c.configDir, c.folders); !slices.Equal(got, c.want) {
			t.Errorf("%s: scan roots = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCFLintWriteNeverRewritesAReportFromAPartialScan(t *testing.T) {
	ws := filepath.FromSlash("/acmedev")
	migrations := filepath.Join(ws, "migrations")
	wsReport := filepath.Join(ws, ".cfmleditor-cflint.txt")
	migrationsReport := filepath.Join(migrations, ".cfmleditor-cflint.txt")
	portalReport := filepath.Join(ws, "portal", ".cfmleditor-cflint.txt")

	if _, err := WriteTargets([]string{wsReport}, []string{migrations}); err == nil ||
		!strings.Contains(err.Error(), wsReport) {
		t.Errorf("a workspace report from a migrations scan: err = %v, want a refusal naming it", err)
	}

	got, err := WriteTargets([]string{migrationsReport, portalReport}, []string{migrations})
	if err != nil || !slices.Equal(got, []string{migrationsReport}) {
		t.Errorf("migrations and portal reports from a migrations scan = %v, %v; want only migrations'", got, err)
	}

	if _, err := WriteTargets([]string{portalReport}, []string{migrations}); err == nil {
		t.Error("no report under the scan: want an error rather than writing nothing")
	}

	// The config's own directory stands for its workspace: ScanRoots expands
	// it to the folders beneath, and the workspace report is still its own.
	if got, err := WriteTargets([]string{wsReport}, []string{ws}); err != nil || !slices.Equal(got, []string{wsReport}) {
		t.Errorf("the workspace report from a workspace lint = %v, %v; want it written", got, err)
	}

	got, err = WriteTargets([]string{wsReport, migrationsReport}, []string{ws})
	if err != nil || !slices.Equal(got, []string{wsReport, migrationsReport}) {
		t.Errorf("a whole-workspace scan = %v, %v; want both reports", got, err)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		path, dir string
		want      bool
	}{
		{"/a/b", "/a", true},
		{"/a", "/a", true},
		{"/ab", "/a", false},
		{"/a", "/a/b", false},
		{"/c", "/a", false},
	}

	for _, c := range cases {
		if got := Within(filepath.FromSlash(c.path), filepath.FromSlash(c.dir)); got != c.want {
			t.Errorf("within(%q, %q) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}

// TestWriteTargetsRefusesALinkOutOfTheLintedFolder is a committed symlink at the
// report's name inside a linted folder. The textual test passed it, and the
// rewrite followed it to whatever it named.
func TestWriteTargetsRefusesALinkOutOfTheLintedFolder(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	victim := filepath.Join(base, "victim")

	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	report := filepath.Join(repo, ".clif-cflint.txt")
	if err := os.Symlink(victim, report); err != nil {
		t.Fatal(err)
	}

	if _, err := WriteTargets([]string{report}, []string{repo}); err == nil {
		t.Fatal("a report linked out of the linted folder was kept")
	}

	// A link that stays inside is still a report the project chose to keep there.
	inside := filepath.Join(repo, "reports", "cflint.txt")
	if err := os.MkdirAll(filepath.Dir(inside), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(inside, report); err != nil {
		t.Fatal(err)
	}

	if got, err := WriteTargets([]string{report}, []string{repo}); err != nil || !slices.Equal(got, []string{report}) {
		t.Fatalf("got %v, %v; want the report kept", got, err)
	}
}
