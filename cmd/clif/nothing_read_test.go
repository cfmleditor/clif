package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A mistyped folder must not read as a clean one.
func TestARunOverNoCFMLSaysSo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"check", "."}, {"check", "--quiet", "--checks", "lint,unresolved,scan,format", "."}, {"lint", "--format", "text", "."}, {"unresolved", "."},
	} {
		out, code := runClif(t, dir, args...)
		if code != 0 || strings.Count(out, "warning: no CFML files found under ") != 1 {
			t.Errorf("clif %s: exit %d, want 0 and one warning:\n%s", strings.Join(args, " "), code, out)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "a.cfm"), []byte("<cfset x = 1>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"check", "."}, {"lint", "--format", "text", "."}, {"unresolved", "."}} {
		if out, _ := runClif(t, dir, args...); strings.Contains(out, "no CFML files") {
			t.Errorf("clif %s warned about a folder that has one:\n%s", strings.Join(args, " "), out)
		}
	}
}

func TestRefsAndDepsSayWhatTheyCouldNotRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "A.cfc"), []byte("component { function a() { b(); } function b() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	commands := [][]string{{"refs", "b", "."}, {"deps", "."}, {"deps", "--mermaid", "."}}

	for _, args := range commands {
		if out, code := runClif(t, dir, args...); code != 0 {
			t.Errorf("clif %s: exit %d:\n%s", strings.Join(args, " "), code, out)
		}
	}

	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "B.cfc")); err != nil {
		t.Skip("no symlinks here:", err)
	}

	for _, args := range commands {
		out, code := runClif(t, dir, args...)
		if code != 1 || !strings.Contains(out, "skip B.cfc") || !strings.Contains(out, "1 of 2 files could not be read") || !strings.Contains(out, "b") {
			t.Errorf("clif %s: exit %d, want 1 naming B.cfc:\n%s", strings.Join(args, " "), code, out)
		}
	}
}
