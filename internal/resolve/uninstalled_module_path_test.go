package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A component named by its file is no module's id, though the folder it lies
// in has an @ in its name: it was taken for one the workspace lacks, and every
// call on it for a dynamic one.
func TestAFileUnderAnAtFolderIsNoModuleID(t *testing.T) {
	r := &Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{t.TempDir()}}

	for component, want := range map[string]bool{"/projects/a@b/Foo.cfc": false, "Storage@nosuchmodule": true} {
		if got := r.uninstalledModule(component); got != want {
			t.Errorf("uninstalledModule(%q) = %v, want %v", component, got, want)
		}
	}
}
