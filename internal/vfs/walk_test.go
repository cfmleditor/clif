package vfs

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A root that is a symlink to a directory is walked, its paths under the
// link; a link below it, which could lead back up, is not followed.
func TestWalkFollowsASymlinkedRootOnly(t *testing.T) {
	base := t.TempDir()
	folder := filepath.Join(base, "real")
	link := filepath.Join(base, "link")

	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(folder, "sub", "A.cfc"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, target := range map[string]string{link: folder, filepath.Join(folder, "up"): base} {
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}

	var got []string

	err := OS{}.Walk(link, func(path string, _ fs.FileInfo, err error) error {
		got = append(got, path)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{link, filepath.Join(link, "sub"), filepath.Join(link, "sub", "A.cfc"), filepath.Join(link, "up")}
	if !slices.Equal(got, want) {
		t.Errorf("walked %q, want %q", got, want)
	}
}
