package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/cfmleditor/clif/internal/codemap/store"
)

// recipeKey is the store's meta key for a map's mapRecipe.
const recipeKey = "recipe"

// mapRecipe is how a saved map was built, kept beside it so that mcp --watch
// rebuilds the same map. Rebuilt from defaults, a map built with --entry lost
// its entry points at the first edit, and one built with --builtins its edges.
type mapRecipe struct {
	Paths       []string `json:"paths,omitempty"`
	Entry       []string `json:"entry,omitempty"`
	Utility     []string `json:"utility,omitempty"`
	Unresolved  bool     `json:"unresolved,omitempty"`
	Builtins    bool     `json:"builtins,omitempty"`
	NoInferArgs bool     `json:"noInferArgs,omitempty"`
	OneConfig   bool     `json:"oneConfig,omitempty"`
	// Sources is the state of the files the map was built from (stampsHash), so
	// a watcher can tell when it starts that some have changed since.
	Sources string `json:"sources,omitempty"`
}

// recipeOf is the recipe f asks for, its paths already absolute.
func recipeOf(f *graphFlags) mapRecipe {
	return mapRecipe{
		Paths:       slices.Clone(f.paths),
		Entry:       slices.Clone(f.entryGlobs),
		Utility:     slices.Clone(f.utilGlobs),
		Unresolved:  f.unresolved,
		Builtins:    f.builtins,
		NoInferArgs: f.noInferArgs,
		OneConfig:   f.oneConfig,
	}
}

func (r *mapRecipe) save(db *store.Store) error {
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encoding the map's options: %w", err)
	}

	return db.SetMeta(recipeKey, string(data))
}

// savedRecipe reads the recipe of the map at path; the zero one, which is the
// defaults, for a map from before recipes or one that cannot be read.
func savedRecipe(path string) mapRecipe {
	var r mapRecipe

	// Opening a database that is not there creates it.
	if _, err := os.Stat(path); err != nil {
		return r
	}

	db, err := store.OpenReadOnly(path)
	if err != nil {
		return r
	}

	defer func() { _ = db.Close() }()

	data, err := db.Meta(recipeKey)
	if err != nil || json.Unmarshal([]byte(data), &r) != nil {
		return mapRecipe{}
	}

	return r
}

// stampsHash identifies a snapshot of the source files.
func stampsHash(stamps map[string]fileStamp) string {
	h := sha256.New()

	for _, path := range slices.Sorted(maps.Keys(stamps)) {
		_, _ = fmt.Fprintf(h, "%q %d %d\n", path, stamps[path].size, stamps[path].modTime.UnixNano())
	}

	return hex.EncodeToString(h.Sum(nil))
}
