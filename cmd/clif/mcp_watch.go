package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/daemon"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"

	cflog "github.com/cfmleditor/clif/internal/log"
)

type fileStamp struct {
	size    int64
	modTime time.Time
}

func stampOf(info os.FileInfo) fileStamp {
	return fileStamp{size: info.Size(), modTime: info.ModTime()}
}

// same compares the times as instants: == also compares how they are held.
func (s fileStamp) same(other fileStamp) bool {
	return s.size == other.size && s.modTime.Equal(other.modTime)
}

// mcpMapWatcher watches a workspace for CFML file edits and incrementally
// rebuilds codemap.db using buildGraph's SQLite file cache (WAL mode allows
// concurrent read-only queries while the sync commits).
type mcpMapWatcher struct {
	root         string
	dbPath       string
	confined     bool // --root was given, so nothing outside it is read by a path
	pollInterval time.Duration
	debounce     time.Duration
	build        func() error // rebuild, unless a test replaces it

	mu              sync.Mutex
	stamps          map[string]fileStamp
	pending         map[string]struct{}
	syncing         bool
	lastSynced      time.Time
	syncCount       int
	lastErr         string
	consecutiveErrs int
	nextRetry       time.Time
	dirtySince      time.Time
	cancel          context.CancelFunc
	done            chan struct{}
}

// maxWatchBackoff caps exponential retry backoff when background --watch
// rebuilds fail persistently, avoiding a tight full-repo rebuild loop every 3s.
const maxWatchBackoff = 60 * time.Second

func newMCPMapWatcher(root, dbPath string) *mcpMapWatcher {
	return &mcpMapWatcher{
		root:         root,
		dbPath:       dbPath,
		pollInterval: 3 * time.Second,
		debounce:     2 * time.Second,
		pending:      make(map[string]struct{}),
	}
}

// Start takes an initial snapshot of the workspace and launches the background
// watch loop. Call Stop to shut it down cleanly.
func (w *mcpMapWatcher) Start(parent context.Context) {
	w.mu.Lock()
	w.stamps = w.snapshot()

	// Files changed while nothing watched. A map from before this was recorded
	// cannot tell, and waits for a change as it did.
	if made := savedRecipe(w.dbPath); made.Sources != "" && made.Sources != stampsHash(w.stamps) {
		w.pending[w.root] = struct{}{}
		w.dirtySince = time.Now()
	}

	ctx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	w.done = make(chan struct{})
	w.mu.Unlock()

	go w.loop(ctx)
}

// Stop cancels the watch loop and waits for any in-flight sync to finish.
func (w *mcpMapWatcher) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	w.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if done != nil {
		<-done
	}
}

func (w *mcpMapWatcher) loop(ctx context.Context) {
	defer close(w.done)

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cflog.Guard(nil, "mcp map watch panic", func() { w.tick(ctx) })
		}
	}
}

func (w *mcpMapWatcher) tick(ctx context.Context) {
	now := time.Now()
	current := w.snapshot()

	w.mu.Lock()

	changed := diffStamps(w.stamps, current)
	if len(changed) > 0 {
		w.stamps = current
		for _, f := range changed {
			w.pending[f] = struct{}{}
		}

		w.dirtySince = now
		w.consecutiveErrs = 0
		w.nextRetry = time.Time{}
	}

	retryReady := w.nextRetry.IsZero() || !now.Before(w.nextRetry)
	shouldSync := ctx.Err() == nil && len(w.pending) > 0 && !w.syncing && !w.dirtySince.IsZero() && now.Sub(w.dirtySince) >= w.debounce && retryReady

	if shouldSync {
		w.syncing = true
	}

	w.mu.Unlock()

	if !shouldSync {
		return
	}

	panicked, err := w.buildRecovered(ctx)

	w.mu.Lock()
	w.syncing = false

	// A build that panics would likely panic again: it waits for the next
	// change rather than running again every poll.
	if panicked {
		w.dirtySince = time.Time{}
	}

	if err != nil {
		if ctx.Err() != nil {
			w.mu.Unlock()

			return
		}

		w.lastErr = err.Error()
		w.consecutiveErrs++

		backoff := w.pollInterval
		if backoff <= 0 {
			backoff = 3 * time.Second
		}

		for range min(w.consecutiveErrs-1, 5) {
			backoff *= 2
			if backoff >= maxWatchBackoff {
				backoff = maxWatchBackoff

				break
			}
		}

		w.nextRetry = time.Now().Add(backoff)
		fmt.Fprintf(os.Stderr, "clif mcp --watch: sync failed: %v (retrying in %s)\n", err, backoff)
	} else {
		w.lastErr = ""
		w.lastSynced = time.Now()
		w.syncCount++
		w.consecutiveErrs = 0
		w.nextRetry = time.Time{}

		clear(w.pending)

		w.dirtySince = time.Time{}
	}

	w.mu.Unlock()
}

// buildRecovered runs the build, turning a panic into its error: the watch loop
// is a goroutine of its own, and a panic there ended the MCP server.
func (w *mcpMapWatcher) buildRecovered(ctx context.Context) (panicked bool, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "mcp map rebuild panic", rec)

			panicked, err = true, fmt.Errorf("rebuild panicked: %v", rec)
		}
	}()

	if w.build != nil {
		return false, w.build()
	}

	return false, w.rebuildCtx(ctx)
}

func (w *mcpMapWatcher) rebuildCtx(ctx context.Context) error {
	made := savedRecipe(w.dbPath)
	flags := graphFlags{
		db:          w.dbPath,
		quiet:       true,
		noVacuum:    true,
		level:       "function",
		paths:       w.paths(&made),
		entryGlobs:  made.Entry,
		utilGlobs:   made.Utility,
		unresolved:  made.Unresolved,
		builtins:    made.Builtins,
		noInferArgs: made.NoInferArgs,
		oneConfig:   made.OneConfig,
	}

	_, err := buildGraphCtx(ctx, &flags)

	return err
}

func (w *mcpMapWatcher) status() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()

	pending := make([]string, 0, len(w.pending))
	for f := range w.pending {
		rel, err := filepath.Rel(w.root, f)
		if err == nil {
			pending = append(pending, filepath.ToSlash(rel))
		} else {
			pending = append(pending, f)
		}
	}

	slices.Sort(pending)

	out := map[string]any{
		"enabled":      true,
		"syncing":      w.syncing,
		"syncCount":    w.syncCount,
		"pendingFiles": pending,
	}

	if !w.lastSynced.IsZero() {
		out["lastSynced"] = w.lastSynced.UTC().Format(time.RFC3339)
	}

	if w.lastErr != "" {
		out["lastError"] = w.lastErr
	}

	return out
}

// paths are what the map was built over: the root too, unless --root gave
// another, and then only when they are all under that one.
func (w *mcpMapWatcher) paths(made *mapRecipe) []string {
	roots := confine.Roots(w.root)

	for _, p := range made.Paths {
		if _, err := os.Stat(p); err != nil {
			return []string{w.root}
		}

		if _, err := confine.Check(p, roots); w.confined && err != nil {
			return []string{w.root}
		}
	}

	if len(made.Paths) == 0 {
		return []string{w.root}
	}

	return slices.Clone(made.Paths)
}

// snapshot is the state of every file a rebuild would read: those in the
// config's workspacePaths, wherever they are, or under the map's own paths.
func (w *mcpMapWatcher) snapshot() map[string]fileStamp {
	made := savedRecipe(w.dbPath)
	paths := w.paths(&made)

	root, err := absoluteGraphRoot(paths)
	if err != nil {
		root = w.root
	}

	if cfg, _ := daemon.FindConfig(root); cfg != nil {
		if folders := cfg.WorkspaceFolders(); len(folders) > 0 {
			paths = folders
		}
	}

	return snapshotCFMLStamps(watchedConfig(root), paths...)
}

// watchedConfig is the config a map rooted at root is built by, the nearest
// above it, whether or not it parses; "" for none.
func watchedConfig(root string) string {
	for dir := root; ; {
		if found := config.CandidatesIn(dir); len(found) > 0 {
			return found[0]
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}

		dir = parent
	}
}

func snapshotCFMLStamps(cfgPath string, roots ...string) map[string]fileStamp {
	out := make(map[string]fileStamp)

	cfpath.WalkCFML(vfs.OS{}, roots, func(path string, info os.FileInfo) {
		out[path] = stampOf(info)
	})

	maps.Copy(out, projectConfigs(roots, out))

	if info, err := os.Stat(cfgPath); err == nil {
		out[cfgPath] = stampOf(info)
	}

	return out
}

func diffStamps(prev, curr map[string]fileStamp) []string {
	var changed []string

	for f, st := range curr {
		if old, ok := prev[f]; !ok || !old.same(st) {
			changed = append(changed, f)
		}
	}

	for f := range prev {
		if _, ok := curr[f]; !ok {
			changed = append(changed, f)
		}
	}

	return changed
}
