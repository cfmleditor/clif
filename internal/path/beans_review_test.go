package path

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// deniedFS cannot read one folder.
type deniedFS struct {
	vfs.FS

	folder string
}

func (d deniedFS) Walk(root string, fn filepath.WalkFunc) error {
	return d.FS.Walk(root, func(path string, info os.FileInfo, err error) error {
		if filepath.Base(path) == d.folder {
			if err := fn(path, info, errors.New("permission denied")); err != nil {
				return err
			}

			return filepath.SkipDir
		}

		return fn(path, info, err)
	})
}

// TestBeansAreFoundTheSameWayEveryTime: two folders give one alias to
// different beans, and a folder that cannot be read hides only its own.
func TestBeansAreFoundTheSameWayEveryTime(t *testing.T) {
	root := t.TempDir()

	for _, file := range []string{"a/services/user.cfc", "b/services/user.cfc", "a/denied/x.cfc", "a/zebra.cfc"} {
		path := filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte("component {}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	paths := map[string]string{"one": filepath.Join(root, "a"), "two": filepath.Join(root, "b")}

	for range 40 {
		beans := BuildBeanMap(paths, deniedFS{DefaultFS, "denied"})

		if got, want := beans["userservice"], filepath.Join(root, "a", "services", "user.cfc"); got != want {
			t.Fatalf("userService = %q, want %q", got, want)
		}

		if beans["zebra"] == "" {
			t.Fatal("a bean after the unreadable folder is missing")
		}
	}
}
