package resolve

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

type countingReadDirFS struct {
	vfs.OS
	reads atomic.Int64
}

func (c *countingReadDirFS) ReadDir(name string) ([]os.DirEntry, error) {
	c.reads.Add(1)

	return c.OS.ReadDir(name)
}

func TestShareDICacheDeduplicatesApplicationWalks(t *testing.T) {
	dir := t.TempDir()

	sub := filepath.Join(dir, "app1")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	appFile := filepath.Join(sub, "Application.cfc")
	if err := os.WriteFile(appFile, []byte("component {\n\tfunction onApplicationStart() {}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fsys := &countingReadDirFS{}

	resolvers := make([]*Resolver, 4)
	for i := range resolvers {
		resolvers[i] = &Resolver{
			FS:               fsys,
			Index:            index.New(),
			WorkspaceFolders: []string{dir},
		}
	}

	ShareDICache(resolvers)

	var wg sync.WaitGroup
	for _, r := range resolvers {
		wg.Go(r.PrepareDI)
	}

	wg.Wait()

	// Without ShareDICache, 4 resolvers would read each of the 2 directories
	// (dir + app1) 4 times = 8 ReadDir calls. With ShareDICache, each directory
	// is walked only once (= 2 ReadDir calls).
	if got := fsys.reads.Load(); got != 2 {
		t.Fatalf("ReadDir called %d times across 4 sibling resolvers, want 2", got)
	}
}
