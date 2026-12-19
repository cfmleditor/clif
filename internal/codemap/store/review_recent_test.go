//go:build !wasip1

package store_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
	"github.com/cfmleditor/clif/internal/codemap/store"
)

func names(syms []store.Symbol) string {
	var out []string
	for i := range syms {
		out = append(out, syms[i].Name)
	}

	return strings.Join(out, ",")
}

func TestReviewQueries(t *testing.T) {
	fn := func(id, name, file string) codemap.Node {
		return codemap.Node{ID: id, Kind: codemap.KindFunction, Name: name, File: file}
	}
	m := &codemap.Map{
		Root: "/w", Level: codemap.LevelFunction, Fingerprint: "fp",
		Nodes: []codemap.Node{
			fn("a", "getId", "t_user/a.cfc"),
			fn("b", "islandHead", "txuser/b.cfc"),
			fn("c", "islandTail", "txuser/c.cfc"),
		},
		Edges: []codemap.Edge{{From: "b", To: "c", Kind: codemap.EdgeCalls, Count: 1}},
	}
	m.Annotate()

	db, err := store.Open(filepath.Join(t.TempDir(), "map.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if err := db.Save(m); err != nil {
		t.Fatal(err)
	}

	for label, tc := range map[string]struct {
		opts store.SearchOptions
		want string
	}{
		"two characters":            {store.SearchOptions{Query: "ID"}, "getId"},
		"one character in a path":   {store.SearchOptions{Query: "_"}, "getId"},
		"an underscore in a prefix": {store.SearchOptions{File: "t_user"}, "getId"},
		"a percent in a prefix":     {store.SearchOptions{File: "t%"}, ""},
	} {
		got, err := db.SearchSymbols(&tc.opts)
		if err != nil || names(got) != tc.want {
			t.Errorf("%s: %q %v, want %q", label, names(got), err, tc.want)
		}
	}

	orphans, err := db.Orphans("", 0)
	if err != nil || names(orphans) != "getId,islandHead" {
		t.Errorf("orphans %q %v: islandTail has a caller", names(orphans), err)
	}
}
