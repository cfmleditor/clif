package confine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A report rewritten in place keeps its mode and its links, and leaves nothing
// beside it.
func TestReplaceWritesInPlace(t *testing.T) {
	dir := t.TempDir()
	path, twin := filepath.Join(dir, "known.txt"), filepath.Join(dir, "twin.txt")

	if err := os.WriteFile(path, []byte("the old report\n"), 0o640); err != nil {
		t.Fatal(err)
	}

	if err := os.Link(path, twin); err != nil {
		t.Skipf("no hard links here: %v", err)
	}

	if err := Replace(path, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{path, twin} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "new\n" {
			t.Errorf("%s = %q, %v", p, got, err)
		}
	}

	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, %v; want 0640", info.Mode(), err)
	}

	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("left behind: %v", entries)
	}
}
