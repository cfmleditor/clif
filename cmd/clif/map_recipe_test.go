package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/codemap/store"
)

// watchOnce builds a map of dir with flags, makes a change before or after the
// watcher starts, and returns the map once it has synced.
func watchOnce(t *testing.T, flags *graphFlags, before, after func()) *store.Store {
	t.Helper()

	flags.db = filepath.Join(t.TempDir(), "map.db")
	flags.quiet, flags.level = true, "function"

	if _, err := buildGraph(flags); err != nil {
		t.Fatal(err)
	}

	if before != nil {
		before()
	}

	w := newMCPMapWatcher(flags.paths[0], flags.db)
	w.pollInterval, w.debounce = 20*time.Millisecond, 40*time.Millisecond

	w.Start(context.Background())
	defer w.Stop()

	if after != nil {
		after()
	}

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if n, _ := w.status()["syncCount"].(int); n > 0 {
			db, err := store.OpenReadOnly(flags.db)
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = db.Close() })

			return db
		}
	}

	t.Fatalf("no sync: %+v", w.status())

	return nil
}

func hasSymbol(t *testing.T, db *store.Store, name string) bool {
	t.Helper()

	syms, err := db.SearchSymbols(&store.SearchOptions{Query: name, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}

	return len(syms) > 0
}

const (
	oneFunc = "component {\n\tfunction firstFunc() { return arrayLen( [] ); }\n}\n"
	twoFunc = "component {\n\tfunction firstFunc() { return arrayLen( [] ); }\n\tfunction addedFunc() {}\n}\n"
)

func TestTheWatcherRebuildsTheMapAsItWasBuilt(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	job := filepath.Join(first, "jobs", "Job.cfc")

	writeTestFile(t, job, oneFunc)
	writeTestFile(t, filepath.Join(second, "Other.cfc"), "component {\n\tfunction otherFunc() {}\n}\n")

	flags := &graphFlags{paths: []string{first, second}, entryGlobs: []string{"jobs/*"}, builtins: true, unresolved: true}
	db := watchOnce(t, flags, nil, func() { writeTestFile(t, job, twoFunc) })

	if !hasSymbol(t, db, "addedFunc") || !hasSymbol(t, db, "otherFunc") {
		t.Error("want the added function, and the second folder kept")
	}

	node, err := db.Node("jobs/Job.cfc::firstfunc")
	if err != nil {
		t.Fatal(err)
	}

	if !node.Entry {
		t.Error("--entry was forgotten")
	}

	if stats, err := db.Stats(); err != nil || stats.Files != 2 {
		t.Errorf("stats = %+v, %v", stats, err)
	}

	if out, err := db.Callees("jobs/Job.cfc::firstfunc", 5); err != nil || len(out) == 0 {
		t.Errorf("--builtins and --unresolved were forgotten: callees %v, %v", out, err)
	}
}

func TestTheWatcherSeesEveryFolderAndCatchesUp(t *testing.T) {
	root := t.TempDir()
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib", "Lib.cfc")

	writeTestFile(t, filepath.Join(app, ".clif.json"), `{"workspaceName": "w", "workspacePaths": [".", "../lib"]}`)
	writeTestFile(t, filepath.Join(app, "App.cfc"), "component {}\n")

	change := func() { writeTestFile(t, lib, twoFunc) }

	for name, when := range map[string][2]func(){"while watching": {nil, change}, "before": {change, nil}} {
		t.Run(name, func(t *testing.T) {
			writeTestFile(t, lib, oneFunc)

			if !hasSymbol(t, watchOnce(t, &graphFlags{paths: []string{app}}, when[0], when[1]), "addedFunc") {
				t.Error("the change is not in the map")
			}
		})
	}
}

// A map given a --root it was not built under does not name what to read.
func TestAConfinedWatcherStaysUnderItsRoot(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	made := mapRecipe{Paths: []string{elsewhere}}

	w := newMCPMapWatcher(root, filepath.Join(root, "none.db"))
	w.confined = true

	if got := w.paths(&made); len(got) != 1 || got[0] != root {
		t.Errorf("paths = %v, want %s alone", got, root)
	}

	if got := savedRecipe(w.dbPath); got.Paths != nil {
		t.Errorf("recipe of no map = %+v", got)
	}

	if _, err := os.Stat(w.dbPath); err == nil {
		t.Error("reading a map that is not there created it")
	}
}
