package resolve

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/uri"
)

// includeGraph is every static cfinclude in the index, resolved to files, in
// both directions. Keys and values are pathKey spellings; paths holds each
// key's real spelling, since the filesystem and the index need that one.
type includeGraph struct {
	gen uint64
	fwd map[string][]string // includer -> files it includes

	// tagCalls says whether the graph read custom tags' callers, see
	// attributeIncludeTargets.
	tagCalls bool

	rev   map[string][]string // included file -> files that include it
	paths map[string]string

	// scopes caches includeScope per starting file for this generation. The
	// graph is shared by every caller of the resolver, so it has a lock.
	mu     sync.Mutex
	scopes map[string][]string

	// declared is the set of function names the included templates declare,
	// built once, on first use (templateDeclares): every scan worker asks at
	// once, and each built its own copy when the build was not shared.
	declaredOnce sync.Once
	declared     map[string]bool
}

// pathKey is the spelling a file is compared under: cleaned and lowercased,
// because CFML paths are case-insensitive wherever an Acme-style workspace runs.
func pathKey(p string) string {
	return strings.ToLower(filepath.Clean(p))
}

// IncludePath resolves a cfinclude template path written in fromFile to a file
// that exists, or "" when it names none. The order is go-to-definition's: the
// including file's directory, the Application.cfc root, a mapping named by the
// first segment, then each workspace folder, then a workspace folder named
// by the first segment.
func (r *Resolver) IncludePath(raw, fromFile string) string {
	raw = strings.TrimSpace(raw)
	if rooted, ok := parser.RootVariablePath(raw); ok {
		raw = rooted
	}

	if raw == "" || strings.Contains(raw, "#") || strings.Contains(raw, "://") {
		return ""
	}

	baseDir := filepath.Dir(fromFile)
	key := raw + "\t" + baseDir

	r.mu.RLock()
	p, ok := r.includeCache[key]
	r.mu.RUnlock()

	if ok {
		return p
	}

	p = r.includePathUncached(raw, baseDir)

	r.mu.Lock()
	if r.includeCache == nil {
		r.includeCache = map[string]string{}
	}

	r.includeCache[key] = p
	r.mu.Unlock()

	return p
}

// includePathUncached stats each candidate in turn. It depends only on the
// path and the including file's directory, and a scan asks it for the same
// include once per lookup through it, which made it a quarter of the CPU of
// an unresolved scan; IncludePath memoises it beside resolveCache, and
// InvalidatePaths drops both.
func (r *Resolver) includePathUncached(raw, baseDir string) string {
	rel := filepath.FromSlash(raw)

	candidates := []string{filepath.Join(baseDir, rel)}

	if appDir := r.FindApplicationRoot(baseDir); appDir != "" {
		candidates = append(candidates, filepath.Join(appDir, rel))
	}

	trimmed := strings.TrimPrefix(raw, "/")
	if seg, rest, ok := strings.Cut(trimmed, "/"); ok && seg != "" {
		for key, dir := range r.EffectiveMappings(baseDir) {
			if strings.EqualFold(strings.Trim(key, "/"), seg) {
				candidates = append(candidates, filepath.Join(dir, filepath.FromSlash(rest)))
			}
		}

		// A first segment naming the package a box.json above says this is,
		// as slugRoot reads a dot-path: coldbox-platform includes
		// "/coldbox/system/exceptions/BugReport-Public.cfm" from its own
		// system/Bootstrap.cfc, a mapping only an installed copy has.
		if root, _ := r.slugRoot(seg+".x", baseDir); root != "" {
			candidates = append(candidates, filepath.Join(root, filepath.FromSlash(rest)))
		}
	}

	for _, root := range r.WorkspaceFolders {
		candidates = append(candidates, filepath.Join(root, filepath.FromSlash(trimmed)))
	}

	// Last, a first segment naming a workspace folder: see inFolderNamed.
	candidates = append(candidates, cfpath.InFolderNamed(r.WorkspaceFolders, trimmed)...)

	for _, c := range candidates {
		if info, err := r.fs().Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}

	return ""
}

// IncludeTargets is the files raw names from fromFile: IncludePath's one, or
// for a directory listing's glob (parser.directoryIncludes, `sub/*.cfm`) every
// template in that directory beside fromFile, in name order.
func (r *Resolver) IncludeTargets(raw, fromFile string) []string {
	if attr, ok := parser.AttributeInclude(raw); ok {
		return r.attributeIncludeTargets(attr, fromFile)
	}

	if name, ok := parser.ComputedPrefixTemplate(raw); ok {
		return r.templatesNamed(name)
	}

	dir, pattern, glob := strings.Cut(raw, "/*")
	if !glob {
		if target := r.IncludePath(raw, fromFile); target != "" {
			return []string{target}
		}

		return nil
	}

	if pattern != ".cfm" || strings.ContainsAny(dir, "*#") {
		return nil
	}

	listed := filepath.Join(filepath.Dir(fromFile), filepath.FromSlash(dir))

	entries, err := r.fs().ReadDir(listed)
	if err != nil {
		return nil
	}

	var out []string

	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".cfm") {
			out = append(out, filepath.Join(listed, entry.Name()))
		}
	}

	slices.Sort(out)

	return out
}

// includes returns the include graph for the index as it now stands, building
// it again only when the index's include generation has moved.
func (r *Resolver) includes() *includeGraph {
	if r.Index == nil {
		return nil
	}

	gen := r.Index.IncludeGeneration()

	r.mu.RLock()
	g := r.incGraph
	r.mu.RUnlock()

	// A custom tag's `#attributes.file#` include is read from the tag's
	// callers, which only a batch scan lists, so a graph built before the
	// list was set is built again once it is.
	tagCalls := len(r.owner().InferArgsFiles) > 0
	if g != nil && g.gen == gen && g.tagCalls == tagCalls {
		return g
	}

	type entry struct {
		file  string
		paths []string
	}

	var entries []entry

	gen = r.Index.ForEachInclude(func(fileURI uri.URI, paths []string) {
		entries = append(entries, entry{file: cfpath.FromURI(string(fileURI)), paths: paths})
	})

	// ForEachInclude walks a map, so sort entries before building the graph;
	// g.rev and g.paths then stay in deterministic order across runs.
	slices.SortFunc(entries, func(a, b entry) int {
		return strings.Compare(pathKey(a.file), pathKey(b.file))
	})

	g = &includeGraph{
		gen:      gen,
		tagCalls: tagCalls,
		fwd:      make(map[string][]string, len(entries)),
		rev:      make(map[string][]string),
		paths:    make(map[string]string),
		scopes:   make(map[string][]string),
	}

	for _, e := range entries {
		from := pathKey(e.file)
		g.paths[from] = e.file

		for _, raw := range e.paths {
			for _, target := range r.IncludeTargets(raw, e.file) {
				to := pathKey(target)
				g.paths[to] = target
				g.fwd[from] = append(g.fwd[from], to)
				g.rev[to] = append(g.rev[to], from)
			}
		}
	}

	r.mu.Lock()
	r.incGraph = g
	r.mu.Unlock()

	return g
}

// includeScope lists the files whose functions a bare call written in file can
// reach through cfinclude, file itself excluded: every file that includes it,
// transitively, and everything each of those — and file — includes,
// transitively. An included file runs in its includer's variables scope, so a
// function any of them declares is callable unqualified from all of them; a
// template included into api.cfc beside forty others can call what api.cfc
// declares and what any sibling declares.
//
// A file several components include resolves against all of them. That is
// lenient where only one includer is in play at runtime, and it is the only
// static answer: which includer ran is not in the source.
func (g *includeGraph) includeScope(file string) []string {
	start := pathKey(file)

	g.mu.Lock()
	s, ok := g.scopes[start]
	g.mu.Unlock()

	if ok {
		return s
	}

	roots := map[string]bool{start: true}
	queue := []string{start}

	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]

		for _, up := range g.rev[k] {
			if !roots[up] {
				roots[up] = true
				queue = append(queue, up)
			}
		}
	}

	seen := make(map[string]bool, len(roots))

	var walk func(k string)

	walk = func(k string) {
		if seen[k] {
			return
		}

		seen[k] = true

		for _, down := range g.fwd[k] {
			walk(down)
		}
	}

	for k := range roots {
		walk(k)
	}

	delete(seen, start)

	scope := make([]string, 0, len(seen))
	for k := range seen {
		scope = append(scope, g.paths[k])
	}

	slices.Sort(scope)

	g.mu.Lock()
	g.scopes[start] = scope
	g.mu.Unlock()

	return scope
}

// findThroughIncludes is canResolveCall's include step, for a bare or this.
// call that neither the calling file nor its extends chain answered. It looks
// for funcName among the files includeScope names for the calling file, and in
// the extends chain of any component among them, and returns the definition
// and the file that led to it.
func (r *Resolver) findThroughIncludes(pr *parser.ParseResult, funcName string) (*parser.FunctionDef, string) {
	if pr == nil || pr.URI == "" {
		return nil, ""
	}

	file := cfpath.FromURI(string(pr.URI))

	if g := r.includes(); g != nil {
		for _, p := range g.includeScope(file) {
			if def := r.scopeFunc(p, funcName); def != nil {
				return def, p
			}
		}
	}

	// A framework's helper templates are included by the framework rather
	// than by the file, which is the only difference that matters here.
	return r.findThroughHelpers(file, funcName)
}

// scopeFunc is funcName as p declares it, for p in an include scope. A
// template has no extends chain and what it includes is in the scope itself,
// so only its own functions are read; a component is looked up whole. A
// dispatcher that includes every page beside it puts a hundred templates in
// each page's scope, and the whole lookup for each was ten times the cost of
// the scan's include step.
func (r *Resolver) scopeFunc(p, funcName string) *parser.FunctionDef {
	if !strings.EqualFold(filepath.Ext(p), ".cfm") && !strings.EqualFold(filepath.Ext(p), ".cfml") {
		return r.LookupFuncWithExtends(p, funcName)
	}

	for _, def := range r.EnsureIndexed(p) {
		if strings.EqualFold(def.Name, funcName) {
			return def
		}
	}

	return nil
}

// templateDeclares reports whether a template that something includes declares
// a function called name. A bare call no file or chain answers may be to such a
// function: Masa defines parseXML in backport/lucee.cfm, which the application
// includes, and its components call it. Which scope an include lands in is a
// runtime fact, so this says only that the function exists in included code.
func (r *Resolver) templateDeclares(name string) bool {
	g := r.includes()
	if g == nil {
		return false
	}

	g.declaredOnce.Do(func() {
		declared := map[string]bool{}

		for key := range g.rev {
			p := g.paths[key]
			if p == "" {
				continue
			}

			if ext := strings.ToLower(filepath.Ext(p)); ext != ".cfm" && ext != ".cfml" {
				continue
			}

			// The index holds a template by the component-only spec, which
			// reads none of its functions, so they are read here: from the
			// parse's own function spans, the names the scan's parse lists
			// (1,063 templates across the corpora give the same set), not
			// from a second full parse of every template the scan parses
			// again.
			text, err := r.readText(p)
			if err != nil {
				continue
			}

			spans := r.functionSpansIn(p, text)
			for i := range spans {
				declared[strings.ToLower(spans[i].Name)] = true
			}
		}

		g.declared = declared
	})

	return g.declared[strings.ToLower(name)]
}

// maxNamedTemplates is how many templates may answer to one computed include's
// file name before the include is left unread: a name two or three files share
// is a choice the application makes at run time, a dozen is no answer.
const maxNamedTemplates = 3

// templatesNamed is the workspace's templates with this file name, when there
// are few enough to be the one the include means. The listing is one walk per
// resolver and index generation, made only when such an include exists.
func (r *Resolver) templatesNamed(name string) []string {
	o := r.owner()

	// The file system is read before the lock: fs takes the resolver's own
	// lock, and when o is r that is this one, which a sync.RWMutex does not let
	// its holder take again.
	fsys := r.fs()

	o.mu.Lock()
	defer o.mu.Unlock()

	if o.templateNames == nil {
		o.templateNames = map[string][]string{}

		for _, f := range cfpath.CollectCFML(fsys, r.WorkspaceFolders) {
			if strings.EqualFold(filepath.Ext(f), ".cfm") {
				key := strings.ToLower(filepath.Base(f))
				o.templateNames[key] = append(o.templateNames[key], f)
			}
		}
	}

	found := o.templateNames[strings.ToLower(name)]

	if len(found) == 0 || len(found) > maxNamedTemplates {
		return nil
	}

	return slices.Clone(found)
}

// IncludersOf lists the files that include file directly, as the index's
// include lists name them (nil when nothing indexed includes it). A template
// runs in its includer's variables scope, so the lint rules ask it which
// names a template may read without setting.
func (r *Resolver) IncludersOf(file string) []string {
	g := r.includes()
	if g == nil {
		return nil
	}

	keys := g.rev[pathKey(file)]
	out := make([]string, 0, len(keys))

	for _, k := range keys {
		if p := g.paths[k]; p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}

	return out
}

// TemplateUse is one template a file runs, and the 0-based line that runs it.
type TemplateUse struct {
	File string
	Line uint32
}

// TemplatesUsed is the CFML templates pr, the parse of file, runs: those its
// include statements name, and those its custom tags and cfmodules do. The code
// map and the dependency graph both draw them.
func (r *Resolver) TemplatesUsed(pr *parser.ParseResult, file string) []TemplateUse {
	var out []TemplateUse

	add := func(line uint32, target string) {
		if target != "" && cfpath.IsCFMLFile(target) {
			out = append(out, TemplateUse{File: target, Line: line})
		}
	}

	if sites := pr.IncludeSites(); len(sites) > 0 {
		lines := parser.NewLineTable(pr.Content)

		for i := range sites {
			line := conv.Uint32(lines.LineOf(sites[i].Offset))
			for _, target := range r.IncludeTargets(sites[i].Path, file) {
				add(line, target)
			}
		}
	}

	tags := pr.CustomTagCalls(r.CustomTagPrefixes())
	for i := range tags {
		add(conv.Uint32(tags[i].Line), r.CustomTagTemplate(&tags[i], file))
	}

	return out
}
