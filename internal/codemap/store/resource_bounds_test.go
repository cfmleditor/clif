//go:build !wasip1

package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

func TestStoreImpactAndIslandsResourceBounds(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "codemap.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	defer func() { _ = s.Close() }()

	m := &codemap.Map{
		Root:        "/proj",
		Fingerprint: "fp-new",
		Nodes: []codemap.Node{
			{ID: "core.cfc#util", Kind: "function", Name: "util", File: "core.cfc", Line: 1},
		},
	}

	for i := range 20 {
		id := fmt.Sprintf("entry%02d.cfm", i)
		m.Nodes = append(m.Nodes, codemap.Node{
			ID:    id,
			Kind:  "file",
			Name:  id,
			File:  id,
			Entry: true,
		})
		m.Edges = append(m.Edges, codemap.Edge{
			From:  id,
			To:    "core.cfc#util",
			Kind:  "call",
			Count: 1,
		})
	}

	m.Annotate()

	if err := s.Save(m); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Impact must cap Nodes, AffectedFiles, and EntryPoints at limit and set Truncated.
	imp, err := s.Impact("core.cfc#util", 4, 5)
	if err != nil {
		t.Fatalf("Impact failed: %v", err)
	}

	if !imp.Truncated {
		t.Fatal("expected Impact.Truncated to be true")
	}

	if len(imp.Nodes) != 5 || len(imp.AffectedFiles) != 5 || len(imp.EntryPoints) != 5 {
		t.Fatalf("expected Impact slices capped at 5, got nodes=%d files=%d entries=%d",
			len(imp.Nodes), len(imp.AffectedFiles), len(imp.EntryPoints))
	}

	// Islands must not deadlock under Open's SetMaxOpenConns(1) when fetching islandRoots.
	islands, err := s.Islands(false, 5000)
	if err != nil {
		t.Fatalf("Islands failed: %v", err)
	}

	if len(islands) == 0 || len(islands[0].Roots) == 0 {
		t.Fatalf("expected non-empty islands and roots, got %+v", islands)
	}

	// PruneCacheNoVacuum must delete obsolete fingerprints cleanly.
	cache := s.NewCache()
	if err := cache.Save("fp-old", "h1", &codemap.FileGraph{}); err != nil {
		t.Fatal(err)
	}

	if err := cache.Save("fp-new", "h2", &codemap.FileGraph{}); err != nil {
		t.Fatal(err)
	}

	if err := cache.Flush(); err != nil {
		t.Fatal(err)
	}

	if err := s.PruneCacheNoVacuum("fp-new"); err != nil {
		t.Fatalf("PruneCacheNoVacuum failed: %v", err)
	}

	if _, ok := cache.Load("fp-old", "h1"); ok {
		t.Fatal("expected fp-old cache entry pruned by PruneCacheNoVacuum")
	}

	if _, ok := cache.Load("fp-new", "h2"); !ok {
		t.Fatal("expected fp-new cache entry retained by PruneCacheNoVacuum")
	}
}
