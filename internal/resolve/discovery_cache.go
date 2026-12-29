package resolve

import (
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/confine"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// DiscoveryDependencies records sources actually read during bean/DI discovery.
// It is shared with the server so ordinary saves need not repeat discovery.
type DiscoveryDependencies struct {
	mu    sync.RWMutex
	files map[string]bool
	// dirs is what each directory held, by pathKey, every time it was listed: a
	// name one listing had and another had not is left out. Nil for a directory
	// that could not be listed.
	dirs map[string]map[string]bool
}

func (d *DiscoveryDependencies) add(file string) {
	if d == nil {
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.files == nil {
		d.files = map[string]bool{}
	}

	d.files[pathKey(file)] = true
}

// list records what dir held; entries is nil when it could not be read.
func (d *DiscoveryDependencies) list(dir string, entries map[string]bool) {
	if d == nil {
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.dirs == nil {
		d.dirs = map[string]map[string]bool{}
	}

	dir = pathKey(dir)
	if before, listed := d.dirs[dir]; listed {
		maps.DeleteFunc(entries, func(name string, _ bool) bool { return !before[name] })
	}

	d.dirs[dir] = entries
}

// contains reports whether file was read or probed, or is in a directory that
// was listed, or below one, and was not there then.
func (d *DiscoveryDependencies) contains(file string) bool {
	if d == nil {
		return false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	key := pathKey(file)

	return d.files[key] || !d.listedLocked(key) && d.belowLocked(key)
}

// belowLocked reports whether a directory above key was listed. The caller
// holds d.mu.
func (d *DiscoveryDependencies) belowLocked(key string) bool {
	for dir := range d.dirs {
		if confine.Within(key, []string{dir}) {
			return true
		}
	}

	return false
}

func (d *DiscoveryDependencies) listedLocked(key string) bool {
	return d.dirs[filepath.Dir(key)][filepath.Base(key)]
}

// listed reports whether file was in its directory each time that was listed.
func (d *DiscoveryDependencies) listed(file string) bool {
	if d == nil {
		return false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	return d.listedLocked(pathKey(file))
}

// reads reports whether file was read or probed as a file. A directory listing
// does not count: discovery lists directories to find sources and the names it
// compares (config/ColdBox.cfc, ModuleConfig.cfc), never to find a file that is
// no source, which it probes by exact path.
func (d *DiscoveryDependencies) reads(file string) bool {
	if d == nil {
		return false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	return d.files[pathKey(file)]
}

type discoveryFS struct {
	vfs.FS
	dependencies *DiscoveryDependencies
}

func (f discoveryFS) ReadFile(path string) ([]byte, error) {
	f.dependencies.add(path)

	return f.FS.ReadFile(path)
}

func (f discoveryFS) ReadFileString(path string) (string, error) {
	f.dependencies.add(path)

	return vfs.ReadString(f.FS, path)
}

func (f discoveryFS) ReadDir(path string) ([]fs.DirEntry, error) {
	entries, err := f.FS.ReadDir(path)
	if f.dependencies == nil {
		return entries, err
	}

	var names map[string]bool

	if err == nil {
		names = make(map[string]bool, len(entries))
		for _, e := range entries {
			names[strings.ToLower(e.Name())] = true
		}
	}

	f.dependencies.list(path, names)

	return entries, err
}

func (f discoveryFS) Walk(root string, fn filepath.WalkFunc) error {
	if f.dependencies == nil {
		return f.FS.Walk(root, fn)
	}

	// A root that is not there is listed too, as one that could not be.
	held := map[string]map[string]bool{root: nil}
	err := f.FS.Walk(root, func(path string, info fs.FileInfo, err error) error {
		if err == nil && info.IsDir() {
			held[path] = map[string]bool{}
		}

		if in := held[filepath.Dir(path)]; in != nil && path != root {
			in[strings.ToLower(filepath.Base(path))] = true
		}

		return fn(path, info, err)
	})

	for dir, names := range held {
		f.dependencies.list(dir, names)
	}

	return err
}

func (f discoveryFS) Stat(path string) (fs.FileInfo, error) {
	f.dependencies.add(path)

	return f.FS.Stat(path)
}

// TrackDiscoveryFS preserves the filesystem while recording discovery reads,
// including failed reads so a newly created dependency invalidates the cache.
func TrackDiscoveryFS(sourceFS vfs.FS, d *DiscoveryDependencies) vfs.FS {
	if sourceFS == nil {
		sourceFS = vfs.OS{}
	}

	return discoveryFS{sourceFS, d}
}

// DiscoveryAffected reports whether a change to a source file can change what
// discovery found: one it read or probed, or one added to or removed from a
// directory it listed or a bean root. Editing a file it only listed changes
// nothing, and a project such as Masa has every directory listed, where each
// save, and each page opened, discovered the whole project again.
func (r *Resolver) DiscoveryAffected(file string) bool {
	r.configurationOnce.Do(r.recordConfigurationSources)

	if r.Discovery.contains(file) {
		return true
	}

	if r.Discovery.listed(file) {
		_, err := r.fs().Stat(file)

		return err != nil
	}

	return confine.Within(file, slices.Collect(maps.Values(r.managedBeanPaths())))
}

// DiscoveryReadsFile reports whether discovery read or probed this file
// itself: the files a project's markers are made of, which are not CFML (a
// JSON config, a plugin's config.xml). It is exact where DiscoveryAffected is
// broad, which a file that is no source cannot afford: the whole of a
// directory discovery listed counts for DiscoveryAffected, so an unrelated JSON
// file anywhere under the workspace root would drop the resolver. A probe of a
// file that does not exist is recorded, so creating the marker is noticed.
func (r *Resolver) DiscoveryReadsFile(file string) bool {
	r.configurationOnce.Do(r.recordConfigurationSources)

	// What discovery reads that is not CFML it probes by exact path: the
	// JSON configs up the directory chain and plugin/config.xml. Its walks of
	// a project, bean roots included, read .cfc files, which are sources
	// (DiscoveryAffected), so a file that is no source counts only when it was
	// itself read or probed, whatever directory it is in.
	return r.Discovery.reads(file)
}

// InvalidatePaths drops source/path caches while retaining immutable discovery
// policy and bean identities. Configuration changes replace the whole resolver.
func (r *Resolver) InvalidatePaths() {
	r.mu.Lock()
	views := r.contextViews
	r.contextViews = nil
	r.pathCacheEpoch++
	r.pathCaches = pathCaches{}
	r.resolveCache.Clear()
	r.funcLookups.Clear()
	r.mu.Unlock()

	r.funcMu.Lock()
	r.funcEpoch++
	r.funcCache = funcCache{}
	r.funcMu.Unlock()

	r.returnMu.Lock()
	r.returnEpoch++
	r.returnCache = returnCache{}
	r.returnMu.Unlock()

	for _, view := range views {
		view.InvalidatePaths()
	}
}

// PathEpoch moves each time InvalidatePaths drops what r found on disk, for a
// caller that keeps an answer built from it.
func (r *Resolver) PathEpoch() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.pathCacheEpoch
}

func (r *Resolver) recordConfigurationSources() {
	if r.Discovery == nil {
		return
	}

	read := func(file string) ([]byte, error) {
		r.Discovery.add(file)

		return r.fs().ReadFile(file)
	}

	for _, root := range r.WorkspaceFolders {
		if app := r.FindApplicationRoot(root); app != "" {
			for _, name := range []string{"Application.cfc", "Application.cfm"} {
				cfpath.ApplicationMappingSources(filepath.Join(app, name), r.Mappings, read)
			}
		}
	}

	seen := map[string]bool{}

	for _, file := range r.StartupFiles {
		r.Discovery.add(file)
	}

	queue := r.configuredStartupFiles()
	for len(queue) > 0 && len(seen) < maxStartupTemplates {
		file := queue[0]
		queue = queue[1:]

		if seen[pathKey(file)] {
			continue
		}

		seen[pathKey(file)] = true

		data, err := read(file)
		if err != nil {
			continue
		}

		for _, include := range parser.ExtractIncludes(string(data)) {
			r.Discovery.add(filepath.Join(filepath.Dir(file), filepath.FromSlash(include)))

			for _, root := range r.WorkspaceFolders {
				r.Discovery.add(filepath.Join(root, strings.TrimLeft(filepath.FromSlash(include), string(filepath.Separator))))
			}

			for prefix, root := range r.effectiveMappings(filepath.Dir(file)) {
				virtual := strings.TrimLeft(filepath.ToSlash(include), "/")
				if strings.HasPrefix(strings.ToLower(virtual), strings.ToLower(strings.Trim(prefix, "/"))+"/") {
					r.Discovery.add(filepath.Join(root, filepath.FromSlash(virtual[len(strings.Trim(prefix, "/"))+1:])))
				}
			}

			if path := r.IncludePath(include, file); path != "" {
				queue = append(queue, path)
			}
		}
	}
}
