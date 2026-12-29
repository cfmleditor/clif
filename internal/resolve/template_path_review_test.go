package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestTemplateEntriesBackslashRootIncludesMappings(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	mapped := filepath.Join(root, "mapped")
	if err := os.MkdirAll(mapped, 0o755); err != nil {
		t.Fatal(err)
	}

	r := NewResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders: []string{root},
		Mappings:         map[string]string{"/views": mapped},
	})
	entries := r.TemplateEntries("\\", root)

	found := false

	for _, e := range entries {
		if e.Name == "views" && e.Dir {
			found = true
		}
	}

	if !found {
		t.Fatalf("expected /views mapping in TemplateEntries(%q), got %+v", "\\", entries)
	}
}
