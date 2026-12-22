package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/refs"
)

func TestPrintMermaidRefs_ResolvedVsUnresolvedStyle(t *testing.T) {
	out := captureStdout(t, func() {
		printMermaidRefs("app.models.User", []refs.Entry{
			{File: "/proj/a.cfc", Function: "getUser", Resolved: true},
			{File: "/proj/b.cfc", Resolved: false},
		})
	})

	if !strings.Contains(out, "app_models_User[app.models.User]") {
		t.Errorf("expected target node rendered, got %q", out)
	}

	if !strings.Contains(out, "a.cfc::getUser") {
		t.Errorf("expected resolved ref to include function name, got %q", out)
	}

	if !strings.Contains(out, "ref0[a.cfc::getUser] --> app_models_User") {
		t.Errorf("expected solid arrow for resolved ref, got %q", out)
	}

	if !strings.Contains(out, "ref1[b.cfc] -.-> app_models_User") {
		t.Errorf("expected dashed arrow and no function suffix for unresolved ref, got %q", out)
	}
}

// A mistyped directory was searched as an empty one: {"refs": null} and exit 0,
// which reads as "nothing uses this function".
func TestRefsRefusesADirectoryItCannotSearch(t *testing.T) {
	dir := t.TempDir()
	good, empty := filepath.Join(dir, "good"), filepath.Join(dir, "empty")

	for _, d := range []string{good, empty} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(good, "a.cfc"), []byte("component { function f() { g(); } function g() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(dir, "missing")

	for _, tc := range []struct {
		name string
		args []string
		code int
		says string
	}{
		{"missing", []string{"g", missing}, 1, missing},
		{"one of two missing", []string{"g", good, missing}, 1, missing},
		{"missing, as a diagram", []string{"--mermaid", "g", missing}, 1, missing},
		{"no CFML in it", []string{"g", empty}, 1, "no CFML files found"},
		{"searched", []string{"g", good}, 0, `"filesScanned": 1`},
		{"searched, nothing found", []string{"nosuch", good}, 0, `"refs": null`},
	} {
		out, code := runClif(t, dir, append([]string{"refs"}, tc.args...)...)
		if code != tc.code || !strings.Contains(out, tc.says) {
			t.Errorf("%s: exit %d, want %d saying %q; output:\n%s", tc.name, code, tc.code, tc.says, out)
		}
	}
}

// deps, graph and routes answered from the directories that exist and left out
// the mistyped one without a word.
func TestAMissingDirectoryIsAnErrorBesideAGoodOne(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")

	if err := os.WriteFile(filepath.Join(dir, "a.cfc"), []byte("component { function f() { new b(); } }"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"deps", "graph", "routes"} {
		if out, code := runClif(t, dir, command, dir); code != 0 {
			t.Errorf("clif %s on a good directory: exit %d; output:\n%s", command, code, out)
		}

		for _, args := range [][]string{{command, dir, missing}, {command, missing}} {
			if out, code := runClif(t, dir, args...); code != 1 || !strings.Contains(out, "cannot search "+missing) {
				t.Errorf("clif %s: exit %d, want 1 naming the directory; output:\n%s", strings.Join(args, " "), code, out)
			}
		}
	}
}
