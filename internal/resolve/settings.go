package resolve

import (
	"path/filepath"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// AmbiguousImportReason introduces the qualified names of competing imports.
const AmbiguousImportReason = "ambiguous wildcard imports: "

// Settings is everything a batch tool decides a resolver with: the .clif.json
// (or the framework a project is assumed to be) reduced to plain fields.
//
// It exists so `unresolved`, `explain` and the code map build their resolver in
// one place. They each built their own, and each had drifted: on Masa CMS, with
// no config, `unresolved` assumed the mura preset and added the startup beans'
// resolvers and the map did neither, so 18,185 calls the one resolved the other
// reported — 21,962 against 3,786.
type Settings struct {
	CallerInferenceLimits    config.CallerInferenceLimits
	Resolvers                []parser.Resolver
	Mappings                 map[string]string
	StartupFiles             []string
	ExpressionMappings       map[string]string
	PropertyResolvers        []parser.PropertyResolver
	ServicePropertyResolvers map[string]string
	BeanPaths                map[string]string // configured beanPaths; Application.cfc's are added
	CustomTagPaths           []config.CustomTagPath
	WorkspaceFolders         []string
	ImplicitExtends          func(path string) string
	HelperScope              func(path string) bool
	WheelsPlugins            bool
	Stubs                    *frameworkapi.Set
	NativeEngine             string // "", "generic" or "lucee"; empty detects it from the layout
	// InterpolateAllText is features.outputContextInterpolation turned off.
	InterpolateAllText bool

	// InferArgsFiles are the files to search for the callers of a function, to
	// type an argument from what they pass it; empty leaves it off. It must be
	// set before files are indexed, which is when the caller index is filled.
	InferArgsFiles []string
	// SpeculativeReceivers is the opt-in fallback map a speculative scan adds.
	SpeculativeReceivers map[SpeculativeReceiver]string
}

// SettingsFromConfig is the resolution settings a resolved configuration
// describes, over the given workspace folders. The command line (a config file,
// or the framework a project is assumed to be) and the editor (the config its
// session was started with, plus what the editor sent) both reduce to a
// [config.Resolved], and this is the one place that becomes settings: what each
// rule means, which framework's bases and helpers and bundled API apply.
func SettingsFromConfig(r *config.Resolved, folders []string) Settings {
	s := Settings{
		CallerInferenceLimits:    r.CallerInferenceLimits,
		Mappings:                 r.Mappings,
		StartupFiles:             r.StartupFiles,
		ExpressionMappings:       r.ExpressionMappings,
		ServicePropertyResolvers: r.ServicePropertyResolvers,
		PropertyResolvers:        config.ParserPropertyResolvers(r.PropertyResolvers),
		BeanPaths:                r.BeanPaths,
		CustomTagPaths:           r.CustomTagPaths,
		WorkspaceFolders:         folders,
		ImplicitExtends:          config.ImplicitExtends(r.Frameworks),
		HelperScope:              config.HelperScope(r.Frameworks),
		WheelsPlugins:            config.WheelsPlugins(r.Frameworks),
		Stubs:                    frameworkapi.For(r.Frameworks),
		InterpolateAllText:       !r.Features.OutputContextInterpolation,
	}

	// The shell is registered by CommandBox itself. An unrelated command
	// named shell.cfc is not the runtime shell injected into modules.
	if s.Stubs.Path("commandbox.system.Shell") != "" {
		s.PropertyResolvers = append(s.PropertyResolvers, parser.PropertyResolver{Attribute: "inject", Match: "shell", Resolve: "commandbox.system.Shell"})
	}

	if len(r.ComponentResolvers) > 0 {
		s.Resolvers = config.ParserResolvers(r.ComponentResolvers)
	}

	// Fallback to bundled Java stubs for createObject("java", "...") and
	// `new java:...` after any project-configured resolvers or javaStubsPath.
	s.Resolvers = append(s.Resolvers, BundledJavaStubResolver())

	return s
}

// BundledJavaStubResolver is the fallback resolver that maps
// createObject("java", "some.Class") (and `new java:some.Class()`) directly to
// "some.Class" when a bundled Java stub exists and clif does not already have
// a built-in native Java contract for that class. Classes with native
// contracts (e.g. java.lang.String, java.lang.StringBuilder, java.util.Date)
// and unstubbed classes are left to the parser's native/dynamic handling.
func BundledJavaStubResolver() parser.Resolver {
	return parser.Resolver{
		Matcher: bundledJavaClassMatcher{inner: parser.JavaClass()},
		Resolve: "$1",
		Prefix:  "createObject",
	}
}

type bundledJavaClassMatcher struct{ inner parser.Matcher }

func (m bundledJavaClassMatcher) Match(expr string) ([]string, bool) {
	caps, ok := m.inner.Match(expr)
	if !ok || len(caps) == 0 {
		return nil, false
	}

	class := caps[0]
	if parser.NativeJavaComponent(class) != "" || frameworkapi.JavaStub(class) == "" {
		return nil, false
	}

	return caps, true
}

func (m bundledJavaClassMatcher) String() string { return m.inner.String() }

// NewBatchResolver is the resolver a batch run checks calls with, over idx.
//
// A batch run (a scan, an explain, the code map) reads files that do not change
// while it runs, so the resolver is a snapshot scan. The bean-resolver rules
// are settled here, before anything is indexed, because indexing parses with
// them. Files are indexed afterwards through [Resolver.IndexForBatch].
func NewBatchResolver(fsys vfs.FS, idx *index.Index, s *Settings) *Resolver {
	// Files do not change under a batch run, which is what SnapshotScan says and
	// what lets the filesystem answer a stat or a read once.
	r := NewResolver(vfs.CacheMetadata(fsys), idx, s)
	r.SnapshotScan = true
	r.InferArgsFiles = s.InferArgsFiles
	r.SpeculativeReceivers = s.SpeculativeReceivers
	r.Resolvers = r.BeanResolvers(s.BeanPaths)

	return r
}

// EndBatchMode transitions a batch-indexed resolver to a live filesystem for a
// long-lived process (such as the MCP server). Replacing the frozen
// vfs.CacheMetadata wrapper releases up to 128 MiB of cached file text and
// ensures subsequent refreshes read current disk bytes; clearing SnapshotScan
// re-enables bounded caches and live directory invalidation.
func (r *Resolver) EndBatchMode(fsys vfs.FS) {
	if r == nil {
		return
	}

	r.mu.Lock()
	r.FS = fsys
	r.stubFS = nil
	r.SnapshotScan = false
	views := r.contextViews
	r.mu.Unlock()

	r.InvalidatePaths()

	for _, view := range views {
		view.EndBatchMode(fsys)
	}
}

// NewResolver is the resolver the settings describe, over idx. A batch run
// goes through [NewBatchResolver], which adds what only a run over files that
// do not change can have; the editor's live resolver adds its own (it tracks
// the files it is told about) and is the other caller. What the settings mean
// for resolution, including recognising a Lucee checkout, is decided here and
// so is the same in both.
func NewResolver(fsys vfs.FS, idx *index.Index, s *Settings) *Resolver {
	r := &Resolver{
		NativeEngine:          s.NativeEngine,
		FS:                    fsys,
		Index:                 idx,
		CallerInferenceLimits: s.CallerInferenceLimits,
		Resolvers:             s.Resolvers,
		Mappings:              s.Mappings,
		StartupFiles:          s.StartupFiles,
		BeanPaths:             s.BeanPaths,
		CustomTagPaths:        s.CustomTagPaths,
		ExpressionMappings:    s.ExpressionMappings,
		WorkspaceFolders:      s.WorkspaceFolders,
		ImplicitExtends:       s.ImplicitExtends,
		HelperScope:           s.HelperScope,
		WheelsPlugins:         s.WheelsPlugins,
		Stubs:                 s.Stubs,

		PropertyResolvers:        s.PropertyResolvers,
		ServicePropertyResolvers: s.ServicePropertyResolvers,
		InterpolateAllText:       s.InterpolateAllText,
	}

	r.commandTasks = commandBoxTasks(r)

	if r.NativeEngine == "" && detectsLucee(fsys, s.WorkspaceFolders) {
		r.NativeEngine = "lucee"
	}

	return r
}

// Settings is what the resolver was built from, for a tool that builds another
// run from it (the editor's export of the unresolved report). It carries the
// resolution settings only; what a parse takes is carried by the resolver too (see ParseFile).
func (r *Resolver) Settings() *Settings {
	return &Settings{
		NativeEngine:          r.NativeEngine,
		CallerInferenceLimits: r.CallerInferenceLimits,
		Resolvers:             r.Resolvers,
		Mappings:              r.Mappings,
		StartupFiles:          r.StartupFiles,
		ExpressionMappings:    r.ExpressionMappings,
		BeanPaths:             r.BeanPaths,
		CustomTagPaths:        r.CustomTagPaths,
		WorkspaceFolders:      r.WorkspaceFolders,
		ImplicitExtends:       r.ImplicitExtends,
		HelperScope:           r.HelperScope,
		WheelsPlugins:         r.WheelsPlugins,
		Stubs:                 r.Stubs,

		PropertyResolvers:        r.PropertyResolvers,
		ServicePropertyResolvers: r.ServicePropertyResolvers,
		InterpolateAllText:       r.InterpolateAllText,
	}
}

// detectsLucee reports whether every root is laid out as a Lucee checkout.
func detectsLucee(fsys vfs.FS, roots []string) bool {
	if len(roots) == 0 {
		return false
	}

	for _, root := range roots {
		if cfpath.AssumedProjectMappings(root, fsys.ReadFile)["admin"] == "" {
			return false
		}
	}

	return true
}

// LoadBeans gives the resolver's index the bean map for its workspace, so an
// injected property is typed the same way in a batch report as in the editor,
// and returns it. The namespaces are those each application root's
// Application.cfc declares (the first root to name one winning) under the
// configured beanPaths, which win over all of them. The editor's lazy load and
// every batch run go through it.
func (r *Resolver) LoadBeans(beanPaths map[string]string) map[string]string {
	appDirs := make([]string, 0, len(r.WorkspaceFolders))
	for _, root := range r.WorkspaceFolders {
		appDirs = append(appDirs, r.FindApplicationRoot(root))
	}

	// Set even when empty: a config change that removes every bean path must
	// clear the map the last one left.
	beans := cfpath.BuildBeanMap(cfpath.BeanPathsFor(beanPaths, appDirs), TrackDiscoveryFS(r.FS, r.Discovery))
	r.Index.SetBeans(beans)

	return beans
}

// ParseSpec says what a caller wants from a parse of a file; the resolver
// supplies how the workspace types it. This is the one way a file in a
// workspace is parsed: the editor's live parse, the unresolved scan, the code
// map, references and the dependency graph each assembled their own parser
// options from the resolver's lookups, field for field, and a lookup added to
// one was missing from the others.
type ParseSpec struct {
	// Logger receives the parse's timing and errors.
	Logger parser.Logger
	// FindCalls limits the call sites recorded to these function names.
	FindCalls []string
	// Calls extracts call sites; AllScopes extracts them from function bodies
	// too, which every report and graph wants and the editor's cache does not.
	Calls     bool
	AllScopes bool
	// Links extracts document links.
	Links bool
	// Shallow reads signatures and properties only, with no lookup: the cheap
	// pass an ordinary file's index entry needs.
	Shallow bool
	// ByResolversOnly types a call by the configured resolvers alone, and not
	// by what the called function declares it returns. A scan wants the
	// declared return (`getService("X")` returns any, so it is `$any`); a
	// dependency graph wants the component the resolver names.
	ByResolversOnly bool
}

// IndexSpec is what indexing a component asks of a parse: its own signatures and
// refs, typed by the configured rules but not by another file's declared
// returns (see IndexForBatch).
func IndexSpec() ParseSpec { return ParseSpec{ByResolversOnly: true} }

// DepsSpec is how a dependency graph reads a file: calls, typed by the configured
// resolvers and not by what the called function declares it returns. A scan
// types `getService("UserService")` as `$any`, because getService returns any;
// a graph wants the component the resolver names. `clif deps` and the editor's
// `clif.exportDeps` both read with it (the editor used the scan's parse, and
// drew `$any` where the command line drew the component).
func DepsSpec() ParseSpec { return ParseSpec{Calls: true, ByResolversOnly: true} }

// BatchSpec is what a run over every scope of every file asks of a parse.
func BatchSpec() ParseSpec { return ParseSpec{Calls: true, AllScopes: true} }

// ParseFile parses a file of this workspace as the workspace types it: its
// resolvers, mappings and rules, and the lookups that type an injected
// dependency or a function's return. file is a path.
func (r *Resolver) ParseFile(file, content string, spec ParseSpec) *parser.ParseResult {
	fileURI := cfpath.ToURI(file)

	if spec.Shallow {
		// The property resolvers are rules from the config, with no lookup:
		// a shallow parse types its properties' refs by them, as a full one does.
		return parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{Shallow: true, PropertyResolvers: r.PropertyResolvers})
	}

	po := &parser.ParseOptions{
		Logger:                   spec.Logger,
		Resolvers:                r.Resolvers,
		ResolverSet:              r.parseResolverSet(r.Resolvers),
		ExpressionMappings:       r.ExpressionMappings,
		ServicePropertyResolvers: r.ServicePropertyResolvers,
		PropertyResolvers:        r.PropertyResolvers,
		BeanLookup:               r.InjectionBeanLookup(file),
		PropertyBeanLookup:       r.InjectionPropertyLookup(file),
		SetterLookup:             r.SetterLookup(file),
		ConstructorLookup:        r.ConstructorLookup(file),
		InterpolateAllText:       r.InterpolateAllText,
		ExtractCalls:             spec.Calls,
		ScanAllScopes:            spec.AllScopes,
		ExtractLinks:             spec.Links,
		FindCalls:                spec.FindCalls,
		SharedAssignments:        func(text string) []parser.Assignment { return r.assignmentsIn(file, text) },
	}

	if !spec.ByResolversOnly {
		po.ImportPath = func(name string) string { return r.ComponentPath(name, filepath.Dir(file)) }
		po.FuncLookup = r.FuncLookup(filepath.Dir(file))
		po.BuiltinReturnLookup = r.BuiltinReturnLookupFor(file)
	}

	pr := parser.ParseWithOptions(fileURI, content, po)

	// The parse memoises the lookup for its own passes and hands the plain one
	// back, so a function parsed lazily later asks the resolver afresh.
	if po.FuncLookup != nil {
		pr.FuncLookup = po.FuncLookup
	}

	return pr
}

// parseResolverSet is resolvers, the slice the parse is about to be given,
// as every parse matches them, shared with the resolver's views: what each
// expression resolves to is the same in every file, and each parse used to
// build a set of its own and match the expressions it met afresh. It is
// rebuilt when the parse brings another slice: NewBatchResolver replaces
// Resolvers with the bean resolvers after BeanResolvers' own validation has
// parsed files, and a set built once before that served no later parse
// (2,058 on MasaCMS fell back). A set is kept per slice, so two resolvers
// with different slices (a view made before the list was replaced) cannot
// replace each other's set on every parse. It reads no field the caller did
// not, and takes no lock: it is asked once per parse.
func (r *Resolver) parseResolverSet(resolvers []parser.Resolver) *parser.ResolverSet {
	o := r.owner()
	key := resolverSetKey{n: len(resolvers)}

	if len(resolvers) > 0 {
		key.first = &resolvers[0]
	}

	if held, ok := o.resolverSets.Load(key); ok {
		set, _ := held.(*parser.ResolverSet)

		return set
	}

	held, _ := o.resolverSets.LoadOrStore(key, parser.BuildResolverSet(resolvers))
	set, _ := held.(*parser.ResolverSet)

	return set
}

// resolverSetKey names a slice of resolvers by where it starts and its
// length, which is what ResolverSet.Serves compares.
type resolverSetKey struct {
	first *parser.Resolver
	n     int
}

// IndexForBatch indexes one file the way every batch run must: a template only
// records its includes (a page that includes a helper can call what the helper
// declares), and a component is parsed as [Resolver.ParseFile] parses it, so
// what it returns and what its injected properties hold are typed as the scan
// will type them. It returns a template's include paths.
func (r *Resolver) IndexForBatch(f, content string) (includes []string) {
	r.IndexCallerFile(f, content)

	// The custom tag calls are read only where an argument is inferred from
	// them, and recorded by the same walk as the includes.
	tags := len(r.InferArgsFiles) > 0 && mayCallCustomTag(content)

	if !cfpath.IsCFCFile(f) {
		// One parse reading the file's references alone, read as text with
		// no name (parser.IncludeSites), serves both.
		var refs *parser.ParseResult
		if tags || parser.IndexFold(content, "include") >= 0 {
			refs = parser.ParseWithOptions("", content, &parser.ParseOptions{FileRefsOnly: true, ExtractLinks: tags})
			includes = refs.Includes()
		}

		r.recordTagCalls(f, content, refs)
		r.Index.SetIncludes(cfpath.ToURI(f), includes)

		return includes
	}

	// The same parse as every other, typing a call by the configured resolvers
	// and not by what another file's function declares it returns: indexing runs
	// in parallel, and a return read from a file not yet indexed would make the
	// index depend on which worker got there first.
	spec := IndexSpec()
	spec.Links = tags
	pr := r.ParseFile(f, content, spec)
	r.recordTagCalls(f, content, pr)
	r.Index.IndexParsed(cfpath.ToURI(f), content, pr)

	return nil
}

// IndexFiles indexes every file for a batch run, in parallel: each is read and
// parsed on its own, and what a parse looks up (the bean map and the DI
// policies) is settled before the first starts. Serially this was most of a
// scan's wall time on a large workspace.
//
// A file that cannot be read, or is binary, is skipped. visit, when given, is
// called from the workers with each indexed file's content and, for a template,
// its include paths; it must be safe to call concurrently.
func (r *Resolver) IndexFiles(files []string, visit func(f, content string, includes []string)) {
	IndexFilesUnder(files, func(string) *Resolver { return r }, visit)
}

// IndexFilesUnder is IndexFiles with each file indexed by the resolver under
// returns for it, in one pool. A workspace of several configs indexed one
// config's files after another's, so every group waited on its slowest file
// before the next began: on acmeweb's eleven configs that was a second of a
// six-second scan. under is called from the workers and must be safe to call
// concurrently.
//
// A panic on one file is recovered (forEachFile) and the file is left out of
// the index: the editor's export runs this inside the language server, which
// a panic on a worker goroutine would take down.
func IndexFilesUnder(files []string, under func(file string) *Resolver, visit func(f, content string, includes []string)) {
	forEachFile(files, func(_ int, f string) {
		r := under(f)

		content, err := vfs.ReadString(r.FS, f)
		if err != nil {
			return
		}

		content, isText := cfpath.AsTextString(content)
		if !isText {
			return
		}

		includes := r.IndexForBatch(f, content)

		if visit != nil {
			visit(f, content, includes)
		}
	})
}
