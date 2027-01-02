// Package path resolves CFML component dot-paths to filesystem paths.
package path

import (
	"errors"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// DefaultFS is the filesystem used by this package. Override for testing or WASM.
var DefaultFS vfs.FS = vfs.OS{}

var (
	appMappingsCache   = make(map[string]map[string]string)
	appMappingsCacheMu sync.RWMutex

	// probeReads is what probeRead has read, by path.
	probeReads sync.Map

	// appFacts is what the mapping walk read from each Application file and
	// include it met, kept while the file holds the same text.
	appFacts parser.MappingFacts
)

type probeResult struct {
	text string
	err  error
}

// WasProbed reports whether the mapping walk has read, or tried to read, this
// file. What it found, a missing file included, is kept until
// InvalidateAppMappingsCache, and survives a resolver that is dropped: a marker
// that changes after it was probed is a reason to clear it.
func WasProbed(file string) bool {
	_, ok := probeReads.Load(filepath.Clean(file))

	return ok
}

// probeRead is DefaultFS.ReadFile, remembered until
// InvalidateAppMappingsCache, as the mappings read through it are. Working
// out an application's mappings walks every directory above it and reads a
// dozen framework marker files in each, twice (bootstrapMappings, directly
// and for the parent lookup), and the applications of one workspace share
// those directories: 30% of a batch scan of Lucee's 379 applications was
// opening the same missing files again.
func probeRead(path string) ([]byte, error) {
	if held, ok := probeReads.Load(path); ok {
		r, _ := held.(probeResult)

		return []byte(r.text), r.err
	}

	data, err := DefaultFS.ReadFile(path)
	probeReads.Store(path, probeResult{text: string(data), err: err})

	return data, err
}

// readApplicationFile reads Application.cfc or Application.cfm from appDir.
func readApplicationFile(appDir string) []byte {
	for _, name := range []string{"Application.cfc", "Application.cfm"} {
		data, err := DefaultFS.ReadFile(filepath.Join(appDir, name))
		if err == nil {
			return data
		}
	}

	return nil
}

// LoadAppMappingsWithInitial resolves parent constructors from frozen server
// and editor mappings. The cache key includes these bootstrap inputs, so two
// callers with different explicit mappings cannot share inherited facts.
func LoadAppMappingsWithInitial(appDir string, initial map[string]string) map[string]string {
	cacheKey := appCacheKey(appDir, initial)

	appMappingsCacheMu.RLock()

	if m, ok := appMappingsCache[cacheKey]; ok {
		appMappingsCacheMu.RUnlock()

		return m
	}

	appMappingsCacheMu.RUnlock()

	m := bootstrapMappings(appDir, initial, probeRead)

	app := applicationSources(filepath.Join(appDir, "Application.cfc"), initial, probeRead)

	var tags []string

	for _, name := range []string{"Application.cfc", "Application.cfm"} {
		file := filepath.Join(appDir, name)
		if _, err := DefaultFS.Stat(file); err != nil {
			continue
		}

		if name != "Application.cfc" {
			app = applicationSources(file, initial, probeRead)
		}

		mergeMappingsFold(m, app.Mappings)
		tags = app.CustomTagPaths

		break
	}

	// The custom tag paths came from the same walk, and are kept with the
	// mappings under the same lock: a mapping held means its paths are too.
	appMappingsCacheMu.Lock()
	appMappingsCache[cacheKey] = m
	appTagPathsCache[cacheKey] = tags
	appMappingsCacheMu.Unlock()

	return m
}

// appCacheKey is appDir with the initial mappings, in a stable order: the
// answers for an application depend on both.
func appCacheKey(appDir string, initial map[string]string) string {
	keys := make([]string, 0, len(initial))
	for key := range initial {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	var b strings.Builder

	b.WriteString(appDir)

	for _, key := range keys {
		b.WriteString("\x00" + key + "\x00" + initial[key])
	}

	return b.String()
}

// ApplicationMappingSources uses only server/editor configuration to bootstrap
// ancestry. Reads include missing physical parent candidates for invalidation.
func ApplicationMappingSources(file string, initial map[string]string, read func(string) ([]byte, error)) map[string]string {
	return applicationSources(file, initial, read).Mappings
}

func applicationSources(file string, initial map[string]string, read func(string) ([]byte, error)) parser.AppSources {
	bootstrap, parent := ApplicationParentLookup(filepath.Dir(file), initial, read)

	return parser.ApplicationSourcesWith(file, bootstrap, read, parent, &appFacts)
}

// ApplicationParentLookup freezes the inputs used to resolve application
// ancestry before constructor mappings are available.
func ApplicationParentLookup(appDir string, initial map[string]string, read func(string) ([]byte, error)) (map[string]string, func(string, string) string) {
	bootstrap := bootstrapMappings(appDir, initial, read)
	for key, value := range initial {
		for existing := range bootstrap {
			if strings.EqualFold(existing, key) {
				delete(bootstrap, existing)
			}
		}

		bootstrap[key] = value
	}

	return bootstrap, func(name, dir string) string {
		if IsRelativeComponentPath(name) {
			candidate := strings.ReplaceAll(name, "\\", "/")
			if !strings.HasSuffix(strings.ToLower(candidate), ".cfc") {
				candidate += ".cfc"
			}

			_, _ = read(filepath.Join(dir, filepath.FromSlash(candidate)))

			return ResolvePath(name, dir, nil)
		}

		_, _ = read(filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(name, ".", "/"))+".cfc"))
		for key, root := range bootstrap {
			prefix := strings.ReplaceAll(strings.Trim(key, "/"), "/", ".")
			if prefix == "" || len(name) > len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) && name[len(prefix)] == '.' {
				rest := name
				if prefix != "" {
					rest = name[len(prefix)+1:]
				}

				_, _ = read(filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(rest, ".", "/"))+".cfc"))
			}
		}

		return ResolvePath(name, dir, bootstrap)
	}
}

// InvalidateAppMappingsCache clears the cached Application.cfc mappings.
func InvalidateAppMappingsCache() {
	appMappingsCacheMu.Lock()
	appMappingsCache = make(map[string]map[string]string)
	appTagPathsCache = make(map[string][]string)
	appMappingsCacheMu.Unlock()
	serverFactsCache.Clear()
	probeReads.Clear()
	appFacts.Clear()
	assumedSourceMemo.Clear()
}

// LoadAppBeanPaths returns cached Application.cfc bean paths for appDir.
func LoadAppBeanPaths(appDir string) map[string]string {
	appMappingsCacheMu.RLock()

	key := appDir + "|beans"
	if m, ok := appMappingsCache[key]; ok {
		appMappingsCacheMu.RUnlock()

		return m
	}

	appMappingsCacheMu.RUnlock()

	content := readApplicationFile(appDir)
	if content == nil {
		return nil
	}

	m := parser.ParseAppBeanPaths(string(content), appDir)

	appMappingsCacheMu.Lock()
	appMappingsCache[key] = m
	appMappingsCacheMu.Unlock()

	return m
}

// ResolvePath resolves a CFML dot-path (e.g. "models.User") to an absolute
// .cfc file path. It checks mappings first (matching the first segment, case-insensitively),
// then falls back to resolving relative to baseDir. CFML component paths are conventionally
// case-insensitive, so every path segment is matched without regard to case. Returns empty
// string if not found.
func ResolvePath(dotPath string, baseDir string, mappings map[string]string) string {
	return ResolvePathCached(dotPath, baseDir, mappings, nil)
}

// ResolvePathCached is ResolvePath with a DirCache. A nil cache lists every
// directory afresh, which is what ResolvePath does.
func ResolvePathCached(dotPath string, baseDir string, mappings map[string]string, cache *DirCache) string {
	if IsRelativeComponentPath(dotPath) {
		return resolveRelativeComponentPath(dotPath, baseDir, cache)
	}
	// Normalize CF slash-paths (e.g. /acmeweb/packages/foo) to dot-paths
	if strings.Contains(dotPath, "/") {
		dotPath = strings.TrimPrefix(dotPath, "/")
		dotPath = strings.ReplaceAll(dotPath, "/", ".")
	}

	if abs := resolveNestedMapping(dotPath, mappings, cache); abs != "" {
		return abs
	}

	parts := strings.SplitN(dotPath, ".", 2)
	if mappings != nil {
		if mapped, ok := lookupFold(mappings, parts[0]); ok {
			var segments []string
			if len(parts) == 2 {
				segments = strings.Split(parts[1], ".")
			} else {
				segments = []string{parts[0]}
			}

			segments[len(segments)-1] += ".cfc"

			if abs := resolveSegmentsCached(mapped, segments, cache); abs != "" {
				return abs
			}
		}
	}

	segments := strings.Split(dotPath, ".")
	segments[len(segments)-1] += ".cfc"

	if abs := resolveSegmentsCached(baseDir, segments, cache); abs != "" {
		return abs
	}

	// The empty key represents a configured "/" default. Named mappings and
	// components beside the caller retain precedence.
	if root, ok := lookupFold(mappings, ""); ok && root != "" {
		return resolveSegmentsCached(root, segments, cache)
	}

	return ""
}

// IsRelativeComponentPath distinguishes an explicit declaring-relative path
// from a mapped slash path or dotted component name. Its dots are navigation
// or filename characters, rather than package separators.
func IsRelativeComponentPath(component string) bool {
	component = strings.ReplaceAll(component, "\\", "/")

	return strings.HasPrefix(component, "./") || strings.HasPrefix(component, "../")
}

func resolveRelativeComponentPath(component, baseDir string, cache *DirCache) string {
	component = strings.ReplaceAll(component, "\\", "/")
	if strings.ContainsAny(component, "#\x00") || strings.HasSuffix(component, "/") {
		return ""
	}

	segments := strings.Split(component, "/")

	last := len(segments) - 1
	if !strings.HasSuffix(strings.ToLower(segments[last]), ".cfc") {
		segments[last] += ".cfc"
	}

	dir := baseDir

	for _, segment := range segments {
		switch segment {
		case ".":
		case "..":
			dir = filepath.Dir(dir)
		default:
			if segment == "" {
				return ""
			}

			dir = resolveSegmentsCached(dir, []string{segment}, cache)
			if dir == "" {
				return ""
			}
		}
	}

	if info, err := DefaultFS.Stat(dir); err == nil && !info.IsDir() {
		return dir
	}

	return ""
}

// InFolderNamed returns where rel lands when its first segment names one of
// roots: the rest of rel joined onto each root whose base name is that segment,
// case-insensitively. rel is a slash path, with or without a leading slash
// ("/acmeweb/includes/x.cfm"). It returns nothing when rel has one segment.
//
// It is the path form of the rule behind Resolver's folder-named fallback: a
// workspace folder called acmeweb stands for a mapping of "acmeweb" onto
// itself, so a project whose mappings only ever named its own folders needs
// none. Callers try it last, after every configured and relative lookup, so it
// only answers a path nothing else did.
func InFolderNamed(roots []string, rel string) []string {
	seg, rest, ok := strings.Cut(strings.TrimPrefix(filepath.ToSlash(rel), "/"), "/")
	if !ok || seg == "" || rest == "" {
		return nil
	}

	var out []string

	for _, root := range roots {
		if strings.EqualFold(filepath.Base(root), seg) {
			out = append(out, filepath.Join(root, filepath.FromSlash(rest)))
		}
	}

	return out
}

// lookupFold returns the value for the first key in m that matches key
// case-insensitively, and whether one was found.
// resolveNestedMapping resolves dotPath through a mapping whose name has more
// than one segment — `this.mappings[ "/modules/wheels" ]` beside
// `this.mappings[ "/modules" ]` — which the first-segment lookup below cannot
// see. The engine takes the longest mapping that prefixes the path, so the
// candidates are tried longest first; a path none of them holds falls through
// to the single-segment lookup.
func resolveNestedMapping(dotPath string, mappings map[string]string, cache *DirCache) string {
	var keys []string

	for k := range mappings {
		if norm := nestedMappingKey(k); norm != "" && len(dotPath) > len(norm) &&
			dotPath[len(norm)] == '.' && strings.EqualFold(dotPath[:len(norm)], norm) {
			keys = append(keys, k)
		}
	}

	slices.SortFunc(keys, func(a, b string) int {
		if d := len(nestedMappingKey(b)) - len(nestedMappingKey(a)); d != 0 {
			return d
		}

		return strings.Compare(a, b)
	})

	for _, k := range keys {
		segments := strings.Split(dotPath[len(nestedMappingKey(k))+1:], ".")
		segments[len(segments)-1] += ".cfc"

		if abs := resolveSegmentsCached(mappings[k], segments, cache); abs != "" {
			return abs
		}
	}

	return ""
}

// nestedMappingKey is a mapping name with more than one segment spelled as a
// dot-path prefix (`modules/wheels` → `modules.wheels`), or "" for a
// single-segment one, which the first-segment lookup already answers.
func nestedMappingKey(k string) string {
	k = strings.ReplaceAll(strings.Trim(k, "/"), "/", ".")
	if !strings.Contains(k, ".") {
		return ""
	}

	return k
}

func lookupFold(m map[string]string, key string) (string, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}

	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}

	return "", false
}

// DirCache remembers the names in a directory, so resolving a family of
// dot-paths lists each of their shared parents once instead of once per path.
//
// The listing above is per path *segment*, so resolving
// app.packages.core.mod1.A, .mod1.B and .mod2.C lists app, packages and core
// again for every one of them. Measured over 1,000 components under a shared
// four-segment prefix: 5,000 ReadDir calls and 68,000 entries walked, against
// 44 and 1,043 with this. 31.7ms against 1.2ms.
//
// It holds names rather than fs.DirEntry values because names are all
// resolveSegments reads, and a name is a string where a DirEntry is an
// interface over a stat result.
//
// The cache belongs to a resolve.Resolver rather than to this package. That is
// what gives it the right lifetime for nothing: the Resolver is already dropped
// wherever the server decides a path answer may have gone stale — a save, a
// watched-file change, a reindex — and dropping it drops this with it. A
// package-level cache would need that plumbing built again, would be shared
// between daemon sessions, and would quietly serve one test's filesystem to the
// next, since DefaultFS is swappable.
type DirCache struct {
	mu    sync.RWMutex
	names map[string][]string

	// recent holds every listing read for MissTTL, misses included: one
	// parse asks the same directories again and again, and a lookup that
	// failed in a directory listed it each time — 491 listings, a quarter of
	// opening a 22,000-line component in the editor. keep's reason for not
	// remembering a miss is a component written later, which this denies
	// for at most MissTTL.
	recent map[string]recentListing

	// keepAll keeps every listing read, misses included: right only where
	// nothing is written while the cache lives (a batch scan).
	keepAll bool
}

type recentListing struct {
	names []string
	at    time.Time
}

// MissTTL is how long a listing a lookup did not find its segment in is
// trusted. A variable so tests elsewhere can shorten it.
var MissTTL = time.Second

// NewDirCache returns an empty cache.
func NewDirCache() *DirCache { return &DirCache{} }

// NewSnapshotDirCache returns an empty cache for a run over files that do not
// change while it lasts, which keeps every listing it reads, so a directory a
// lookup failed in is not listed again. keep's reason for leaving those out
// is a component written while the cache lives, which a batch scan has not.
// Re-listing them was 0.85 GB of an acmeweb scan's allocation.
func NewSnapshotDirCache() *DirCache { return &DirCache{keepAll: true} }

// namesIn returns the entry names in dir and whether they came from the cache.
// It does not populate it — see keep.
func (c *DirCache) namesIn(dir string) (names []string, cached bool, err error) {
	if c != nil {
		c.mu.RLock()
		names, cached = c.names[dir]
		c.mu.RUnlock()

		if cached {
			return names, true, nil
		}
	}

	if c != nil {
		c.mu.RLock()
		r, ok := c.recent[dir]
		c.mu.RUnlock()

		if ok && time.Since(r.at) < MissTTL {
			return r.names, false, nil
		}
	}

	names, err = readDirNames(dir)
	if c != nil && c.keepAll && err == nil {
		c.keep(dir, names)

		return names, true, nil
	}

	if c != nil && err == nil {
		c.mu.Lock()
		if c.recent == nil || len(c.recent) >= 4096 {
			c.recent = map[string]recentListing{}
		}

		c.recent[dir] = recentListing{names: names, at: time.Now()}
		c.mu.Unlock()
	}

	return names, false, err
}

// keep records a directory's listing, and is called only where the segment
// being looked for was found in it.
//
// Caching a listing that did not hold what was wanted is what makes a cache
// wrong rather than merely stale: those are exactly the directories a newly
// written component appears in, and remembering "not here" would go on denying
// it for the resolver's life — including for sibling components that were never
// looked up. A directory a lookup walked *through* is a directory that exists
// and is being used; one it failed in gets listed again next time. The win is
// in the shared prefixes, and those are all hits.
func (c *DirCache) keep(dir string, names []string) {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.names == nil {
		c.names = make(map[string][]string)
	}

	c.names[dir] = names
}

func readDirNames(dir string) ([]string, error) {
	entries, err := DefaultFS.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}

	return names, nil
}

// resolveSegmentsCached walks from baseDir through each path segment (the last segment being the
// filename, already suffixed with .cfc), returning the real, case-correct absolute path if
// found, or "" if any segment is missing.
//
// Each segment is resolved via a directory listing rather than a direct Stat: on a
// case-insensitive filesystem (APFS, NTFS default), Stat succeeds for any case variant of an
// existing name, which would silently accept whatever case the dot-path happened to use
// instead of the real on-disk case. Listing the directory and matching entries — exact case
// first, then case-insensitively — is the only way to recover the true name on every platform.
func resolveSegmentsCached(baseDir string, segments []string, cache *DirCache) string {
	dir := baseDir

	for _, seg := range segments {
		names, cached, err := cache.namesIn(dir)
		if err != nil {
			return ""
		}

		found := ""

		for _, name := range names {
			if name == seg {
				found = name

				break
			}
		}

		if found == "" {
			for _, name := range names {
				if strings.EqualFold(name, seg) {
					found = name

					break
				}
			}
		}

		if found == "" {
			return ""
		}

		if !cached {
			cache.keep(dir, names)
		}

		dir = filepath.Join(dir, found)
	}

	return dir
}

// FindFold returns the real path of rel, a slash path below root, whatever the
// case its folders and name are in, or "" when there is none.
func FindFold(root, rel string, cache *DirCache) string {
	return resolveSegmentsCached(root, strings.Split(rel, "/"), cache)
}

// matchGlobSuffix reports whether the trailing segments of path match the
// segment pattern suffix — the part of a glob that follows "**".
//
// Both callers used to match suffix against filepath.Base(path) alone, which
// works for the common "**/*.cfc" and silently matches nothing the moment the
// suffix has more than one segment: "src/**/models/*.cfc" compares
// "models/*.cfc" against "User.cfc" and never fires, so a workspaceIndexGlobs
// entry written that way indexes no files and reports no error.
//
// filepath.Match is applied per segment, so a "*" still does not cross a
// separator; it is only the "**" that spans depth.
//
// Both are slash-separated (filepath.ToSlash), as a glob is written with
// either separator on Windows and a path there holds backslashes.
func matchGlobSuffix(suffix, path string) bool {
	want := strings.Split(suffix, "/")
	got := strings.Split(path, "/")

	if len(got) < len(want) {
		return false
	}

	got = got[len(got)-len(want):]

	for i, w := range want {
		if matched, _ := pathpkg.Match(w, got[i]); !matched {
			return false
		}
	}

	return true
}

// mergeMappingsFold copies src into dst, replacing any existing entry whose
// key matches case-insensitively.
func mergeMappingsFold(dst, src map[string]string) {
	for k, v := range src {
		for existing := range dst {
			if strings.EqualFold(existing, k) && existing != k {
				delete(dst, existing)
			}
		}

		dst[k] = v
	}
}

// ExpandGlob expands a glob pattern, supporting ** for recursive matching.
func ExpandGlob(pattern string) []string {
	if !strings.Contains(pattern, "**") {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil
		}

		return matches
	}

	before, after, _ := strings.Cut(filepath.ToSlash(pattern), "**")
	base := filepath.Clean(filepath.FromSlash(before))
	suffix := strings.TrimPrefix(after, "/")

	var out []string

	_ = DefaultFS.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil //nolint:nilerr // skip unreadable entries rather than aborting the walk
		}

		if info.IsDir() {
			return nil
		}

		if suffix == "" {
			out = append(out, path)

			return nil
		}

		rel, relErr := filepath.Rel(base, path)
		if relErr != nil {
			return nil //nolint:nilerr // skip entries that cannot be made relative to base
		}

		if matchGlobSuffix(suffix, filepath.ToSlash(rel)) {
			out = append(out, path)
		}

		return nil
	})

	return out
}

// IsCFMLFile returns true if the path/URI refers to a CFML file (.cfc, .cfm, .cfml, .cfs).
func IsCFMLFile(path string) bool {
	if len(path) < 4 {
		return false
	}

	end := path[len(path)-1]
	switch end | 0x20 {
	case 'c': // .cfc
		return len(path) > 4 && path[len(path)-4] == '.' &&
			(path[len(path)-3]|0x20) == 'c' && (path[len(path)-2]|0x20) == 'f'
	case 'm': // .cfm
		return path[len(path)-4] == '.' && (path[len(path)-3]|0x20) == 'c' && (path[len(path)-2]|0x20) == 'f'
	case 'l': // .cfml
		return len(path) > 5 && path[len(path)-5] == '.' && (path[len(path)-4]|0x20) == 'c' &&
			(path[len(path)-3]|0x20) == 'f' && (path[len(path)-2]|0x20) == 'm'
	case 's': // .cfs
		return path[len(path)-4] == '.' && (path[len(path)-3]|0x20) == 'c' && (path[len(path)-2]|0x20) == 'f'
	}

	return false
}

// SkipScanDir reports whether a directory is one no scan of a workspace should
// descend into.
//
// Every dot-directory is skipped, not a hand-kept list of them. The list was
// ".git", ".svn", "node_modules", "target" and "vendor", and on a real workspace
// it let in ".claude/worktrees" — git worktrees living inside the project, each a
// complete second copy of the codebase. A whole-project map built over that counts
// every component twice, reports every function as having a mysterious duplicate,
// and inflates the unreferenced list with thousands of entries from a checkout
// nobody is editing. The same applies to any other tool's dot-directory, which is
// why this is a rule rather than another name on a list.
//
// The root itself is exempt (callers test path != root), so pointing a scan at a
// dot-directory, or at a vendored package, still works.
func SkipScanDir(name string) bool {
	if strings.HasPrefix(name, ".") && name != "." && name != ".." {
		return true
	}

	switch name {
	case "node_modules", "target", "vendor", "bower_components":
		return true
	default:
		return false
	}
}

// CollectCFML walks the roots for CFML files, skipping the directories
// [SkipScanDir] names. The unresolved scan, the code map, the editor's scans and
// find-references each walked on their own, with two copies of the rule and a
// third walker that skipped nothing.
//
// An unreadable entry is skipped, not fatal: aborting a walk on one permission
// error would omit the readable files after it too. Call CollectWithErrors
// with IsCFMLFile when the caller must report incomplete coverage.
func CollectCFML(fsys vfs.FS, roots []string) []string {
	return Collect(fsys, roots, IsCFMLFile)
}

// WalkCFML visits every CFML file under roots (skipping [SkipScanDir] entries),
// passing the os.FileInfo already obtained by the directory walk so callers
// needing size/modTime do not issue a second os.Stat per file.
func WalkCFML(fsys vfs.FS, roots []string, fn func(path string, info os.FileInfo)) {
	for _, root := range roots {
		_ = fsys.Walk(root, func(path string, info os.FileInfo, err error) error {
			if info != nil && info.IsDir() && path != root && SkipScanDir(info.Name()) {
				return filepath.SkipDir
			}

			if err == nil && info != nil && !info.IsDir() && IsCFMLFile(path) {
				fn(path, info)
			}

			return nil
		})
	}
}

// CollectCFC is [CollectCFML] for components alone, which is what the editor's
// index holds.
func CollectCFC(fsys vfs.FS, roots []string) []string {
	return Collect(fsys, roots, IsCFCFile)
}

// Collect is the walk behind both: the files under roots that keep accepts,
// outside the directories [SkipScanDir] names.
func Collect(fsys vfs.FS, roots []string, keep func(path string) bool) []string {
	files, _ := CollectWithErrors(fsys, roots, keep)

	return files
}

// CollectWithErrors is Collect with traversal failures returned alongside the
// readable files. It continues after a failed entry or root, so callers can
// inspect what is accessible while reporting that their coverage is incomplete.
// Directories SkipScanDir excludes are deliberately outside that coverage.
//
// A file under two of roots, one inside the other or one named twice, is listed
// once: linted twice, it had every finding reported and counted twice.
func CollectWithErrors(fsys vfs.FS, roots []string, keep func(path string) bool) ([]string, error) {
	var (
		files      []string
		walkErrors []error
		seen       map[string]bool
	)

	if len(roots) > 1 {
		seen = map[string]bool{}
	}

	for _, root := range roots {
		err := fsys.Walk(root, func(path string, info os.FileInfo, err error) error {
			// Walk may report a directory's read error with its FileInfo.
			// An intentionally excluded directory still needs no inspection.
			if info != nil && info.IsDir() && path != root && SkipScanDir(info.Name()) {
				return filepath.SkipDir
			}

			if err != nil {
				walkErrors = append(walkErrors, err)

				return nil
			}

			if info != nil && !info.IsDir() && keep(path) {
				if seen != nil {
					name := filepath.Clean(path)
					if seen[name] {
						return nil
					}

					seen[name] = true
				}

				files = append(files, path)
			}

			return nil
		})
		if err != nil {
			walkErrors = append(walkErrors, err)
		}
	}

	return files, errors.Join(walkErrors...)
}

// IsCFCFile returns true if the path/URI refers to a CFC file.
func IsCFCFile(path string) bool {
	return len(path) > 4 && path[len(path)-4] == '.' &&
		(path[len(path)-3]|0x20) == 'c' && (path[len(path)-2]|0x20) == 'f' && (path[len(path)-1]|0x20) == 'c'
}

// binaryWindow is how much of a file IsBinary reads, as git does (it looks at
// the first 8,000 bytes). Binary formats with a long text header, or a first
// block of printable bytes, show their NULs later than the first 512.
const binaryWindow = 8000

// IsBinary returns true if data appears to be binary: a NUL byte in the first
// 8,000 bytes. A UTF-16 text file (one with a byte-order mark) is text with a
// NUL in every other byte, and is not binary; AsText decodes it.
func IsBinary[T string | []byte](data T) bool {
	if utf16Order(data) != 0 {
		return false
	}

	n := min(len(data), binaryWindow)

	for i := range n {
		if data[i] == 0 {
			return true
		}
	}

	return false
}

// utf16Order is 1 for UTF-16 little-endian text and 2 for big-endian, 0 for
// neither. It takes a byte-order mark and a NUL in the right half of the first
// character pair, so a binary that happens to start with those two bytes and
// is not text at that width is not taken for UTF-16.
func utf16Order[T string | []byte](data T) int {
	if len(data) < 4 {
		return 0
	}

	switch {
	case data[0] == 0xFF && data[1] == 0xFE:
		return 1
	case data[0] == 0xFE && data[1] == 0xFF:
		return 2
	}

	return 0
}

// IsUTF16 reports whether data is UTF-16 text, by its byte-order mark.
func IsUTF16(data []byte) bool { return utf16Order(data) != 0 }

// AsText returns data as the UTF-8 text the analysis reads, and whether it is
// text at all: a UTF-16 file with a byte-order mark is decoded, binary is not
// text, and anything else is returned as it is. A UTF-16 file that decodes to
// text containing a NUL is binary after all.
//
// A bare carriage return is read as a line feed (lex.NormalizeLineBreaks), so
// the analysis counts lines as the editor does.
func AsText(data []byte) ([]byte, bool) {
	order := utf16Order(data)
	if order == 0 {
		if IsBinary(data) {
			return data, false
		}

		return lex.NormalizeLineBreaksBytes(data), true
	}

	units := make([]uint16, 0, (len(data)-2)/2)

	for i := 2; i+1 < len(data); i += 2 {
		if order == 1 {
			units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}

	text := []byte(lex.NormalizeLineBreaks(string(utf16.Decode(units))))
	if slices.Contains(text[:min(len(text), binaryWindow)], 0) {
		return nil, false
	}

	return text, true
}

// AsTextString is AsText for a string, which is returned as it is, with no
// copy, unless it is UTF-16: the scan reads every file this way.
func AsTextString(data string) (string, bool) {
	if utf16Order(data) == 0 {
		if IsBinary(data) {
			return data, false
		}

		return lex.NormalizeLineBreaks(data), true
	}

	text, ok := AsText([]byte(data))

	return string(text), ok
}

// MatchesGlob checks whether a file path matches any of the given glob patterns.
//
// Path and globs are compared slash-separated: on Windows a path holds
// backslashes and a glob may be written with either, and the glob's base used
// to be cleaned to backslashes and then tested with a "/", so no ** glob
// matched there.
func MatchesGlob(filePath string, globs []string) bool {
	filePath = filepath.ToSlash(filePath)

	for _, g := range globs {
		g = filepath.ToSlash(g)
		if g == "" {
			continue
		}

		if !strings.Contains(g, "**") {
			if matched, _ := pathpkg.Match(g, filePath); matched {
				return true
			}

			trimmed := strings.TrimSuffix(g, "/")
			if trimmed == "" {
				if strings.HasPrefix(filePath, "/") {
					return true
				}

				continue
			}

			if strings.HasPrefix(filePath, trimmed+"/") || filePath == trimmed {
				return true
			}

			continue
		}

		before, after, _ := strings.Cut(g, "**")
		suffix := strings.TrimPrefix(after, "/")

		var rel string

		switch before {
		case "", "./":
			rel = strings.TrimPrefix(filePath, "./")
		case "/":
			if !strings.HasPrefix(filePath, "/") {
				continue
			}

			rel = strings.TrimPrefix(filePath, "/")
		default:
			base := pathpkg.Clean(before)
			switch {
			case base == ".":
				rel = strings.TrimPrefix(filePath, "./")
			case base == "/":
				if !strings.HasPrefix(filePath, "/") {
					continue
				}

				rel = strings.TrimPrefix(filePath, "/")
			case filePath == base:
				rel = ""
			case strings.HasPrefix(filePath, base+"/"):
				rel = filePath[len(base)+1:]
			default:
				continue
			}
		}

		if suffix == "" {
			return true
		}

		if rel != "" && matchGlobSuffix(suffix, rel) {
			return true
		}
	}

	return false
}

// SamePath reports whether two filesystem paths refer to the same file,
// tolerating case differences (common on APFS/NTFS) and cosmetic
// differences like trailing slashes or "./" segments.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}

	return strings.EqualFold(cleaned(a), cleaned(b))
}

// cleaned is filepath.Clean(p), without the pass over p when p is already
// clean, which is nearly every path the resolver compares: SamePath was 17% of
// a code-map build of Lucee, nearly all of it Clean returning its argument.
// Only a path with no empty segment, no segment starting with a dot and no
// trailing separator is taken as clean, and only where the separator is "/".
func cleaned(p string) string {
	if filepath.Separator == '/' && p != "" && p[0] != '.' && p[len(p)-1] != '/' &&
		!strings.Contains(p, "//") && !strings.Contains(p, "/.") {
		return p
	}

	return filepath.Clean(p)
}

// Under reports whether path lies beneath dir, and its path from dir,
// slash-separated. Both are compared slashed: a prefix test written with "/"
// never matched a Windows path, so a watched file under a workspace folder was
// not indexed there, and a component's package was its bare name.
func Under(path, dir string) (string, bool) {
	p, d := filepath.ToSlash(path), strings.TrimRight(filepath.ToSlash(dir), "/")
	if d == "" || !strings.HasPrefix(p, d+"/") {
		return "", false
	}

	return p[len(d)+1:], true
}
