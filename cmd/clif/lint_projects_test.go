package main

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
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

// A report printed for two projects held the first one's findings only.
func TestLintOfTwoProjectsReportsBoth(t *testing.T) {
	dir := t.TempDir()
	writeLintProject(t, filepath.Join(dir, "one"), "{}")
	writeLintProject(t, filepath.Join(dir, "two"), `{"linting": {"minSeverity": "INFO"}}`)

	out, _ := runClif(t, dir, "lint", "-q", "one", "two")
	if !strings.Contains(out, "\npage.cfm:1:1: ") || !strings.Contains(out, "\n../two/page.cfm:1:1: ") {
		t.Errorf("not both projects' findings:\n%s", out)
	}

	// Neither project's findings change with the other in the run.
	if n := strings.Count(out, "page.cfm:"); n != 4 {
		t.Errorf("%d findings, want two a project:\n%s", n, out)
	}
}

// lintedLines is the findings of a run as "path:line rule", sorted.
func lintedLines(t *testing.T, dir string, args ...string) []string {
	t.Helper()

	out, code := runClif(t, dir, append([]string{"lint", "-q", "--format", "json", "--out", filepath.Join(dir, "out.json")}, args...)...)
	if code > 1 {
		t.Fatalf("lint %v: exit %d\n%s", args, code, out)
	}

	data, err := os.ReadFile(filepath.Join(dir, "out.json"))
	if err != nil {
		t.Fatal(err)
	}

	var rep struct{ Issues []report.Issue }
	if err := json.Unmarshal(data, &rep, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}

	lines := []string{}

	for i := range rep.Issues {
		loc := firstLocation(&rep.Issues[i])
		lines = append(lines, fmt.Sprintf("%s:%d %s", loc.File, loc.Line, rep.Issues[i].ID))
	}

	slices.Sort(lines)

	return lines
}

// Linting several projects at once, by name or by the folder over them, gives
// what linting each alone does; every file went by the first path's config.
func TestLintUsesEachProjectsOwnSettings(t *testing.T) {
	dir := t.TempDir()
	settings := map[string]string{
		"plain":   `{}`,
		"floor":   `{"linting": {"minSeverity": "ERROR"}}`,
		"include": `{"linting": {"includes": ["AVOID_USING_CFDUMP_TAG"]}}`,
		"off":     `{"linting": {"excludeFiles": [".*page.*"]}}`,
		"quiet":   `{"linting": {"rules": {"AVOID_USING_CFDUMP_TAG": "off"}}}`,
	}

	names := slices.Sorted(maps.Keys(settings))
	for _, n := range names {
		writeLintProject(t, filepath.Join(dir, "all", n), settings[n])
	}

	// One inside another, whose settings are its own.
	writeLintProject(t, filepath.Join(dir, "all", "off", "nested"), `{}`)

	t.Chdir(dir)

	var apart []string

	for _, n := range names {
		apart = append(apart, lintedLines(t, dir, filepath.Join("all", n))...)
	}

	slices.Sort(apart)

	// Nor does naming a project inside another beside it list anything twice.
	if got := lintedLines(t, dir, filepath.Join("all", "off", "nested"), "all"); !slices.Equal(got, apart) {
		t.Errorf("a project named twice over: %v\napart: %v", got, apart)
	}

	if len(apart) != 6 {
		t.Fatalf("each alone finds %v, want two of plain and nested, one of include and quiet", apart)
	}

	paths := make([]string, 0, len(names))
	for _, n := range names {
		paths = append(paths, filepath.Join("all", n))
	}

	if got := lintedLines(t, dir, paths...); !slices.Equal(got, apart) {
		t.Errorf("together: %v\napart: %v", got, apart)
	}

	slices.Reverse(paths)

	if got := lintedLines(t, dir, paths...); !slices.Equal(got, apart) {
		t.Errorf("in the other order: %v\napart: %v", got, apart)
	}

	if got := lintedLines(t, dir, "all"); !slices.Equal(got, apart) {
		t.Errorf("the folder over them: %v\napart: %v", got, apart)
	}

	out, _ := runClif(t, dir, "check", "-q", "all")
	if n := strings.Count(out, "page.cfm:"); n != len(apart) {
		t.Errorf("check finds %d, want %d:\n%s", n, len(apart), out)
	}
}

// Under a config that cannot be used, a project's files were linted by another's
// settings; the run cannot be trusted instead, and names the config.
func TestLintRefusesAProjectWhoseConfigCannotBeUsed(t *testing.T) {
	dir := t.TempDir()
	writeLintProject(t, filepath.Join(dir, "good"), "{}")

	// The last two parse, and ask for what lint cannot do.
	for _, config := range []string{`{"linting": `, `{"linting": {"engine": "nope"}}`, `{"linting": {"excludeFiles": ["("]}}`} {
		writeLintProject(t, filepath.Join(dir, "bad"), config)

		for _, args := range [][]string{{"lint", "-q", "good", "bad"}, {"lint", "-q", "."}, {"check", "-q", "good", "bad"}} {
			out, code := runClif(t, dir, args...)
			if code != 2 || !strings.Contains(out, filepath.Join("bad", ".clif.json")) {
				t.Errorf("%s: %v: exit %d\n%s", config, args, code, out)
			}
		}
	}
}

// The MCP tool lints as the command does.
func TestMCPLintUsesEachProjectsOwnSettings(t *testing.T) {
	root := t.TempDir()
	writeLintProject(t, filepath.Join(root, "one"), "{}")
	writeLintProject(t, filepath.Join(root, "two"), `{"linting": {"minSeverity": "FATAL"}}`)

	t.Chdir(root)

	lint := newMCPLinterWithWorkspace(newMCPWorkspace(root), root)

	for _, paths := range [][]string{{"."}, {"one", "two"}, {"two", "one"}} {
		out, err := lint(paths, 50)
		if err != nil {
			t.Fatal(err)
		}

		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}

		// A Windows path, with each backslash escaped, reads as any other.
		if got := strings.ReplaceAll(string(data), `\\`, "/"); !strings.Contains(got, "one/page.cfm") || strings.Contains(got, "two/page.cfm") {
			t.Errorf("%v: %s", paths, got)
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
		if code != 1 || !strings.Contains(out, "\npage.cfm:1:1: ") {
			t.Errorf("lint --staged %v: exit %d\n%s", args, code, out)
		}
	}
}

// A file linted alone, or with its own folder, gets what linting the whole
// project gives it: what the template including it sets is set in it, and a
// private method a subclass calls is used, wherever in the project they are.
func TestLintOfOneFileReadsTheWholeProject(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, ".clif.json"), `{"linting": {"includes": ["IMPLICIT_SCOPE", "UNUSED_PRIVATE_METHOD"]}}`)
	writeTestFile(t, filepath.Join(dir, "web", "page.cfm"), `<cfset total = 1><cfinclude template="/parts/row.cfm">`)
	writeTestFile(t, filepath.Join(dir, "parts", "row.cfm"), `<cfoutput>#total# #other#</cfoutput>`)
	writeTestFile(t, filepath.Join(dir, "parts", "Base.cfc"), `component { private function used() {} private function unused() {} }`)
	writeTestFile(t, filepath.Join(dir, "web", "Sub.cfc"), `component extends="parts.Base" { function go() { used(); } }`)

	whole := lintedLines(t, dir, ".")
	if len(whole) != 2 {
		t.Fatalf("the whole project: %v, want the two findings in parts", whole)
	}

	for _, args := range [][]string{{"parts"}, {"parts/row.cfm", "parts/Base.cfc"}} {
		if got := lintedLines(t, dir, args...); !slices.Equal(got, whole) {
			t.Errorf("lint %v: %v, want %v", args, got, whole)
		}
	}
}
