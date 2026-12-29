//go:build !wasip1

package store_test

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
	"github.com/cfmleditor/clif/internal/codemap/store"
)

// chainMap is a map in which a calls c through the function between.
func chainMap(between string) *codemap.Map {
	m := &codemap.Map{Root: "/w", Level: codemap.LevelFunction, Fingerprint: between}
	for _, id := range []string{"a", between, "c"} {
		m.Nodes = append(m.Nodes, codemap.Node{ID: id, Kind: codemap.KindFunction, Name: id, File: id + ".cfc"})
	}

	m.Edges = []codemap.Edge{
		{From: "a", To: between, Kind: codemap.EdgeCalls, Count: 1},
		{From: between, To: "c", Kind: codemap.EdgeCalls, Count: 1},
	}
	m.Annotate()

	return m
}

// A question that takes several queries is answered from one map, though a new
// one is saved between them: a path's hops were found in one map and looked up
// in the next, where they were not.
func TestAnAnswerComesFromOneMapWhileAnotherIsSaved(t *testing.T) {
	file := filepath.Join(t.TempDir(), "map.db")

	w, err := store.Open(file)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = w.Close() }()

	if err := w.Save(chainMap("one")); err != nil {
		t.Fatal(err)
	}

	r, err := store.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = r.Close() }()

	saved := make(chan error, 1)

	go func() {
		for i := range 60 {
			if err := w.Save(chainMap([]string{"two", "one"}[i%2])); err != nil {
				saved <- err

				return
			}
		}

		saved <- nil
	}()

	for {
		path, err := r.Path("a", "c", 5)
		if err != nil || len(path) != 3 {
			t.Fatalf("path %v (%v), want three hops", path, err)
		}

		hit, err := r.Impact("c", 5, 10)
		if err != nil || len(hit.Nodes) != 2 {
			t.Fatalf("impact %+v (%v), want two callers", hit, err)
		}

		islands, err := r.Islands(false, 10)
		if err != nil || len(islands) != 1 || len(islands[0].Roots) != 1 {
			t.Fatalf("islands %+v (%v), want one, with its root", islands, err)
		}

		select {
		case err := <-saved:
			if err != nil {
				t.Fatal(err)
			}

			return
		default:
		}
	}
}
