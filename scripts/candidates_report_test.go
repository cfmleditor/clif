//go:build ignore

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNegativeTestSection(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "DemoSpec.cfc")
	src := `d.missing();
 fail("expected an exception for missing method");
 } catch(any e) {
 }`
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	fs := []finding{{File: file, Function: "missing", Reason: "unresolved"}}
	got := negativeTestSection(root, fs)
	if !strings.Contains(got, "DemoSpec.cfc:1") || fs[0].Reason != "unresolved" {
		t.Fatal(got)
	}
	for _, s := range []string{strings.Replace(src, "missing method", "invalid input", 1), strings.Replace(src, "catch", "other", 1), "d.missing();"} {
		if expectedMissingCall(strings.Split(s, "\n"), 0, "missing") {
			t.Fatal(s)
		}
	}
	if negativeTestSection("", fs) != "" || negativeTestSection(t.TempDir(), fs) != "" {
		t.Fatal("unrelated root")
	}
}
