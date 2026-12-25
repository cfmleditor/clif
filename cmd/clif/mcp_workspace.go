package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/daemon"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// mcpWorkspace holds a lazily initialized, incrementally refreshed workspace
// resolver shared across live MCP tools (explain_call, find_references,
// get_type_hierarchy, resolve_route).
//
// Building the index lazily keeps MCP startup instantaneous; refreshing only
// files whose mtime changed (or rebuilding if .clif.json changed) keeps
// subsequent calls fast while staying accurate as files are edited on disk.
type mcpWorkspace struct {
	root string

	mu                 sync.Mutex
	env                *explainEnv
	cfg                *daemon.Config
	cfgPath            string
	cfgModTime         time.Time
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
		cfgPath string
		cfgMod  time.Time
	)

	if cfg != nil && cfg.Path != "" {
		cfgPath = cfg.Path
		if info, statErr := os.Stat(cfgPath); statErr == nil {
			cfgMod = info.ModTime()
		}
	}

	if w.env == nil || cfgPath != w.cfgPath || !cfgMod.Equal(w.cfgModTime) {
		return w.rebuildLocked(absRoot, cfg, cfgPath, cfgMod)
	}

	w.refreshLocked()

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

func (w *mcpWorkspace) rebuildLocked(absRoot string, cfg *daemon.Config, cfgPath string, cfgMod time.Time) (*explainEnv, *daemon.Config, error) {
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
		mtimes[path] = fileStamp{size: info.Size(), modTime: info.ModTime()}
	})

	w.env = env
	w.cfg = cfg
	w.cfgPath = cfgPath
	w.cfgModTime = cfgMod
	w.fileModTime = mtimes

	return w.env, w.cfg, nil
}

func (w *mcpWorkspace) refreshLocked() {
	fsys := vfs.OS{}
	seen := make(map[string]struct{}, len(w.fileModTime))

	var changed []string

	cfpath.WalkCFML(fsys, w.env.opt.WorkspaceFolders, func(f string, info os.FileInfo) {
		seen[f] = struct{}{}

		// The size too: two writes within one tick of a coarse clock leave the
		// time as it was.
		now := fileStamp{size: info.Size(), modTime: info.ModTime()}
		if prev, ok := w.fileModTime[f]; !ok || now.size != prev.size || !now.modTime.Equal(prev.modTime) {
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

	if len(changed) > 0 || removed {
		w.env.resolver.InvalidatePaths()

		if w.invalidateChildren != nil {
			w.invalidateChildren()
		}
	}

	if len(changed) > 0 {
		w.env.resolver.IndexFiles(changed, nil)

		for _, f := range changed {
			w.env.resolver.CallerFileChanged(f)
		}
	}
}
