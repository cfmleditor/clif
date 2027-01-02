package codemap

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	cflog "github.com/cfmleditor/clif/internal/log"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Phase names the stage a build is in, for progress reporting.
type Phase string

// The phases of a build.
const (
	// PhaseIndex is the first pass: every .cfc's signatures into the index, so the
	// second pass has something to resolve calls against.
	PhaseIndex Phase = "index"

	// PhaseScan is the second pass: parse each file and emit its edges.
	PhaseScan Phase = "scan"
)

// FileConfig is the resolution environment one file is read in.
//
// It is per file, not per build, because a workspace is routinely several
// applications side by side and each keeps its own .clif.json. Applying one
// application's componentResolvers to another's source does not fail loudly — it
// simply resolves nothing, and those files come out of the map with no edges at
// all. In one real workspace that was 11,387 of 11,682 functions in the sibling
// applications showing no caller, which reads as dead code rather than as the map
// having been built with the wrong resolvers.
//
// The Index inside Resolver is normally shared across every FileConfig: function
// signatures are a property of the workspace, not of whose config you read them
// under. Only the resolver chain and the mappings differ.
type FileConfig struct {
	// Resolver carries everything a parse and a resolution of this file take:
	// the resolvers, mappings, property rules and lookups. The map parses with
	// it exactly as `unresolved` does (resolve.Resolver.ParseFile).
	Resolver *resolve.Resolver

	// Routes, when set, resolves the framework routes found in this file's
	// source. Nil leaves route edges out entirely.
	Routes *route.Resolver
}

// Options configures a build.
type Options struct {
	// Root is the directory node paths are reported relative to. Files outside it
	// still appear, addressed by a ../ path.
	Root string

	// Files are the absolute paths to scan. Only .cfc files are indexed in the
	// first pass; every CFML file is scanned in the second.
	Files []string

	FS       vfs.FS
	Resolver *resolve.Resolver

	// Workers bounds the scan's parallelism. Zero means GOMAXPROCS.
	Workers int

	// IncludeUnresolved keeps edges to calls that resolved to nothing, pointing at
	// a KindExternal node. Off by default: on a codebase without thorough resolver
	// config these outnumber the real edges and drown the map. The Stats count them
	// either way, so turning this off hides them from the picture, not from you.
	IncludeUnresolved bool

	// IncludeBuiltins keeps calls to built-in CFML functions. Almost never wanted —
	// every file calls len() and structNew(), and the edges say nothing about the
	// project's own structure.
	IncludeBuiltins bool

	// InferArgs types an untyped argument from what every caller passes it, as
	// `unresolved` does by default (resolve.Resolver.InferArgsFiles). Without it
	// the map leaves as unresolved a call `unresolved` accepts, and Svc::use has
	// no edge into the component its argument always holds.
	//
	// It is opt-in because it changes what the resolver does for as long as Build
	// runs: the resolvers ConfigFor hands out get InferArgsFiles set to the
	// scanned files, and have it cleared on return, so a caller sharing a live
	// resolver with other work (the editor's) must leave it off. It also widens
	// the cache fingerprint to every template's content, since a caller may be a
	// page: an edit to one then invalidates the cache, which it otherwise does
	// not.
	InferArgs bool

	// EntryGlobs marks files as entry points by path, in addition to the ones the
	// map works out for itself (.cfm pages, remote methods, Application.cfc hooks).
	//
	// It exists because plenty of real code is invoked by something the codebase
	// never names. A release-script directory whose files a runner loads by
	// constructing their name, a scheduled-task folder, a plugin directory: those
	// are reached at runtime and no static analysis can see it. In one workspace
	// 10,639 of 11,374 apparently-unreferenced functions were release scripts of
	// exactly this kind — correctly unreferenced, and wrong to read as dead code.
	//
	// Patterns are matched with path.Match against the node's slash-separated path
	// relative to Root, and against each path segment prefix, so "migrations/*" and
	// "../migrations/*" both work the way a reader expects.
	EntryGlobs []string

	// UtilityGlobs marks files as infrastructure rather than application code —
	// the logging, the PDF writer, the context accessor every request touches.
	//
	// Marked, not excluded. These are the most-depended-on code in a workspace and
	// removing them would misreport what depends on what; leaving them
	// unmarked makes every ranking a list of them and ties every part of the graph
	// to every other. The reader decides, and the label is what lets them.
	//
	// Matched exactly as EntryGlobs are.
	UtilityGlobs []string

	// ConfigExtra is mixed into the cache fingerprint. A caller that resolves files
	// under several .clif.json files puts their contents here: the resolver
	// chain decides what a call site resolves to, so a cached edge set computed
	// under one set of resolvers must not be served after they change. Leaving it
	// empty is right only when the configuration cannot vary.
	ConfigExtra string

	// ConfigFor returns the resolution environment for one file. When nil, every
	// file is read under the single Resolver/Resolvers/… set above, which is right
	// only when the whole scan is governed by one .clif.json.
	//
	// It is called once per file from several goroutines and must be safe for that.
	ConfigFor func(file string) FileConfig

	// Cache, if set, lets an unchanged file skip parsing entirely. See [Cache] for
	// why it is keyed by a workspace fingerprint as well as by file content.
	Cache Cache

	// Progress, if set, is called as the build advances. It must be safe to call
	// from several goroutines.
	Progress func(phase Phase, done, total int)

	// declared is the name, lowercased, of every function the index held
	// after the first pass: asked of the index during the scan, the answer
	// would depend on what other workers had read by then.
	declared map[string]bool
}

// Cache stores what one file contributed, so a rebuild can skip re-parsing it.
//
// The two-part key is the whole design. A file's own content hash is not enough:
// resolving a call site reads the index built from every other .cfc, so moving a
// method in file B changes what file A's unchanged text resolves to. Keying on
// content alone would serve a stale edge set and the map would quietly disagree
// with the code.
//
// The fingerprint covers every indexed .cfc, so editing any component invalidates
// every cached entry and the build is a full one — correct, and no worse than
// having no cache. Editing .cfm pages, which is most editing, leaves the
// fingerprint alone and the cache serves nearly everything. That asymmetry is the
// honest shape of the problem rather than a shortcut around it.
//
// Both methods must be safe to call from several goroutines.
type Cache interface {
	Load(fingerprint, contentHash string) (*FileGraph, bool)
	Save(fingerprint, contentHash string, g *FileGraph) error
}

// cfcLifecycle is the set of Application.cfc methods the engine calls rather than
// the codebase — the roots that make an Application.cfc reachable at all. Without
// them a perfectly live application looks entirely orphaned.
var cfcLifecycle = map[string]bool{
	"onapplicationstart": true, "onapplicationend": true,
	"onsessionstart": true, "onsessionend": true,
	"onrequeststart": true, "onrequest": true, "onrequestend": true,
	"onerror": true, "onmissingtemplate": true, "onabort": true,
	"oncfcrequest": true, "ondeactivate": true,
}

// builderVersion is part of every cache fingerprint. Raise it with any change
// to what a file's graph holds (the parse, the resolver, addRefs, addCalls):
// a cached FileGraph is keyed on the source and its environment, so without
// it a --db cache serves the edges the previous build drew.
const builderVersion = 4

// Build makes a whole-project map.
//
// Two passes, for the reason `unresolved` makes two: resolving a call needs every
// component's signatures already indexed, and a single pass would resolve calls
// against whatever happened to be indexed by then — an answer that changes with
// file order.
//
// The scan streams. A parsed file's ParseResult is turned into edges and dropped
// before the next one is read, so peak memory is the worker count, not the
// workspace: holding a few thousand ExtractCalls parse trees at once is gigabytes,
// and holding eight is nothing.
func Build(opts *Options) *Map {
	return BuildContext(context.Background(), opts)
}

// BuildContext is Build with cancellation support via ctx. When ctx is
// cancelled, indexing and scanning stop early and return the partial map.
func BuildContext(ctx context.Context, opts *Options) *Map {
	defer resolve.BatchTextCaches()()

	// A copy: the defaults below are filled into it, and must not reach the
	// caller's options.
	o := *opts
	opts = &o

	start := time.Now()

	if opts.Workers <= 0 {
		opts.Workers = runtime.GOMAXPROCS(0)
	}

	root := opts.Root
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}

	opts.EntryGlobs, opts.UtilityGlobs = typedPaths(root, opts.EntryGlobs), typedPaths(root, opts.UtilityGlobs)

	if opts.ConfigFor == nil {
		single := FileConfig{Resolver: opts.Resolver}
		opts.ConfigFor = func(string) FileConfig { return single }
	}

	ctxDone := func() bool {
		return ctx != nil && ctx.Err() != nil
	}

	if ctxDone() {
		return &Map{Root: root, Level: LevelFunction}
	}

	// Before the index pass: indexing a file is what fills the caller index.
	if opts.InferArgs {
		defer inferArgsFrom(opts)()
	}

	fingerprint := indexPass(opts)
	opts.declared = declaredNames(opts.Resolver)

	m := &Map{Root: root, Level: LevelFunction, Fingerprint: fingerprint}
	if ctxDone() {
		return m
	}

	c := newCollector(m)

	results := make(chan *FileGraph, opts.Workers*2)

	var wg sync.WaitGroup

	jobs := make(chan string)

	for range opts.Workers {
		wg.Go(func() {
			for f := range jobs {
				if ctxDone() {
					continue
				}

				results <- scanFileRecovered(opts, root, f, fingerprint)
			}
		})
	}

	go func() {
		defer close(jobs)

		for _, f := range opts.Files {
			if ctx != nil {
				select {
				case <-ctx.Done():
					return
				case jobs <- f:
				}
			} else {
				jobs <- f
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	done := 0
	total := len(opts.Files)

	var open []*FileGraph

	for r := range results {
		done++

		if opts.Progress != nil {
			opts.Progress(PhaseScan, done, total)
		}

		if len(r.pending) > 0 {
			open = append(open, r)

			continue
		}

		c.merge(r)
	}

	if ctxDone() {
		return &Map{Root: root, Level: LevelFunction, Fingerprint: fingerprint}
	}

	// The index holds everything the scan reached now, so the calls whose
	// fate rests on a count are decided against the same index however the
	// workers were scheduled.
	for _, r := range open {
		if ctxDone() {
			return &Map{Root: root, Level: LevelFunction, Fingerprint: fingerprint}
		}

		r.settle(opts)

		if opts.Cache != nil && r.cacheHash != "" {
			_ = opts.Cache.Save(fingerprint, r.cacheHash, r)
		}

		c.merge(r)
	}

	c.finish()

	m.Stats.Files = len(opts.Files)
	m.Stats.Functions = countKind(m.Nodes, KindFunction)
	m.Stats.Utility = countUtility(m.Nodes)
	m.Stats.BuildMillis = time.Since(start).Milliseconds()

	// Islands, reachability and roots are properties of the finished graph, not of
	// any one file, so they can only be filled in once every file has been merged.
	m.Annotate()

	return m
}

// indexPass fills the resolver's index with every .cfc's signatures and every
// template's includes, and returns a fingerprint of everything it indexed.
//
// The includes are what a bare call resolves through when a page calls a
// function a template beside it declares, because both are included by the same
// page (Lucee's admin includes info.bundle.create.cfm from info.bundle.cfm, which
// declares byteFormat). This pass recorded only components', so a template's
// includes reached the index only when something indexed it during the parallel
// scan, and whether a page saw its includer's functions depended on which
// goroutine got there first: the same build of Lucee's map differed by up to a
// dozen edges from run to run. The unresolved scan has always recorded them all
// up front (unresolved.indexOne).
//
// The fingerprint is what a [Cache] keys on alongside each file's own hash: it
// identifies the resolution environment a cached edge set was computed against.
// It is derived from the paths and content hashes of the indexed components in
// sorted order, so it is stable across runs and across the parallel scan that
// follows.
func indexPass(opts *Options) string {
	// Indexing is the shared parallel pass; what the fingerprint needs from each
	// file is collected as it goes and written out in sorted order afterwards, so
	// it does not depend on which worker finished first.
	type indexed struct {
		includes []string
		sum      [sha256.Size]byte
	}

	var (
		mu   sync.Mutex
		got  = make(map[string]indexed, len(opts.Files))
		done int
	)

	opts.Resolver.IndexFiles(opts.Files, func(f, content string, includes []string) {
		var ix indexed

		ix.includes = includes

		// A component's content is always part of the environment; a page's only
		// when InferArgs is on, because it can then be the caller that types an
		// argument.
		if cfpath.IsCFCFile(f) || opts.InferArgs {
			ix.sum = sha256.Sum256([]byte(content))
		}

		mu.Lock()
		defer mu.Unlock()

		got[f] = ix
		done++

		if opts.Progress != nil {
			opts.Progress(PhaseIndex, done, len(opts.Files))
		}
	})

	var cfcs, templates []string

	for _, f := range opts.Files {
		if _, ok := got[f]; !ok {
			continue
		}

		if cfpath.IsCFCFile(f) {
			cfcs = append(cfcs, f)
		} else {
			templates = append(templates, f)
		}
	}

	sort.Strings(cfcs)
	sort.Strings(templates)

	fp := sha256.New()

	// hash.Hash.Write never returns an error, so neither can a Fprintf to one.
	_, _ = fmt.Fprintf(fp, "builder\x00%d\n", builderVersion)
	_, _ = fmt.Fprintf(fp, "config\x00%s\n", opts.ConfigExtra)

	// What else decides a file's nodes and edges. Without these, a cached map
	// asked for with another --entry, --utility or --unresolved, or from
	// another root, answered as the first one had.
	_, _ = fmt.Fprintf(fp, "options\x00%q\x00%q\x00%q\x00%t\x00%t\n",
		opts.Root, opts.EntryGlobs, opts.UtilityGlobs, opts.IncludeUnresolved, opts.IncludeBuiltins)

	if opts.InferArgs {
		_, _ = fmt.Fprintf(fp, "infer-args\n")
	}

	for _, f := range cfcs {
		_, _ = fmt.Fprintf(fp, "%s\x00%x\n", f, got[f].sum)
	}

	// A template's includes decide what its includers' and its own bare calls
	// reach, so they are part of the environment a cached edge set was
	// computed in: the paths go into the fingerprint, not the content, so
	// editing a page's body still leaves every other file's cache valid.
	for _, f := range templates {
		if includes := got[f].includes; len(includes) > 0 {
			_, _ = fmt.Fprintf(fp, "%s\x00includes\x00%s\n", f, strings.Join(includes, "\x00"))
		}

		// A page can be the caller that decides an argument's type.
		if opts.InferArgs {
			_, _ = fmt.Fprintf(fp, "%s\x00content\x00%x\n", f, got[f].sum)
		}
	}

	return hex.EncodeToString(fp.Sum(nil))
}

func declaredNames(r *resolve.Resolver) map[string]bool {
	names := map[string]bool{}
	if r == nil || r.Index == nil {
		return names
	}

	for _, f := range r.Index.AllFunctions() {
		names[strings.ToLower(f.Name)] = true
	}

	return names
}

// inferArgsFrom sets InferArgsFiles on every distinct resolver the scan will
// use and returns what puts them back. It runs after indexPass, as unresolved's
// does: the caller search needs the index complete.
func inferArgsFrom(opts *Options) (restore func()) {
	seen := map[*resolve.Resolver]bool{}

	var set []*resolve.Resolver

	for _, f := range opts.Files {
		r := opts.ConfigFor(f).Resolver
		// A resolver that already infers arguments (the editor's, once its
		// workspace is indexed) searches the workspace's callers and keeps its
		// caller index current as files change: swapping the index out for
		// the run and back lost those changes, and writing InferArgsFiles on
		// a resolver others are reading is a race.
		if r != nil && len(r.InferArgsFiles) > 0 {
			continue
		}

		if r != nil && !seen[r] {
			seen[r] = true
			set = append(set, r)
		}
	}

	prev := make([][]string, len(set))

	for i, r := range set {
		prev[i] = r.InferArgsFiles
		r.InferArgsFiles = opts.Files
	}

	// Every resolver searches the same files for callers, so the index of who
	// calls what is built once for all of them rather than once each.
	restoreCallers := resolve.ShareCallerIndex(set)

	return func() {
		restoreCallers()

		for i, r := range set {
			r.InferArgsFiles = prev[i]
		}
	}
}

// FileGraph is one file's contribution, ready to merge. Nodes marked provisional
// are placeholders for something another file owns — a call into a file this scan
// has not reached yet, or one outside the scanned set entirely.
//
// It is exported, with exported fields, because it is the unit a [Cache] stores:
// the whole point of caching is to skip re-parsing an unchanged file, and that
// means the thing parsing produced has to survive a round trip through JSON.
type FileGraph struct {
	Nodes       []Node `json:"nodes"`
	Provisional []Node `json:"provisional"`
	Edges       []Edge `json:"edges"`
	Stats       Stats  `json:"stats"`

	// pending are the calls whose classification waits for the index to be
	// complete (resolve.ClassifyOptions.DeferCounts); settle adds what they
	// contribute. cacheHash is the content hash to store the file under once
	// they have, for a file the cache could not store when it was scanned.
	pending     []pendingCall
	cacheHash   string
	scopePR     *parser.ParseResult
	topScopes   []parser.FuncScope
	scopesIndex bool
}

// pendingCall is a call in a FileGraph left open: its class, the resolver of
// its file, the node it is made from and the label it would be drawn with.
type pendingCall struct {
	class    *resolve.Pending
	resolver *resolve.Resolver
	from     string
	label    string
}

// settle adds what the pending calls contribute to the file's graph, against
// the index as it now is: a built-in is counted so, and any other is an
// unresolved call (an accepted one, set aside for its reason alone, always
// was), drawn as an external node when the options ask for those.
func (res *FileGraph) settle(opts *Options) {
	for i := range res.pending {
		p := &res.pending[i]

		if v, _ := p.class.Settle(p.resolver); v == resolve.Builtin {
			res.Stats.Builtin++

			if opts.IncludeBuiltins {
				to := ExternalID(p.label)
				res.Provisional = append(res.Provisional, Node{ID: to, Kind: KindExternal, Name: p.label})
				res.addCallEdge(p.from, to, true)
			}

			continue
		}

		res.Stats.Unresolved++

		if !opts.IncludeUnresolved {
			continue
		}

		to := ExternalID(p.label)
		res.Provisional = append(res.Provisional, Node{ID: to, Kind: KindExternal, Name: p.label})
		res.addCallEdge(p.from, to, true)
	}

	res.pending = nil
}

// scanFileRecovered is scanFile, with a panic on the file recorded and the
// file counted as failed. It runs on a worker goroutine, which the caller's
// recovery does not cover: the editor's generateCodeMap builds a map inside
// the language server, and one bad file ended it.
func scanFileRecovered(opts *Options, root, file, fingerprint string) (res *FileGraph) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "code map scan panic", rec, cflog.String("file", file))

			res = &FileGraph{Stats: Stats{Failed: 1}}
		}
	}()

	return scanFile(opts, root, file, fingerprint)
}

func scanFile(opts *Options, root, file, fingerprint string) *FileGraph {
	res := &FileGraph{}

	content, err := vfs.ReadString(opts.FS, file)
	if err != nil {
		res.Stats.Unreadable = 1

		return res
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		res.Stats.Unreadable = 1

		return res
	}

	// The key holds the path as well as the content: what a file's graph says is
	// a function of where it is (its node ids, and every path resolved from its
	// directory), so two byte-identical files are two entries. Keyed on content
	// alone, the second served the first's graph and dropped out of the map.
	h := sha256.New()
	_, _ = io.WriteString(h, file)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, content)
	hash := hex.EncodeToString(h.Sum(nil))

	if opts.Cache != nil {
		if cached, ok := opts.Cache.Load(fingerprint, hash); ok {
			cached.Stats.Cached = 1

			return cached
		}
	}

	baseDir := filepath.Dir(file)
	rel := relPath(root, file)
	isCFC := cfpath.IsCFCFile(file)
	cfg := opts.ConfigFor(file)

	// The parse is the resolver's: the same one `unresolved` makes, plus links.
	spec := resolve.BatchSpec()
	spec.Links = true
	pr := cfg.Resolver.ParseFile(file, content, spec)

	base := filepath.Base(file)
	isApplication := strings.EqualFold(base, "Application.cfc") || strings.EqualFold(base, "Application.cfm")

	// A .cfm is an entry point by definition: something outside the codebase asks
	// for it by URL. A .cfc is not — it is reached through one, with Application.cfc
	// the exception: the engine loads it per request without anything in the
	// codebase naming it, so treating it like any other component reported every
	// application's own front door as unreferenced code.
	utility := MatchesEntryGlob(opts.UtilityGlobs, rel)

	res.Nodes = append(res.Nodes, Node{
		ID:      FileID(rel),
		Kind:    KindFile,
		Name:    base,
		File:    rel,
		Entry:   !isCFC || isApplication || MatchesEntryGlob(opts.EntryGlobs, rel),
		Utility: utility,
	})

	// A file named by an entry glob has its public methods marked too: a runner
	// that loads a component by a constructed name calls into it by a constructed
	// method name just as often, so marking only the file would leave everything
	// inside it looking unreachable.
	res.addFunctions(pr, rel, isApplication, MatchesEntryGlob(opts.EntryGlobs, rel), utility)
	res.addExtends(&cfg, pr, rel, baseDir, root)
	res.addRefs(&cfg, pr, rel, baseDir, root)
	res.addIncludes(&cfg, pr, rel, file, root)
	res.addCalls(opts, &cfg, pr, rel, baseDir, root)
	res.addOtherUses(opts, &cfg, pr, rel, file, root)
	res.addRoutes(&cfg, pr, rel, root, content)

	// Drop the temporary callerID scope index so open FileGraphs kept in memory
	// until Build settles pending calls do not pin the full ParseResult.
	res.scopePR = nil
	res.topScopes = nil
	res.scopesIndex = false

	if opts.Cache != nil {
		if len(res.pending) > 0 {
			// Not yet what the file contributes: Build stores it once the
			// pending calls are settled.
			res.cacheHash = hash
		} else {
			// A cache write that fails is a slow next build, not a wrong one, so it is
			// not worth failing the scan over or serialising a mutex around.
			_ = opts.Cache.Save(fingerprint, hash, res)
		}
	}

	return res
}

func (res *FileGraph) addFunctions(pr *parser.ParseResult, rel string, isApplication, entryFile, utility bool) {
	access := make(map[string]string, len(pr.Scopes))
	for _, sc := range pr.Scopes {
		access[strings.ToLower(sc.Name)] = sc.Access
	}

	for i := range pr.Funcs {
		f := &pr.Funcs[i]
		lower := strings.ToLower(f.Name)
		acc := access[lower]

		// Reachable from outside the codebase: exposed as a remote method, or an
		// Application.cfc method the engine itself invokes.
		entry := strings.EqualFold(acc, "remote") ||
			(isApplication && cfcLifecycle[lower]) ||
			(entryFile && !strings.EqualFold(acc, "private"))

		res.Nodes = append(res.Nodes, Node{
			ID:      FuncID(rel, f.Name),
			Kind:    KindFunction,
			Name:    f.Name,
			File:    rel,
			Line:    f.Line,
			Access:  acc,
			Entry:   entry,
			Utility: utility,
		})

		res.Edges = append(res.Edges, Edge{
			From:  FileID(rel),
			To:    FuncID(rel, f.Name),
			Kind:  EdgeContains,
			Count: 1,
		})
	}
}

func (res *FileGraph) addExtends(cfg *FileConfig, pr *parser.ParseResult, rel, baseDir, root string) {
	if pr.Extends == "" {
		return
	}

	to, ok := res.targetFile(cfg, pr.Extends, baseDir, root)
	if !ok {
		return
	}

	res.Edges = append(res.Edges, Edge{From: FileID(rel), To: to, Kind: EdgeExtends, Count: 1})
}

// addRefs draws an instantiates edge for every component a component-level
// variable is given (an injected property among them, which is how a WireBox
// service holds its dependencies) and for every component the file builds.
//
// The refs alone were not enough: `var s = new Svc()` and an inline `new
// Svc().handle()` are not component-level, and drew no edge (#308). A
// construction already drawn through its ref, on the same line, is not
// counted twice.
func (res *FileGraph) addRefs(cfg *FileConfig, pr *parser.ParseResult, rel, baseDir, root string) {
	type site struct {
		line uint32
		comp string
	}

	built := make(map[site]bool, len(pr.Instantiations))
	for i := range pr.Instantiations {
		built[site{pr.Instantiations[i].Line, strings.ToLower(pr.Instantiations[i].Component)}] = true
	}

	edge := func(component string, line uint32) {
		to, ok := res.targetFile(cfg, component, baseDir, root)
		if !ok {
			return
		}

		res.Edges = append(res.Edges, Edge{
			From:  res.callerID(pr, rel, line),
			To:    to,
			Kind:  EdgeInstantiates,
			Count: 1,
		})
	}

	for i := range pr.ComponentRefs {
		ref := &pr.ComponentRefs[i]
		if ref.Component == "" || ref.Component == "$any" || built[site{ref.Line, strings.ToLower(ref.Component)}] {
			continue
		}

		edge(ref.Component, ref.Line)
	}

	for i := range pr.Instantiations {
		edge(pr.Instantiations[i].Component, pr.Instantiations[i].Line)
	}
}

// addRoutes resolves the framework routes written in this file and joins the file
// to what a dispatcher will reach through them.
//
// The edge is from the *file*, not from whichever function the attribute sits in.
// A route in a page's markup is reached when the page is rendered, and attributing
// it to the enclosing function would claim the function invokes it, which is a
// different and usually false statement.
//
// Every target is emitted, not just the first. A view shared between products
// resolves into whichever product serves the page and that cannot be known
// statically, so picking one would be a guess presented as a fact; all of them
// marked Dynamic is the honest shape. On one workspace 497 of 523 resolvable
// routes had exactly one target anyway.
func (res *FileGraph) addRoutes(cfg *FileConfig, pr *parser.ParseResult, rel, root, content string) {
	if cfg.Routes == nil || !cfg.Routes.Config.Enabled() {
		return
	}

	file := filepath.Join(root, filepath.FromSlash(rel))

	found := route.Scan(content, &cfg.Routes.Config)
	for i := range found {
		ref := &found[i]
		// An example in a doc comment reaches nothing.
		if !cfg.Routes.Follows(file, ref) || pr.InComment(content, int(ref.Line), int(ref.Col)) {
			continue
		}

		res.Stats.Routes++

		targets := cfg.Routes.ResolveFrom(file, ref)
		if len(targets) == 0 {
			res.Stats.RoutesUnresolved++

			continue
		}

		for i := range targets {
			t := &targets[i]

			at := t.Path

			// The action may be one the handler inherits: from a framework's
			// component, which is not on the map, it is the handler's file.
			if t.Kind == route.KindController && t.Method != "" {
				if def := cfg.Resolver.HandlerAction(t.Path, t.Method); def != nil && frameworkapi.IsStubURI(string(def.URI)) {
					t.Method = ""
				} else if def != nil && def.URI != "" {
					at = cfpath.FromURI(string(def.URI))
				}
			}

			toRel := relPath(root, at)

			to := FileID(toRel)
			if t.Kind == route.KindController && t.Method != "" {
				to = FuncID(toRel, t.Method)
			}

			res.Provisional = append(res.Provisional, Node{
				ID: to, Kind: nodeKindFor(t), Name: routeNodeName(t, toRel),
				File: toRel, Component: t.Component,
			})

			res.Edges = append(res.Edges, Edge{
				From: FileID(rel), To: to, Kind: EdgeRoute, Count: 1,
				Dynamic: len(targets) > 1,
			})
		}
	}
}

func nodeKindFor(t *route.Target) NodeKind {
	if t.Kind == route.KindController && t.Method != "" {
		return KindFunction
	}

	return KindFile
}

func routeNodeName(t *route.Target, rel string) string {
	if t.Kind == route.KindController && t.Method != "" {
		return t.Method
	}

	return filepath.Base(rel)
}

// addIncludes joins the code that includes a template, or calls a custom tag,
// to the template, found as the resolver finds it (Resolver.TemplatesUsed). The map once had a lookup of its own, over the parse's
// document links: it had none of the includes inside a function, or written
// through a mapping, and drew a form's action or a link to a page as an include.
func (res *FileGraph) addIncludes(cfg *FileConfig, pr *parser.ParseResult, rel, file, root string) {
	for _, use := range cfg.Resolver.TemplatesUsed(pr, file) {
		target := use.File
		if abs, err := filepath.Abs(target); err == nil {
			target = abs
		}

		toRel := relPath(root, target)
		if toRel == rel {
			continue
		}

		res.Provisional = append(res.Provisional, Node{
			ID: FileID(toRel), Kind: KindFile, Name: filepath.Base(target), File: toRel,
		})
		res.Edges = append(res.Edges, Edge{
			From: res.callerID(pr, rel, use.Line), To: FileID(toRel), Kind: EdgeIncludes, Count: 1,
		})
	}
}

// addOtherUses draws a call to each function the file uses without calling it:
// invoke( o, "save" ), arrayMap( rows, variables.clean ). Without them, a
// function used only so was listed as unreferenced.
func (res *FileGraph) addOtherUses(opts *Options, cfg *FileConfig, pr *parser.ParseResult, rel, file, root string) {
	own := make(map[string]bool, len(pr.Funcs))
	for i := range pr.Funcs {
		own[strings.ToLower(pr.Funcs[i].Name)] = true
	}

	uses := refs.OtherUses(cfg.Resolver, file, pr, func(name string) bool { return own[name] || opts.declared[name] })
	for i := range uses {
		u := &uses[i]
		if !frameworkapi.IsStubURI(string(u.Target.URI)) {
			res.addCallEdge(res.callerID(pr, rel, u.Line), funcNodeFor(root, u.Target), false)
		}
	}
}

func (res *FileGraph) addCalls(opts *Options, cfg *FileConfig, pr *parser.ParseResult, rel, baseDir, root string) {
	calls := pr.AllCalls()

	for i := range calls {
		call := &calls[i]

		res.Stats.CallSites++

		class := cfg.Resolver.ClassifyCall(call, pr, baseDir, resolve.ClassifyOptions{WantTarget: true, DeferCounts: true})
		target, reason := class.Target, class.Reason
		from := res.callerID(pr, rel, call.Line)

		if class.Pending != nil {
			// A receiver nothing typed, whose fate rests on how many components
			// declare the method: decided once every file has been scanned. It
			// is an unresolved call or a built-in, never a resolved one.
			res.pending = append(res.pending, pendingCall{class: class.Pending, resolver: cfg.Resolver, from: from, label: strings.Clone(externalLabel("", call))})

			continue
		}

		// A builtin is set aside after resolution, not before. A workspace
		// function may share a name with a built-in or a member method — init,
		// add, close, get, isValid and about sixty others do in one real codebase
		// — and testing the name first threw away every call to them before
		// anything looked for a definition. A call that resolved to a real
		// definition is a call to that definition, whatever else shares its name.
		// What counts as a builtin is the resolver's, the one `unresolved` uses.
		if class.Verdict == resolve.Builtin || (class.Verdict == resolve.Accepted && !target.Kind.Definite() && resolve.IsBuiltinCall(call)) {
			res.Stats.Builtin++

			if opts.IncludeBuiltins {
				label := externalLabel(target.Component, call)
				to := ExternalID(label)
				res.Provisional = append(res.Provisional, Node{
					ID: to, Kind: KindExternal, Name: label,
				})
				res.addCallEdge(from, to, true)
			}

			continue
		}

		switch {
		case target.Kind.Definite() && frameworkapi.IsStubURI(string(target.URI)):
			// A framework's bundled API is checked against but is not part of
			// the codebase: the call resolved, and the map has no file for it,
			// as it had none when the framework was simply missing.
			res.Stats.Resolved++

			if opts.IncludeUnresolved {
				to := ExternalID(externalLabel(target.Component, call))
				res.Provisional = append(res.Provisional, Node{
					ID: to, Kind: KindExternal, Name: externalLabel(target.Component, call),
				})
				res.addCallEdge(from, to, false)
			}

		case target.Kind.Definite() && target.URI != "":
			res.Stats.Resolved++
			res.addCallEdge(from, funcNodeFor(root, target), false)

		case reason == "":
			res.Stats.Dynamic++

			to, ok := res.targetFile(cfg, target.Component, baseDir, root)
			if !ok {
				if !opts.IncludeUnresolved {
					continue
				}

				to = ExternalID(externalLabel(target.Component, call))
				res.Provisional = append(res.Provisional, Node{
					ID: to, Kind: KindExternal, Name: externalLabel(target.Component, call),
				})
			}

			res.addCallEdge(from, to, true)

		default:
			res.Stats.Unresolved++

			if !opts.IncludeUnresolved {
				continue
			}

			to := ExternalID(externalLabel("", call))
			res.Provisional = append(res.Provisional, Node{
				ID: to, Kind: KindExternal, Name: externalLabel("", call),
			})
			res.addCallEdge(from, to, true)
		}
	}
}

func (res *FileGraph) addCallEdge(from, to string, dynamic bool) {
	if from == to {
		return
	}

	res.Edges = append(res.Edges, Edge{From: from, To: to, Kind: EdgeCalls, Count: 1, Dynamic: dynamic})
}

// callerID names the node a line belongs to: the enclosing function, or the file
// itself for top-level code. Attributing top-level code to the file rather than
// dropping it is what keeps .cfm pages in the graph at all — a page is almost
// entirely top-level code, and it is where every request starts.
func (res *FileGraph) callerID(pr *parser.ParseResult, rel string, line uint32) string {
	if res.scopePR != pr {
		res.scopePR = pr
		res.topScopes, res.scopesIndex = outerScopes(pr.Scopes)
	}

	l := int(line)

	if !res.scopesIndex {
		for _, sc := range pr.Scopes {
			if l >= sc.Start && l <= sc.End {
				return FuncID(rel, sc.Name)
			}
		}

		return FileID(rel)
	}

	i := sort.Search(len(res.topScopes), func(k int) bool { return res.topScopes[k].End >= l })
	if i < len(res.topScopes) && l >= res.topScopes[i].Start {
		return FuncID(rel, res.topScopes[i].Name)
	}

	return FileID(rel)
}

// outerScopes extracts the outer-envelope scopes from scopes in O(S) while
// preserving first-match semantics for nested scopes (e.g. a <cffunction>
// containing a <cfscript> function). Returns ok=false if scopes are not sorted
// by Start, in which case callerID falls back to the linear scan.
func outerScopes(scopes []parser.FuncScope) ([]parser.FuncScope, bool) {
	if len(scopes) == 0 {
		return nil, true
	}

	out := make([]parser.FuncScope, 0, len(scopes))
	prevStart := scopes[0].Start
	maxEnd := -1

	for _, sc := range scopes {
		if sc.Start < prevStart {
			return nil, false
		}

		prevStart = sc.Start
		if sc.End <= maxEnd {
			// Fully contained in an earlier outer scope, which always wins
			// first-match lookup for every line in [sc.Start, sc.End].
			continue
		}

		out = append(out, sc)
		maxEnd = sc.End
	}

	return out, true
}

// targetFile turns a component dot-path into a file node id, recording a
// provisional node for it. It reports false when the path names no file on disk.
func (res *FileGraph) targetFile(cfg *FileConfig, component, baseDir, root string) (string, bool) {
	if component == "" || component == "$any" || strings.HasPrefix(component, "$builtin.") {
		return "", false
	}

	resolved := cfg.Resolver.ComponentPath(component, baseDir)
	if resolved == "" || frameworkapi.IsStub(resolved) {
		return "", false
	}

	rel := relPath(root, resolved)

	res.Provisional = append(res.Provisional, Node{
		ID:        FileID(rel),
		Kind:      KindFile,
		Name:      filepath.Base(resolved),
		File:      rel,
		Component: component,
	})

	return FileID(rel), true
}

func funcNodeFor(root string, target resolve.CallTarget) string {
	return FuncID(relPath(root, cfpath.FromURI(string(target.URI))), target.FuncName)
}

func externalLabel(component string, call *parser.CallSite) string {
	if component != "" && component != "$any" {
		return component + "." + call.FuncName
	}

	if call.Variable != "" {
		return call.Variable + "." + call.FuncName
	}

	return call.FuncName
}

// relPath reports file relative to root, slash-separated so a node id is the same
// string on every platform. A file outside root keeps its ../ prefix rather than
// being dropped — it is still a real file and still part of the graph.
func relPath(root, file string) string {
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return filepath.ToSlash(file)
	}

	return filepath.ToSlash(rel)
}

// MatchesEntryGlob reports whether rel is named by one of the patterns.
//
// Each pattern is tried against the whole path and against every leading portion
// of it, so "../migrations" marks everything beneath it without the caller having to
// write "../migrations/**" — path.Match has no "**", and requiring a trailing "/*" per
// directory level is a footgun rather than a feature.
func MatchesEntryGlob(globs []string, rel string) bool {
	if len(globs) == 0 {
		return false
	}

	for _, g := range globs {
		if ok, err := path.Match(g, rel); err == nil && ok {
			return true
		}

		// Directory prefix: "../migrations" matches "../migrations/a/b.cfc".
		if strings.HasPrefix(rel, strings.TrimSuffix(g, "/")+"/") {
			return true
		}

		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if ok, err := path.Match(g, dir); err == nil && ok {
				return true
			}
		}
	}

	return false
}

func countUtility(nodes []Node) int {
	n := 0

	for i := range nodes {
		if nodes[i].Utility {
			n++
		}
	}

	return n
}

func countKind(nodes []Node, kind NodeKind) int {
	n := 0

	for i := range nodes {
		if nodes[i].Kind == kind {
			n++
		}
	}

	return n
}

// collector merges per-file results into one map, deduplicating nodes by id and
// edges by (from, to, kind).
type collector struct {
	m           *Map
	nodes       map[string]Node
	provisional map[string]bool
	edges       map[edgeKey]*Edge
}

type edgeKey struct {
	from, to string
	kind     EdgeKind
}

func newCollector(m *Map) *collector {
	return &collector{
		m:           m,
		nodes:       make(map[string]Node),
		provisional: make(map[string]bool),
		edges:       make(map[edgeKey]*Edge),
	}
}

// compareNodes is a total order over the fields a placeholder can differ in,
// so choosing between two of them never falls back on arrival order.
func compareNodes(a, b *Node) int {
	return cmp.Or(
		cmp.Compare(a.Name, b.Name),
		cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Access, b.Access),
		cmp.Compare(a.Component, b.Component),
		cmp.Compare(boolInt(a.Entry), boolInt(b.Entry)),
		cmp.Compare(boolInt(a.Abstract), boolInt(b.Abstract)),
	)
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

func (c *collector) merge(r *FileGraph) {
	for i := range r.Nodes {
		n := &r.Nodes[i]

		c.nodes[n.ID] = *n
		delete(c.provisional, n.ID)
	}

	// A provisional node never displaces a real one: the file that owns a node
	// knows its line, access and entry status, and a caller's placeholder knows
	// none of that. Whichever arrives first, the owner's wins.
	for i := range r.Provisional {
		n := &r.Provisional[i]

		existing, ok := c.nodes[n.ID]
		if ok && !c.provisional[n.ID] {
			continue
		}

		// Two placeholders for one id keep the same node whichever file was
		// merged first: files finish in no fixed order, and the first to arrive
		// used to name the node in the report. An external node is keyed by its
		// lowercased label, so `expandPath` and `ExpandPath` are one node; which
		// spelling it carries is arbitrary but fixed (the smallest, byte for
		// byte), because no source of the two is more right than the other.
		if ok && compareNodes(n, &existing) >= 0 {
			continue
		}

		c.nodes[n.ID] = *n
		c.provisional[n.ID] = true
	}

	for _, e := range r.Edges {
		k := edgeKey{e.From, e.To, e.Kind}

		existing, ok := c.edges[k]
		if !ok {
			cp := e
			c.edges[k] = &cp

			continue
		}

		existing.Count += e.Count

		// One confident edge is enough to stop calling the relationship a guess.
		if !e.Dynamic {
			existing.Dynamic = false
		}
	}

	c.m.Stats.CallSites += r.Stats.CallSites
	c.m.Stats.Resolved += r.Stats.Resolved
	c.m.Stats.Dynamic += r.Stats.Dynamic
	c.m.Stats.Unresolved += r.Stats.Unresolved
	c.m.Stats.Builtin += r.Stats.Builtin
	c.m.Stats.Unreadable += r.Stats.Unreadable
	c.m.Stats.Failed += r.Stats.Failed
	c.m.Stats.Cached += r.Stats.Cached
	c.m.Stats.Routes += r.Stats.Routes
	c.m.Stats.RoutesUnresolved += r.Stats.RoutesUnresolved
}

// finish sorts everything. A map that came out of a parallel scan is in whatever
// order the workers finished in, which differs between runs — and a map you cannot
// diff against yesterday's is most of the value gone.
func (c *collector) finish() {
	c.m.Nodes = slices.AppendSeq(make([]Node, 0, len(c.nodes)), maps.Values(c.nodes))

	sort.Slice(c.m.Nodes, func(i, j int) bool { return c.m.Nodes[i].ID < c.m.Nodes[j].ID })

	c.m.Edges = make([]Edge, 0, len(c.edges))

	for _, e := range c.edges {
		// An edge whose endpoint nothing declared points at a node that was never
		// created; drop it rather than emit a dangling reference a renderer has to
		// guess about.
		if _, ok := c.nodes[e.From]; !ok {
			continue
		}

		if _, ok := c.nodes[e.To]; !ok {
			continue
		}

		c.m.Edges = append(c.m.Edges, *e)
	}

	sort.Slice(c.m.Edges, func(i, j int) bool {
		a, b := c.m.Edges[i], c.m.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}

		if a.To != b.To {
			return a.To < b.To
		}

		return a.Kind < b.Kind
	})
}
