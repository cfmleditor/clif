package frameworkapi

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRound5_MaterializeStubConcurrent(t *testing.T) {
	t.Parallel()

	var stub string

	err := fs.WalkDir(stubs, "stubs", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && stub == "" {
			stub = p
		}

		return err
	})
	if err != nil || stub == "" {
		t.Fatalf("failed to find embedded stub: %v", err)
	}

	stubPath := filepath.Join(Root, filepath.FromSlash(stub[len("stubs/"):]))
	cacheRoot := t.TempDir()

	var (
		wg   sync.WaitGroup
		errs = make(chan string, 16)
	)

	for range 16 {
		wg.Go(func() {
			p, ok := MaterializeStub(stubPath, cacheRoot)
			if !ok || p == "" {
				errs <- "MaterializeStub failed under concurrency"

				return
			}

			data, err := os.ReadFile(p)
			if err != nil || len(data) == 0 {
				errs <- "materialized stub unreadable or empty"
			}
		})
	}

	wg.Wait()
	close(errs)

	for msg := range errs {
		t.Fatal(msg)
	}
}
