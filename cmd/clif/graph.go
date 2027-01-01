package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	cfpath "github.com/cfmleditor/clif/internal/path"

	"github.com/cfmleditor/clif/internal/codemap"
	"github.com/cfmleditor/clif/internal/codemap/store"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

const graphUsage = `usage: clif graph [options] <dir> [...]

Build a whole-project map: every function and file, and the calls,
instantiations, inheritance and includes between them.

  --db <file>      save the map to a SQLite database, and reuse its per-file
                   cache so an unchanged file is not parsed again
  --no-cache       with --db, rebuild every file rather than reusing the cache
  --format <f>     text (default), json, jsonl, dot, mermaid, html
  --level <l>      function (default), call, file, package
                     function: functions and files, with every relationship
                     call:     only functions and the calls between them
                     file:     one node per file
                     package:  one node per directory
  --out <file>     write here instead of stdout
  --from <id>      keep only what these node ids reach (repeatable)
  --live           keep only what an entry point reaches
  --detached       keep only what no entry point reaches
  --under <path>   scope to this path prefix, keeping the nodes just outside
                   it that an edge crosses into, so callers from elsewhere
                   still appear (marked as boundary nodes)
  --under-strict   with --under, cut hard at the prefix instead
  --unresolved     include calls that resolved to nothing
  --builtins       include calls to built-in CFML functions
  --no-infer-args  do not type an untyped argument from what its callers pass it
                   (as unresolved --no-infer-args; on by default so the map and
                   unresolved accept the same calls)
  --entry <glob>   also treat files matching this as entry points, for code a
                   runner invokes by a constructed name (repeatable), e.g.
                   --entry '../migrations' --entry 'tasks/*'
  --utility <glob> mark files as infrastructure rather than application code
                   (repeatable, and added to any in .clif.json). They
                   stay in the map and every ranking says so; the html report
                   can then set them aside on request.
                   e.g. --utility 'packages/acme/core/context.cfc'
  --hide-utility   open the html report with utility code switched off (the
                   toggle is still there; nothing is removed from the page)
  --one-config     read every file under the scan root's own .clif.json,
                   instead of each file's nearest one
  --workers <n>    scan parallelism (default: GOMAXPROCS)
  --limit <n>      list length in the text report (default 20)
  --quiet          no progress on stderr

The "codemap" block of .clif.json carries the entry and utility globs,
so every run describes the same codebase; these flags add to it.

Every declared function is in the map whether or not anything calls it.
Unreachable code is not dropped: it becomes its own island with its own
root, which --detached lists and the html view draws as a separate tree.
`

type graphFlags struct {
	db          string
	noCache     bool
	format      string
	level       string
	out         string
	under       string
	underStrict bool
	entryGlobs  []string
	utilGlobs   []string
	hideUtility bool
	from        []string
	live        bool
	detached    bool
	unresolved  bool
	builtins    bool
	noInferArgs bool
	oneConfig   bool
	workers     int
	limit       int
	quiet       bool
	noVacuum    bool
	paths       []string
}

func cmdGraph(args []string) {
	flags, err := parseGraphFlags(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n\n%s", err, graphUsage)
		os.Exit(1)
	}

	requirePaths(flags.paths)

	m, err := buildGraph(&flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	m, err = applyGraphViews(m, &flags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	if err := writeGraph(m, &flags); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func parseGraphFlags(args []string) (graphFlags, error) {
	f := graphFlags{format: "text", level: "function", limit: 20}

	for i := 0; i < len(args); i++ {
		next := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}

			i++

			return args[i], nil
		}

		var err error

		switch a := args[i]; a {
		case "--db":
			f.db, err = next(a)
		case "--no-cache":
			f.noCache = true
		case "--format":
			f.format, err = next(a)
		case "--level":
			f.level, err = next(a)
			if err == nil && !slices.Contains([]string{"function", "call", "file", "package"}, f.level) {
				err = fmt.Errorf("unknown level %q (want function, call, file or package)", f.level)
			}
		case "--out":
			f.out, err = next(a)
		case "--under":
			f.under, err = next(a)
		case "--under-strict":
			f.underStrict = true
		case "--entry":
			var v string

			v, err = next(a)
			f.entryGlobs = append(f.entryGlobs, v)
		case "--utility":
			var v string

			v, err = next(a)
			f.utilGlobs = append(f.utilGlobs, v)
		case "--from":
			var v string

			v, err = next(a)
			f.from = append(f.from, v)
		case "--workers":
			var v string

			v, err = next(a)
			if err == nil {
				var n int
				if n, err = strconv.Atoi(v); err != nil || n < 1 {
					err = fmt.Errorf("bad --workers %q (must be >= 1)", v)
				} else {
					f.workers = n
				}
			}
		case "--limit":
			var v string

			v, err = next(a)
			if err == nil {
				var n int
				if n, err = strconv.Atoi(v); err != nil || n < 0 {
					err = fmt.Errorf("bad --limit %q (must be >= 0)", v)
				} else {
					f.limit = n
				}
			}
		case "--live":
			f.live = true
		case "--detached":
			f.detached = true
		case "--unresolved":
			f.unresolved = true
		case "--builtins":
			f.builtins = true
		case "--no-infer-args":
			f.noInferArgs = true
		case "--hide-utility":
			f.hideUtility = true
		case "--one-config":
			f.oneConfig = true
		case "--quiet":
			f.quiet = true
		case "-h", "--help":
			fmt.Fprint(os.Stderr, graphUsage)
			os.Exit(0)
		default:
			if strings.HasPrefix(a, "-") {
				err = fmt.Errorf("unknown option %q", a)
			} else {
				f.paths = append(f.paths, a)
			}
		}

		if err != nil {
			return f, err
		}
	}

	if len(f.paths) == 0 {
		return f, errors.New("no directory given")
	}

	if f.live && f.detached {
		return f, errors.New("--live and --detached are opposites; pass at most one")
	}

	return f, nil
}

// absoluteGraphRoot makes every path absolute, in place, and is the root of
// the map: the first path, or its directory when that is a file. Every path is
// made absolute before anything reads it: without a config the paths as typed
// are the scan roots, and `graph .` indexed every file under a relative URI,
// so each resolved call then named a target relPath turned into
// `../../../x.cfc`, a node the map does not have, and the edge was dropped.
func absoluteGraphRoot(paths []string) (string, error) {
	for i, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", fmt.Errorf("resolving %s: %w", p, err)
		}

		paths[i] = abs
	}

	root := paths[0]

	if info, err := os.Stat(root); err == nil && !info.IsDir() {
		root = filepath.Dir(root)
	}

	return root, nil
}

// reportConfigs tells the person which configs the scan will resolve files under.
func reportConfigs(found []string) {
	fmt.Fprintf(os.Stderr, "Resolving each file under its own config (%d found):\n", len(found))

	for _, c := range found {
		fmt.Fprintf(os.Stderr, "  %s\n", c)
	}
}

// openGraphStore opens the database --db names and, unless --no-cache, its
// file cache. Both are nil without --db.
func openGraphStore(f *graphFlags) (*store.Store, *store.Cache, error) {
	if f.db == "" {
		return nil, nil, nil
	}

	db, err := store.Open(f.db)
	if err != nil {
		return nil, nil, err
	}

	if f.noCache {
		return db, nil, nil
	}

	cache := db.NewCache()

	return db, cache, nil
}

// finishGraph writes the cache back and saves the map. The map is saved
// before any view narrows it: a database holding a filtered map would answer
// every later question about a subset of the codebase while looking like it
// held all of it.
func finishGraph(f *graphFlags, m *codemap.Map, db *store.Store, cache *store.Cache, made *mapRecipe) error {
	if cache != nil {
		if err := cache.Flush(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not write the file cache: %v\n", err)
		}

		if hits, misses := cache.Hits(); !f.quiet {
			fmt.Fprintf(os.Stderr, "Cache: %d hits, %d misses\n", hits, misses)
		}
	}

	if db == nil {
		return nil
	}

	if err := db.Save(m); err != nil {
		return err
	}

	if err := made.save(db); err != nil {
		return err
	}

	var pruneErr error
	if f.noVacuum {
		pruneErr = db.PruneCacheNoVacuum(m.Fingerprint)
	} else {
		pruneErr = db.PruneCache(m.Fingerprint)
	}

	if pruneErr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not prune old cache generations: %v\n", pruneErr)
	}

	if !f.quiet {
		fmt.Fprintf(os.Stderr, "Saved %d nodes and %d edges to %s\n", len(m.Nodes), len(m.Edges), f.db)
	}

	return nil
}

// buildGraph takes its flags by pointer because it merges the config's codemap
// settings into them, and the caller renders from the same struct. By value, that
// merge was discarded on return: the map was built with the config's entry and
// utility globs and then written with the flags as typed, so --hide-utility set
// in config silently did nothing to the report.
func buildGraph(f *graphFlags) (*codemap.Map, error) {
	return buildGraphCtx(context.Background(), f)
}

func buildGraphCtx(ctx context.Context, f *graphFlags) (*codemap.Map, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// One metadata and content cache for the whole run, shared by every
	// resolver: NewBatchResolver wraps the file system it is given, so handing
	// each config's resolver the bare one gave each a cache of its own, and a
	// map of acmeweb's eleven configs re-read and re-stat'ed the same files once
	// per config (27% of its CPU in system calls).
	fsys := vfs.CacheMetadata(vfs.OS{})

	root, err := absoluteGraphRoot(f.paths)
	if err != nil {
		return nil, err
	}

	scanRoots, fallback, shared, settings := routeWorkspace(fsys, root, f)

	// Before the config's globs are added, and before any file is read.
	made := recipeOf(f)
	if f.db != "" {
		made.Sources = stampsHash(snapshotCFMLStamps(watchedConfig(root), scanRoots...))
	}

	// Config supplies the entry and utility globs; the command line adds to them
	// rather than replacing them, so a one-off question needs no config change and
	// cannot silently drop the project's own settings. Applied here rather than
	// inside routeWorkspace, which takes its flags by value — the merge it did
	// there was discarded on return, and the only symptom was a map built as
	// though the config said nothing.
	f.entryGlobs = append(slices.Clone(settings.Entry), f.entryGlobs...)
	f.utilGlobs = append(slices.Clone(settings.Utility), f.utilGlobs...)
	f.hideUtility = f.hideUtility || settings.HideUtility

	files := cfpath.CollectCFML(fsys, scanRoots)
	if len(files) == 0 {
		return nil, fmt.Errorf("no CFML files found under %s", strings.Join(scanRoots, ", "))
	}

	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	configs := newConfigSet(fsys, shared, &fallback)
	seedRootConfig(fsys, configs, root, &fallback)

	if found, _ := daemon.FindConfig(root); found == nil && fallback.Resolver != nil {
		configs.assumeApps(fallback.Resolver.WorkspaceFolders)
	}

	if !f.oneConfig {
		configs.preload(scanRoots)

		if found := configs.Configs(); len(found) > 1 && !f.quiet {
			reportConfigs(found)
		}
	}

	db, cache, err := openGraphStore(f)
	if err != nil {
		return nil, err
	}

	if db != nil {
		defer func() { _ = db.Close() }()
	}

	opts := codemap.Options{
		Root:              root,
		Files:             files,
		FS:                fsys,
		Resolver:          fallback.Resolver,
		Workers:           f.workers,
		ConfigExtra:       configs.Fingerprint(),
		EntryGlobs:        f.entryGlobs,
		UtilityGlobs:      f.utilGlobs,
		IncludeUnresolved: f.unresolved,
		IncludeBuiltins:   f.builtins,
		InferArgs:         !f.noInferArgs,
	}

	if cache != nil {
		opts.Cache = cache
	}

	// Without this every file is read under whichever config sits above the scan
	// root, which on a workspace of several applications means most of the code is
	// resolved with somebody else's resolvers and produces no edges at all.
	if !f.oneConfig {
		opts.ConfigFor = configs.For
	}

	if !f.quiet {
		opts.Progress = graphProgress()
	}

	m := codemap.BuildContext(ctx, &opts)

	if !f.quiet {
		fmt.Fprintf(os.Stderr, "\n")
	}

	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err := finishGraph(f, m, db, cache, &made); err != nil {
		return nil, err
	}

	return m, nil
}

// graphProgress throttles to one line a second. A build over thousands of files
// calls this thousands of times, and a stderr write per file costs more than the
// parse it is reporting on.
func graphProgress() func(codemap.Phase, int, int) {
	last := time.Now()

	return func(phase codemap.Phase, done, total int) {
		if done < total && time.Since(last) < time.Second {
			return
		}

		last = time.Now()

		fmt.Fprintf(os.Stderr, "\r%s %d/%d   ", phase, done, total)
	}
}

func applyGraphViews(m *codemap.Map, f *graphFlags) (*codemap.Map, error) {
	return m.View(&codemap.View{
		Under: f.under, UnderStrict: f.underStrict, From: f.from, Live: f.live, Detached: f.detached, Level: f.level,
	})
}

func writeGraph(m *codemap.Map, f *graphFlags) error {
	out := os.Stdout

	var file *os.File

	if f.out != "" {
		var err error

		file, err = os.Create(f.out)
		if err != nil {
			return fmt.Errorf("creating %s: %w", f.out, err)
		}

		defer func() {
			if file != nil {
				_ = file.Close()
			}
		}()

		out = file
	}

	w := bufio.NewWriter(out)

	var err error

	switch f.format {
	case "json":
		err = m.WriteJSON(w)
	case "jsonl":
		err = m.WriteJSONL(w)
	case "dot":
		err = m.WriteDOT(w)
	case "mermaid":
		err = m.WriteMermaid(w, 2000)
	case "html":
		err = m.WriteHTML(w, codemap.HTMLOptions{
			Title:       "Code map — " + filepath.Base(m.Root),
			HideUtility: f.hideUtility,
		})
	case "text":
		err = m.WriteText(w, f.limit)
	default:
		return fmt.Errorf("unknown format %q (want text, json, jsonl, dot, mermaid or html)", f.format)
	}

	if err != nil {
		return err
	}

	// Flushed explicitly, not deferred: a failure here is a truncated file, and a
	// deferred flush would discard that error and report success.
	if err := w.Flush(); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	if file != nil {
		err := file.Close()
		file = nil

		if err != nil {
			return fmt.Errorf("closing %s: %w", f.out, err)
		}
	}

	if f.out != "" && !f.quiet {
		fmt.Fprintf(os.Stderr, "Wrote %s (%d nodes, %d edges)\n", f.out, len(m.Nodes), len(m.Edges))
	}

	return nil
}

// routeWorkspace loads the config governing root, collects the files to scan, and
// builds the fallback resolution environment.
//
// Shared by `graph` and `routes` so the two cannot disagree about which config
// governs a file — a diagnostic that scanned a different workspace from the build
// it is meant to explain would be worse than none.
func routeWorkspace(fsys vfs.FS, root string, f *graphFlags) (scanRoots []string, fallback codemap.FileConfig, shared *index.Index, settings config.CodeMap) {
	cfg, _ := daemon.FindConfig(root)

	var workspaceFolders []string

	if cfg != nil {
		workspaceFolders = cfg.WorkspaceFolders()
		settings = cfg.CodeMap()

		if !f.quiet {
			fmt.Fprintf(os.Stderr, "Using config: %s\n", cfg.Path)

			if n := len(settings.Entry) + len(settings.Utility); n > 0 {
				fmt.Fprintf(os.Stderr, "  %d entry and %d utility globs from config\n",
					len(settings.Entry), len(settings.Utility))
			}
		}
	}

	scanRoots = workspaceFolders
	if len(scanRoots) == 0 {
		scanRoots = f.paths
	}

	workspaceFolders = cliWorkspaceFolders(fsys, cfg, scanRoots)

	// One index for the whole scan, shared by every config: function signatures are
	// a property of the workspace, not of whose resolvers you read them under.
	shared = index.New()

	// The same settings, and the same builder, as `unresolved`: a map that
	// resolved a different set of calls from the report it is compared with is
	// not a map of the same code. Without a config this includes the framework
	// the project is assumed to be.
	bs, assumed := batchSettings(fsys, cfg, workspaceFolders)
	if len(assumed) > 0 && !f.quiet {
		fmt.Fprintf(os.Stderr, "Assuming framework context from project source: %s (override with .clif.json)\n", strings.Join(assumed, ", "))
	}

	resolver := resolve.NewBatchResolver(fsys, shared, &bs)

	// The bean map is the root config's, with each scanned root's
	// Application.cfc beanPaths, as the editor builds it. One map serves
	// every config, as one index does.
	resolver.LoadBeans(bs.BeanPaths)

	fallback = codemap.FileConfig{Resolver: resolver}

	return scanRoots, fallback, shared, settings
}
