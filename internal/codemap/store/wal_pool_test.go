//go:build !wasip1

package store

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

func TestStoreConcurrentWALCacheLoadAndSave(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "codemap.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	defer func() { _ = st.Close() }()

	cache := st.NewCache()

	const seedCount = 24
	for i := range seedCount {
		fg := &codemap.FileGraph{
			Nodes: []codemap.Node{{ID: fmt.Sprintf("f%d.cfc::fn", i), Kind: codemap.KindFunction, Name: "fn"}},
		}
		if err := cache.Save("fp1", fmt.Sprintf("h%d", i), fg); err != nil {
			t.Fatalf("seed Save %d failed: %v", i, err)
		}
	}

	if err := cache.Flush(); err != nil {
		t.Fatalf("seed Flush failed: %v", err)
	}

	var wg sync.WaitGroup

	errCh := make(chan error, 8)

	for worker := range 4 {
		wg.Go(func() {
			for i := range seedCount {
				if _, ok := cache.Load("fp1", fmt.Sprintf("h%d", i)); !ok {
					errCh <- fmt.Errorf("worker %d missed cached entry h%d", worker, i)

					return
				}

				fg := &codemap.FileGraph{
					Nodes: []codemap.Node{{ID: fmt.Sprintf("w%d_%d.cfc::fn", worker, i), Kind: codemap.KindFunction, Name: "fn"}},
				}
				if err := cache.Save("fp1", fmt.Sprintf("w%d_%d", worker, i), fg); err != nil {
					errCh <- fmt.Errorf("worker %d Save failed: %w", worker, err)

					return
				}
			}
		})
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	if err := cache.Flush(); err != nil {
		t.Fatalf("final Flush failed: %v", err)
	}
}
