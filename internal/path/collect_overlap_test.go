package path

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestCollectListsAFileUnderTwoRootsOnce(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in")

	if err := os.Mkdir(in, 0o750); err != nil {
		t.Fatal(err)
	}

	for _, f := range []string{filepath.Join(dir, "a.cfm"), filepath.Join(in, "b.cfm")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, roots := range [][]string{{dir, in}, {in, dir}, {dir, dir}, {dir, in + string(filepath.Separator), filepath.Join(in, "b.cfm")}} {
		if files := CollectCFML(vfs.OS{}, roots); len(files) != 2 {
			t.Errorf("%v: %v", roots, files)
		}
	}
}
