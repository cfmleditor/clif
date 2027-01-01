package codemap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestBuilderVersionBumped(t *testing.T) {
	if builderVersion < 4 {
		t.Fatalf("builderVersion = %d, want >= 4", builderVersion)
	}
}

func TestIncludeBuiltinsDoesNotDoubleCountUnresolvedOrRequireIncludeUnresolved(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "Test.cfc")

	src := `component {
	function run(s) {
		return len(s);
	}
}`
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	fsys := vfs.OS{}
	m := Build(&Options{
		Root:              dir,
		Files:             []string{file},
		FS:                fsys,
		Resolver:          &resolve.Resolver{FS: fsys, Index: index.New(), WorkspaceFolders: []string{dir}},
		Workers:           1,
		IncludeBuiltins:   true,
		IncludeUnresolved: false,
	})

	if m.Stats.Builtin == 0 {
		t.Fatalf("expected Builtin > 0, got %+v", m.Stats)
	}

	if m.Stats.Unresolved != 0 {
		t.Fatalf("expected Unresolved == 0 when only builtins are called, got %+v", m.Stats)
	}

	foundExternal := false

	for _, n := range m.Nodes {
		if n.Kind == KindExternal && n.Name == "len" {
			foundExternal = true

			break
		}
	}

	if !foundExternal {
		t.Fatalf("expected external node for builtin 'len' even with IncludeUnresolved=false, got nodes=%+v", m.Nodes)
	}
}
