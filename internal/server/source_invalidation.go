package server

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

// Mapping configuration includes named CFConfig files, which need not have a
// conventional basename. Cache selections until server/config invalidation.
func (s *Server) isMappingJSON(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return false
	}

	base := filepath.Base(path)
	if strings.EqualFold(base, "server.json") || strings.EqualFold(base, ".cfconfig.json") {
		return true
	}

	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	if s.mappingJSONFiles == nil {
		s.mappingJSONFiles = map[string]bool{}
	}

	if s.mappingJSONDirs == nil {
		s.mappingJSONDirs = map[string]bool{}
	}

	seen := s.mappingJSONDirs
	for _, root := range append(s.searchRoots(), filepath.Dir(path)) {
		for dir, n := filepath.Clean(root), 0; n < 32; n++ {
			if seen[dir] {
				break
			}

			seen[dir] = true

			data, err := s.FS.ReadFile(filepath.Join(dir, "server.json"))
			if err == nil {
				var config struct {
					CFConfig struct {
						File string `json:"file"`
					} `json:"cfconfig"`
				}
				if json.Unmarshal(data, &config) == nil && config.CFConfig.File != "" && !strings.ContainsAny(config.CFConfig.File, "#$") {
					file := filepath.FromSlash(config.CFConfig.File)
					if !filepath.IsAbs(file) {
						file = filepath.Join(dir, file)
					}

					s.mappingJSONFiles[filepath.Clean(file)] = true
				}
			}

			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}

			dir = parent
		}
	}

	return s.mappingJSONFiles[filepath.Clean(path)]
}

// peekResolver is the session's resolver, or nil when none is built; it never
// builds one. For dropping what a resolver holds: with none, it holds nothing.
func (s *Server) peekResolver() *resolve.Resolver {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	return s.resolver
}

// invalidateNonSourceCaches drops what a changed file that is no source can
// have made stale, short of what discovery found (the callers drop the
// resolver for that): what the mapping walk kept of a marker it probed, which
// is held process-wide and outlives the resolver, and the resolver's path
// caches, which hold answers made from those mappings (a session with a config
// file never runs the discovery that would record the marker) and the slugs
// read from box.json and module.json.
func (s *Server) invalidateNonSourceCaches(file string) {
	probed := cfpath.WasProbed(file)
	if probed {
		cfpath.InvalidateAppMappingsCache()
	}

	if r := s.peekResolver(); r != nil && (probed || isSlugFile(file)) {
		r.InvalidatePaths()
		s.invalidateRoutes()
	}
}

// isSlugFile reports whether file is one the resolver reads a slug from: a
// box.json's slug or a LuCLI module.json's name (boxSlug, lucliModuleName).
// Judged by name, not by what the cache holds: a lookup that has read the file
// and not yet stored its answer leaves nothing to find, and the change would
// be missed. They are rarely written, so dropping the path caches for each is
// cheap.
func isSlugFile(file string) bool {
	base := filepath.Base(file)

	return strings.EqualFold(base, "box.json") || strings.EqualFold(base, "module.json")
}

// discoveryResolver is the resolver that holds what discovery found, or nil
// when the session holds none: no resolver and no resolver set kept empty. A
// saved or changed file that is no source has nothing to invalidate then, and
// asking would build one, and read the project to do it. A resolver set kept
// empty has no resolver of its own, and gets the one it is answered by.
func (s *Server) discoveryResolver() *resolve.Resolver {
	s.resolverMu.Lock()
	r, kept := s.resolver, s.resolversBuilt
	s.resolverMu.Unlock()

	if r == nil && kept {
		return s.getResolver()
	}

	return r
}

// invalidateDiscovery drops the resolver for a change to what discovery reads,
// and indexes the workspace again when what it finds may be something else: an
// index entry holds types discovery gave (`configBean` is this file), so a bean
// added, moved or deleted leaves the entries of files nobody touched with the
// answer from before, 109 components after a branch switch in MasaCMS.
//
// reindex is for a change whose effect the rules do not all show: a file
// discovery lists came or went, or an Application.cfc says where it looks.
// Without it the workspace is indexed again only when the component rules are
// not the ones it was indexed with, which the usual save leaves alone.
func (s *Server) invalidateDiscovery(reindex bool) {
	s.invalidateResolver()

	if !s.workspaceIndexed.Load() {
		return
	}

	s.safeGo("reindexAfterDiscovery", func() {
		if s.closed.Load() {
			return
		}

		if reindex || s.rulesChanged() {
			s.log.Info("what discovery reads changed; indexing the workspace again")
			s.indexWorkspace()

			// Which leaves the open documents to their buffers. Their parses
			// hold the same types: a bean moved to another folder was looked
			// for at its old path until the page was edited.
			s.reparseOpenDocuments()
			s.scheduleRefresh()
		}

		// Ready for the next question, and for the next change: a resolver that
		// has not looked cannot say what a change affects.
		s.getResolver().PrepareDI()
	})
}

// rulesChanged reports whether the component rules are not the ones the
// workspace was last indexed with. A session that joined an index it did not
// fill has recorded none, and counts any as changed.
func (s *Server) rulesChanged() bool {
	now := rulesOf(s.cfResolvers())

	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	return !slices.Equal(now, s.indexedRules)
}

// recordIndexedRules keeps the component rules the workspace is about to be
// indexed with, for rulesChanged.
func (s *Server) recordIndexedRules() {
	rules := rulesOf(s.cfResolvers())

	s.resolverMu.Lock()
	s.indexedRules = rules
	s.resolverMu.Unlock()
}

// rule is what tells one parser.Resolver from another. A Matcher is code, and
// the one a Match names does not change while the server runs.
type rule struct {
	match, resolve, prefix                                  string
	noFollow, anchored, dynamicIfMissing, nameOnly, matcher bool
}

func rulesOf(resolvers []parser.Resolver) []rule {
	out := make([]rule, len(resolvers))

	for i := range resolvers {
		r := &resolvers[i]
		out[i] = rule{
			match: r.Match, resolve: r.Resolve, prefix: r.Prefix, noFollow: r.NoFollow, anchored: r.Anchored,
			dynamicIfMissing: r.DynamicIfMissing, nameOnly: r.NameOnly, matcher: r.Matcher != nil,
		}
	}

	return out
}

func (s *Server) invalidateSourceFile(file string) {
	if !cfpath.IsCFMLFile(file) && !s.isMappingJSON(file) {
		// Not source, but possibly a marker discovery read (a JSON config, a
		// plugin's config.xml): what the session resolves with is kept until
		// something it read changes, and that includes what it found missing.
		if r := s.discoveryResolver(); r != nil && r.DiscoveryReadsFile(file) {
			cfpath.InvalidateAppMappingsCache()
			s.invalidateDiscovery(false)
		} else {
			s.invalidateNonSourceCaches(file)
		}

		return
	}

	r := s.getResolver()
	affected := isApplicationFile(file) || s.isMappingJSON(file) || r.DiscoveryAffected(file)

	// Before discovery can run again, which reads the mappings.
	cfpath.InvalidateAppMappingsCache()

	if affected {
		s.invalidateDiscovery(isApplicationFile(file))
	} else {
		r.InvalidatePaths()
		s.invalidateRoutes()
		s.callerFileChanged(file)
	}
}

// invalidateSourceFileOnSave invalidates caches for a saved file synchronously
// on the LSP read loop, while dispatching CallerFileChanged asynchronously so a
// save never stalls the read loop behind an in-flight PrepareCallerIndex build.
func (s *Server) invalidateSourceFileOnSave(file string) {
	if file == "" {
		return
	}

	if !cfpath.IsCFMLFile(file) && !s.isMappingJSON(file) {
		// No caller index to wait for: a config discovery read, or a slug.
		s.invalidateSourceFile(file)

		return
	}

	r := s.getResolver()
	affected := isApplicationFile(file) || s.isMappingJSON(file) || r.DiscoveryAffected(file)

	// Before discovery can run again, which reads the mappings.
	cfpath.InvalidateAppMappingsCache()

	if affected {
		s.invalidateDiscovery(isApplicationFile(file))
	} else {
		r.InvalidatePaths()
		s.invalidateRoutes()
		s.recordCallerFile(file)
		s.safeGo("callerFileChanged", func() {
			if cur := s.peekResolver(); cur != nil {
				cur.CallerFileChanged(file)
			}
		})
	}
}

// knownSource reports whether file was there when the workspace was read, or
// has been reported since. The index holds no template, only components.
func (s *Server) knownSource(file string) bool {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	return s.inferArgsKnown[file]
}

func (s *Server) recordCallerFile(file string) {
	if !cfpath.IsCFMLFile(file) {
		return
	}

	// A file created since indexing is searched by a resolver built later too.
	// The list is copied, not appended to: a resolver holds the one it was
	// built with.
	s.resolverMu.Lock()
	if s.inferArgsKnown != nil && !s.inferArgsKnown[file] {
		s.inferArgsKnown[file] = true
		s.inferArgsFiles = append(slices.Clip(s.inferArgsFiles), file)
	}
	s.resolverMu.Unlock()
}

// callerFileChanged tells the resolver, when one is built, that file changed
// on disk, so the callers it searches when typing an argument are the file's
// current ones (resolve.Resolver.CallerFileChanged). A resolver dropped
// instead builds its caller index afresh.
func (s *Server) callerFileChanged(file string) {
	if !cfpath.IsCFMLFile(file) {
		return
	}

	s.recordCallerFile(file)

	if r := s.peekResolver(); r != nil {
		r.CallerFileChanged(file)
	}
}
