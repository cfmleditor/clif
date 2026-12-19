package resolve

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// invalidatingFS runs a save's invalidation in the middle of each read.
type invalidatingFS struct {
	vfs.OS
	invalidate func()
}

func (f invalidatingFS) ReadFile(path string) ([]byte, error) {
	f.invalidate()

	return f.OS.ReadFile(path)
}

// ReadFileString too: vfs.ReadString takes it in place of ReadFile.
func (f invalidatingFS) ReadFileString(path string) (string, error) {
	f.invalidate()

	return f.OS.ReadFileString(path)
}

func writeComponents(t *testing.T, names ...string) (dir string, paths []string) {
	t.Helper()

	dir = t.TempDir()

	for _, name := range names {
		path := filepath.Join(dir, name+".cfc")
		if err := os.WriteFile(path, []byte("component {\n\tpublic void function run() {}\n}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		paths = append(paths, path)
	}

	return dir, paths
}

// A file saved while a lookup is indexing another emptied the record of what
// was being indexed; the lookup then wrote into it, and panicked holding the
// resolver's lock, so every later lookup waited for good.
func TestInvalidatingPathsWhileAFileIsIndexed(t *testing.T) {
	dir, paths := writeComponents(t, "A", "B")

	var r *Resolver

	fsys := invalidatingFS{invalidate: func() {
		if r != nil { // nil while NewResolver reads
			r.InvalidatePaths()
		}
	}}
	r = NewResolver(fsys, index.New(), &Settings{WorkspaceFolders: []string{dir}})

	for _, path := range paths {
		if _, _, ok := r.ensureFileIndexed(path); !ok {
			t.Fatalf("%s was not indexed", path)
		}
	}
}

// A save drops the path caches while other requests are reading them. Run with
// -race, this fails on any of them the reset replaces instead of emptying.
func TestInvalidatingPathsWhileResolving(t *testing.T) {
	dir, paths := writeComponents(t, "A", "B", "C")
	r := NewResolver(vfs.OS{}, index.New(), &Settings{WorkspaceFolders: []string{dir}})

	const rounds = 300

	var wg sync.WaitGroup

	for _, path := range paths {
		wg.Go(func() {
			for range rounds {
				r.ComponentPath("A", dir)

				if r.LookupFuncWithExtends(path, "run") == nil {
					t.Errorf("run() was not found in %s", path)

					return
				}
			}
		})
	}

	wg.Go(func() {
		for range rounds {
			r.InvalidatePaths()
		}
	})

	wg.Wait()
}
