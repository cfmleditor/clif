package resolve

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Reading a vendored file for one call must not give another call a target it
// did not have before: a parallel scan reads them in any order.
func TestReadingAFileDoesNotMakeItsNameResolve(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "vendor", "fw", "Global.cfc")
	writeFiles(t, dir, map[string]string{"vendor/fw/Global.cfc": "component { function go(){} }", "app/A.cfc": "component {}"})

	r := &Resolver{Index: index.New(), FS: vfs.OS{}, WorkspaceFolders: []string{dir}}
	base := filepath.Join(dir, "app")

	if got := r.ComponentPath("global", base); got != "" {
		t.Fatalf("resolved to %q before anything was read", got)
	}

	if len(r.EnsureIndexed(file)) != 1 {
		t.Fatal("the file was not read")
	}

	r2 := &Resolver{Index: r.Index, FS: vfs.OS{}, WorkspaceFolders: []string{dir}}
	if got := r2.ComponentPath("global", base); got != "" {
		t.Errorf("resolved to %q once another lookup had read it", got)
	}
}
