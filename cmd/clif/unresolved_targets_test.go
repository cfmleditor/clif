package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestScanTargetsNarrowsToADirectoryUnderAWiderIndex(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "a", "one.cfc")
	outside := filepath.Join(root, "b", "two.cfc")

	for _, p := range []string{inside, outside} {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte("component {}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := scanTargets(vfs.OS{}, []string{filepath.Join(root, "a")}, true)
	if err != nil || len(got) != 1 || got[0] != inside {
		t.Errorf("directory under a wider index: got %v, want only %s", got, inside)
	}

	// Nil would report the whole index.
	if got, err := scanTargets(vfs.OS{}, []string{t.TempDir()}, true); err != nil || got == nil || len(got) != 0 {
		t.Errorf("a directory with no CFML: got %#v, want an empty list that is not nil", got)
	}

	if got, err := scanTargets(vfs.OS{}, []string{filepath.Join(root, "a")}, false); err != nil || len(got) != 0 {
		t.Errorf("no wider index: a directory must not narrow, got %v", got)
	}
}

func TestGraphRefusesAnUnknownLevel(t *testing.T) {
	if _, err := parseGraphFlags([]string{"--level", "bogus", "."}); err == nil {
		t.Error("an unknown level was mapped as the default one")
	}

	if f, err := parseGraphFlags([]string{"--level", "file", "."}); err != nil || f.level != "file" {
		t.Errorf("level file: %q, %v", f.level, err)
	}
}
