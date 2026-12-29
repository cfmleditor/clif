package server

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// watchedFilesRegistrationID is the id the server registers its file watchers
// under. Fixed rather than generated: the daemon re-registers on nothing, and a
// stable id is what would let an unregisterCapability find them later.
const watchedFilesRegistrationID = "cfmleditor-watched-files"

// watchedGlobs are the patterns the client is asked to watch. Relative patterns
// (LSP 3.17) are deliberately not used — a plain glob is resolved against every
// workspace folder by every client, including the ones that never advertised
// relativePatternSupport.
//
// `.cfm` is watched as well as `.cfc` even though indexWorkspace only walks
// `.cfc`, because Application.cfm carries mappings, beans and ORM locations
// that cfpath caches; a change to one has to invalidate that cache the same way
// saving it in the editor does.
//
// `plugin/config.xml` is the one file that is neither: a Mura plugin's mappings
// are read from it, and the session keeps what discovery found until a file it
// read changes.
var watchedGlobs = []string{"**/*.cfc", "**/*.cfm", "**/*.cfml", "**/*.cfs", "**/*.json", "**/plugin/config.xml"}

// registerFileWatchers asks the client to watch the workspace for CFML files
// changing outside the editor.
//
// Without this the index is a snapshot: indexWorkspace runs once at startup and
// nothing afterwards updates it except didOpen/didChange/didSave, which only
// ever cover files open in the editor. A git checkout, a branch switch, a
// codegen step or a second editor would leave the server answering completion,
// go-to-definition and hover from components that no longer exist — confidently
// wrong rather than merely stale. Daemon mode makes it worse: the daemon
// outlives every client, so one stale snapshot is shared by all of them and
// survives closing the editor.
//
// This is a server-initiated dynamic registration, so it needs nothing from the
// extension — any client advertising didChangeWatchedFiles.dynamicRegistration
// starts watching on its own.
func (s *Server) registerFileWatchers(ctx context.Context) {
	globs := slices.Clone(watchedGlobs)

	// A known-issues file is watched by name: an edit to it, or regenerating
	// it, republishes its entries. The glob matches the name anywhere, and
	// applyWatchedFileChanges acts only on the configured path.
	for i := range s.KnownIssues {
		k := &s.KnownIssues[i]

		globs = append(globs, "**/"+filepath.Base(k.File))
	}

	watchers := make([]protocol.FileSystemWatcher, 0, len(globs))
	for _, g := range globs {
		watchers = append(watchers, protocol.FileSystemWatcher{GlobPattern: protocol.Pattern(g)})
	}

	// RegisterOptions is an LSPAny — a raw JSON value — so the typed options
	// have to be marshalled rather than assigned.
	opts, err := json.Marshal(protocol.DidChangeWatchedFilesRegistrationOptions{Watchers: watchers})
	if err != nil {
		s.log.Error("failed to encode file watcher registration", cflog.Err(err))

		return
	}

	s.call(ctx, protocol.MethodClientRegisterCapability, &protocol.RegistrationParams{
		Registrations: []protocol.Registration{{
			ID:              watchedFilesRegistrationID,
			Method:          protocol.MethodWorkspaceDidChangeWatchedFiles,
			RegisterOptions: opts,
		}},
	})

	s.log.Info("registered file watchers", cflog.Strings("globs", globs))
}

// handleDidChangeWatchedFiles applies on-disk changes to the index.
//
// Decoded with encoding/json/v2, as every other handler in this package is and
// as the jsonrpc2 codec on the wire already was — this file was the one left on
// the standard library. It matters more here than elsewhere because a checkout
// or a branch switch arrives as one batch of thousands of events: measured on
// 5,000, 4.6ms and 5,024 allocations against 1.3ms and 4.
func (s *Server) handleDidChangeWatchedFiles(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DidChangeWatchedFilesParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	if len(params.Changes) == 0 {
		return nil, nil
	}

	// A checkout can report thousands of files at once, and each one parses.
	// The read loop must not wait for that.
	changes := params.Changes

	s.safeGo("applyWatchedFileChanges", func() { s.applyWatchedFileChanges(changes) })

	return nil, nil
}

// applyWatchedFileChanges re-indexes or drops each changed file, then
// invalidates the caches whose contents the batch could have falsified.
func (s *Server) applyWatchedFileChanges(changes []protocol.FileEvent) {
	// The gate lives here rather than in the handler so that every route to
	// this work passes it — a client that kept a registration across a config
	// change, and any future caller. A gate in the handler alone is one a
	// direct call slips past, which is exactly what let the first version of
	// this test pass with the switch ignored.
	if !s.Features.WatchedFiles {
		return
	}

	s.watchedMu.Lock()
	defer s.watchedMu.Unlock()

	var indexed, removed, skipped, appChanged, mappingChanged, openChanged, notIndexed int

	discoveryChanged := false
	reindex := false // a file discovery lists came or went, or says where to look
	lintConfigChanged := false

	reload := map[string]bool{}

	for _, ev := range changes {
		path := cfpath.FromURI(string(ev.URI))
		if cleaned := filepath.Clean(path); s.isKnownIssuesFile(cleaned) {
			reload[cleaned] = true

			continue
		}

		if s.lintConfigPath != "" && filepath.Clean(path) == s.lintConfigPath {
			lintConfigChanged = true
		}

		// A file discovery read changes what the session resolves with, whether
		// or not it is one the index holds: the project's markers (a JSON
		// config, a plugin's config.xml) are not CFML, and a session that found
		// no framework keeps that answer until something it read changes.
		if s.discoveryReads(path) {
			discoveryChanged = true
			reindex = reindex || cfpath.IsCFMLFile(path) && ev.Type != protocol.FileChangeTypeChanged
		} else if !cfpath.IsCFMLFile(path) {
			// Done here, not at the end: a batch of nothing else returns below
			// before the end is reached.
			s.invalidateNonSourceCaches(path)
		}

		if strings.EqualFold(filepath.Ext(path), ".json") {
			if s.isMappingJSON(path) {
				mappingChanged++
			}

			continue
		}

		switch s.applyWatchedFileChange(path, ev.Type) {
		case watchedIndexed:
			indexed++
		case watchedRemoved:
			removed++
		case watchedOpenChanged:
			openChanged++
		case watchedNotIndexed:
			notIndexed++
		case watchedSkipped:
			skipped++

			continue
		}

		if ev.Type != protocol.FileChangeTypeDeleted {
			s.callerFileChanged(path)
		}

		application := isApplicationFile(path)
		if application {
			appChanged++
		}

		discoveryChanged = discoveryChanged || application
		reindex = reindex || application
	}

	for file := range reload {
		s.loadKnownIssuesFile(context.Background(), file)
	}

	if lintConfigChanged {
		s.reloadConfig(context.Background())
	}

	if indexed == 0 && removed == 0 && mappingChanged == 0 && openChanged == 0 && notIndexed == 0 && !discoveryChanged {
		s.log.Debug("watched files: nothing to apply", cflog.Int("skipped", skipped))

		return
	}

	// Disk-backed answers can change even if the indexed buffer is unchanged.
	// This mirrors the invalidation didSave does for an edit in the editor.

	// A bundled framework file is indexed when the project has none of its own,
	// and a file name search would go on finding it once the project does.
	if slices.ContainsFunc(changes, func(ev protocol.FileEvent) bool { return ev.Type != protocol.FileChangeTypeChanged }) {
		s.index.RemoveFilesUnder(string(cfpath.ToURI(frameworkapi.Root)))
	}

	// Before discovery can run again, which reads the mappings.
	cfpath.InvalidateAppMappingsCache()

	if discoveryChanged || mappingChanged > 0 {
		s.invalidateDiscovery(reindex)
	} else {
		// A batch that indexed nothing (removals, open files) has nothing to
		// drop from a resolver that is not built, and must not build one.
		if r := s.peekResolver(); r != nil {
			r.InvalidatePaths()
		}

		s.invalidateRoutes()
	}

	s.log.Info("watched files applied",
		cflog.Int("indexed", indexed),
		cflog.Int("removed", removed),
		cflog.Int("openChanged", openChanged),
		cflog.Int("notIndexed", notIndexed),
		cflog.Int("skipped", skipped),
		cflog.Int("applicationFiles", appChanged))

	// Open documents' hints, tokens and lenses read what just changed.
	s.scheduleRefresh()
}

// watchedOutcome is what applyWatchedFileChange did with one event.
type watchedOutcome int

const (
	watchedSkipped watchedOutcome = iota
	watchedIndexed
	watchedRemoved
	watchedOpenChanged
	watchedNotIndexed // a file the index leaves out, which the resolver may have read
)

// discoveryReads reports whether a changed file is one discovery depends on:
// a source file inside what it listed or manages (DiscoveryAffected), or, for
// a file that is no source, one it read or probed (DiscoveryReadsFile), so
// that a JSON file nothing read does not count.
//
// A session that holds no resolver and no kept resolver set holds no answer of
// discovery's, so the answer is no, without building one: a resolver built
// later discovers from the files as they are. What the mapping walk kept of a
// marker is held process-wide, outside the resolver, and the caller clears it
// (cfpath.WasProbed).
func (s *Server) discoveryReads(path string) bool {
	r := s.discoveryResolver()
	if r == nil {
		return false
	}

	if cfpath.IsCFMLFile(path) {
		return r.DiscoveryAffected(path)
	}

	return r.DiscoveryReadsFile(path)
}

func (s *Server) applyWatchedFileChange(path string, kind protocol.FileChangeType) watchedOutcome {
	if !cfpath.IsCFMLFile(path) {
		return watchedSkipped
	}

	fileURI := uri.File(path)

	// A deletion is honoured whether or not the file is open. An open buffer
	// keeps its own content, but an index entry pointing at a path that no
	// longer exists resolves go-to-definition to nothing. The buffer is indexed
	// again once the file is back (restoreOpenDocument). Content, by contrast,
	// is the editor's to report — see below.
	if kind == protocol.FileChangeTypeDeleted {
		return s.removeWatchedFile(fileURI)
	}

	// An open document's buffer outranks what is on disk: it may hold unsaved
	// edits, and when it does not the editor reloads it and sends didChange
	// itself. Reading the file here would file the editor's own save a second
	// time at best, and overwrite newer buffer content at worst. The event
	// still invalidates resolver caches that describe the saved source.
	if _, open := s.getDocument(fileURI); open {
		s.restoreOpenDocument(fileURI)

		return watchedOpenChanged
	}

	// As the workspace walk does: a workspace that has narrowed indexing to certain roots does not
	// want a file outside them indexed just because it changed.
	if cfpath.IsCFCFile(path) && len(s.WorkspaceFolders) > 0 && !s.isIncludedPath(string(fileURI)) {
		return watchedSkipped
	}

	// Nor one the walk does not reach: an update of vendor or node_modules, or
	// a worktree edited under a dot-directory, added its components beside the
	// project's until the next start. The resolver may have read it all the
	// same, so what was read of it is still dropped.
	unscanned := s.scanSkips(path)
	if unscanned && !s.index.HasFile(fileURI) {
		return watchedNotIndexed
	}

	stamp := s.diskStamp(path)

	content, err := vfs.ReadString(s.FS, path)
	if err != nil {
		// Created-then-deleted inside one batch, or a file the watcher saw
		// mid-write. Treat it as gone rather than leaving the previous
		// contents indexed as though they were current.
		return s.removeWatchedFile(fileURI)
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return s.removeWatchedFile(fileURI)
	}

	switch {
	case unscanned:
		// A whole parse: a shallow one may not know the component's delegates.
		s.index.IndexOnDemand(fileURI, content, s.parseContent(fileURI, content))
	case cfpath.IsCFCFile(path):
		s.applyIndexResult(fileURI, s.parseContentForIndex(fileURI, content), stamp)
	default:
		// Of a template the workspace walk keeps the includes alone, and a
		// lookup reads the rest. Indexed whole here, a changed one's functions
		// joined the workspace's symbols until the next start.
		s.index.RemoveFile(fileURI)
		s.index.SetIncludes(fileURI, parser.ExtractIncludes(content))
		s.index.SetDiskStamp(fileURI, stamp)
	}

	s.dropFileCaches(fileURI)

	return watchedIndexed
}

// scanSkips reports whether path is under a workspace root but in a directory
// the scan of it does not descend into (cfpath.SkipScanDir), whichever root it
// is read from. Index globs name their files, those included.
func (s *Server) scanSkips(path string) bool {
	if len(s.IndexGlobs) > 0 {
		return false
	}

	skipped := false

	for _, root := range s.searchRoots() {
		rel, under := cfpath.Under(path, root)
		if !under {
			continue
		}

		dirs := strings.Split(rel, "/")
		if !slices.ContainsFunc(dirs[:len(dirs)-1], cfpath.SkipScanDir) {
			return false
		}

		skipped = true
	}

	return skipped
}

func (s *Server) removeWatchedFile(fileURI uri.URI) watchedOutcome {
	s.index.RemoveFile(fileURI)
	s.dropFileCaches(fileURI)

	return watchedRemoved
}

// dropFileCaches clears the per-file caches that survive independently of the
// index, so a closed file's stale parse or completion items cannot outlive the
// change that invalidated them. An open document keeps its parse, which is of
// the buffer, not of the file.
func (s *Server) dropFileCaches(fileURI uri.URI) {
	s.mu.Lock()

	if _, open := s.documents[fileURI]; !open {
		delete(s.parseResults, fileURI)
	}

	s.mu.Unlock()

	s.compCache.Invalidate(fileURI)
}

// isApplicationFile reports whether path is an Application.cfc/.cfm, whose
// mappings, beans and ORM locations cfpath caches per directory.
func isApplicationFile(path string) bool {
	base := filepath.Base(path)

	return strings.EqualFold(base, "Application.cfc") || strings.EqualFold(base, "Application.cfm")
}
