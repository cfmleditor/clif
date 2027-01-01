package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/daemon"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// mcpWorkspace holds a lazily initialized, incrementally refreshed workspace
// resolver shared across live MCP tools (explain_call, find_references,
// get_type_hierarchy, resolve_route).
//
// Building the index lazily keeps MCP startup instantaneous; refreshing only
// files whose mtime changed (or rebuilding if a .clif.json changed) keeps
// subsequent calls fast while staying accurate as files are edited on disk.
type mcpWorkspace struct {
	root string

	mu                 sync.Mutex
	env                *explainEnv
	cfg                *daemon.Config
	cfgPath            string
	cfgStamp           fileStamp
	projects           map[string]fileStamp // the config files below the workspace folders
	fileModTime        map[string]fileStamp
	invalidateChildren func()
}

func newMCPWorkspace(root string) *mcpWorkspace {
	return &mcpWorkspace{root: root}
}

func (w *mcpWorkspace) get() (*explainEnv, *daemon.Config, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	absRoot, err := filepath.Abs(w.root)
	if err != nil {
		return nil, nil, fmt.Errorf("resolving workspace root %s: %w", w.root, err)
	}

	cfg, _ := daemon.FindConfig(absRoot)

	var (
		cfgPath  string
		cfgStamp fileStamp
	)

	if cfg != nil && cfg.Path != "" {
		cfgPath = cfg.Path
		if info, statErr := os.Stat(cfgPath); statErr == nil {
			cfgStamp = stampOf(info)
		}
	}

	if w.env == nil || cfgPath != w.cfgPath || !cfgStamp.same(w.cfgStamp) || !w.refreshLocked() {
		return w.rebuildLocked(absRoot, cfg, cfgPath, cfgStamp)
	}

	return w.env, w.cfg, nil
}

// files returns a snapshot of the workspace CFML paths already collected by get.
func (w *mcpWorkspace) files() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	out := make([]string, 0, len(w.fileModTime))
	for f := range w.fileModTime {
		out = append(out, f)
	}

	return out
}

func (w *mcpWorkspace) rebuildLocked(absRoot string, cfg *daemon.Config, cfgPath string, cfgStamp fileStamp) (*explainEnv, *daemon.Config, error) {
	fsys := vfs.OS{}
	env := newExplainEnv(absRoot, true, &unresolvedFlags{})

	if env == nil || env.resolver == nil {
		return nil, nil, fmt.Errorf("could not index the workspace at %s", w.root)
	}

	// Drop the frozen vfs.CacheMetadata (up to 128 MiB) and disable SnapshotScan
	// now that bulk indexing is complete, so subsequent incremental refreshes
	// read current disk bytes and caches remain bounded over long MCP sessions.
	env.resolver.EndBatchMode(fsys)
	env.opt.ResolverFor, w.invalidateChildren = perFileLiveResolver(cfg)

	mtimes := make(map[string]fileStamp)

	cfpath.WalkCFML(fsys, env.opt.WorkspaceFolders, func(path string, info os.FileInfo) {
		mtimes[path] = stampOf(info)
	})

	w.env = env
	w.cfg = cfg
	w.cfgPath = cfgPath
	w.cfgStamp = cfgStamp
	w.fileModTime = mtimes
	w.projects = projectConfigs(w.env.opt.WorkspaceFolders, w.fileModTime)

	return w.env, w.cfg, nil
}

// projectConfigs is the config files of the projects in folders: those in a
// directory that holds one of files, or in one above it.
func projectConfigs(folders []string, files map[string]fileStamp) map[string]fileStamp {
	out := make(map[string]fileStamp)
	seen := make(map[string]bool)

	cleanFolders := make([]string, len(folders))
	for i, folder := range folders {
		cleanFolders[i] = filepath.Clean(folder)
	}

	underAny := func(dir string) bool {
		for _, root := range cleanFolders {
			if dir == root {
				return true
			}

			if _, ok := cfpath.Under(dir, root); ok {
				return true
			}
		}

		return false
	}

	for _, root := range cleanFolders {
		parent := filepath.Dir(root)
		if parent != root && !underAny(parent) {
			seen[parent] = true
		}
	}

	for f := range files {
		for dir := filepath.Dir(f); !seen[dir]; {
			seen[dir] = true

			stats := make(map[string]fileStamp)

			trusted := config.TrustedCandidates(dir, func(path string) (os.FileInfo, error) {
				info, err := os.Stat(path)
				if err == nil {
					stats[path] = stampOf(info)
				}

				return info, err
			}, func(string, string) {})

			for _, path := range trusted {
				if st, ok := stats[path]; ok {
					out[path] = st
				}
			}

			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}

			dir = parent
		}
	}

	return out
}

// refreshLocked reads what changed on disk, and reports whether that was
// enough: a project's settings are read once, so changed ones need a rebuild.
func (w *mcpWorkspace) refreshLocked() bool {
	fsys := vfs.OS{}
	seen := make(map[string]struct{}, len(w.fileModTime))

	var changed []string

	cfpath.WalkCFML(fsys, w.env.opt.WorkspaceFolders, func(f string, info os.FileInfo) {
		seen[f] = struct{}{}

		// The size too: two writes within one tick of a coarse clock leave the
		// time as it was.
		now := stampOf(info)
		if prev, ok := w.fileModTime[f]; !ok || !now.same(prev) {
			changed = append(changed, f)
			w.fileModTime[f] = now
		}
	})

	removed := false

	for f := range w.fileModTime {
		if _, ok := seen[f]; !ok {
			w.env.resolver.Index.RemoveFile(cfpath.ToURI(f))
			delete(w.fileModTime, f)

			removed = true
		}
	}

	if !maps.EqualFunc(w.projects, projectConfigs(w.env.opt.WorkspaceFolders, w.fileModTime), fileStamp.same) {
		return false
	}

	if len(changed) > 0 || removed {
		w.env.resolver.InvalidatePaths()

		if w.invalidateChildren != nil {
			w.invalidateChildren()
		}
	}

	if len(changed) > 0 {
		// As the first index was made: each file under its own project.
		resolve.IndexFilesUnder(changed, w.env.resolverFor, nil)

		for _, f := range changed {
			w.env.resolver.CallerFileChanged(f)

			if own := w.env.resolverFor(f); own != w.env.resolver {
				own.CallerFileChanged(f)
			}
		}
	}

	return true
}
