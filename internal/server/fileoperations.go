package server

import (
	"context"
	"encoding/json/v2"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// File operations made in the editor (workspace/didCreateFiles,
// didDeleteFiles, didRenameFiles).
//
// They change the index as watched-file events do, and go through
// applyWatchedFileChanges for it, with its gate (features.watchedFiles) and
// its cache invalidation. They are asked for only from an editor that does not
// watch files for the server (watchedFilesDynamic): one that does reports the
// same create, delete or rename as watched-file events too, and the files
// would be reindexed twice. For an editor that watches nothing they are what
// keeps the index in step with what is created, deleted and renamed in it.

// fileOperationFilters are the files and folders whose operations change the
// index: what watchedGlobs watches, and any folder, which holds them.
func fileOperationFilters() []protocol.FileOperationFilter {
	scheme := "file"

	return []protocol.FileOperationFilter{
		{Scheme: &scheme, Pattern: protocol.FileOperationPattern{Glob: "**/*.{cfc,cfm,cfml,cfs,json}", Matches: protocol.FileOperationPatternKindFile}},
		{Scheme: &scheme, Pattern: protocol.FileOperationPattern{Glob: "**/plugin/config.xml", Matches: protocol.FileOperationPatternKindFile}},
		{Scheme: &scheme, Pattern: protocol.FileOperationPattern{Glob: "**/*", Matches: protocol.FileOperationPatternKindFolder}},
	}
}

// fileOperationsParams is the files of any of the three notifications: a
// created or deleted file's uri, or a renamed one's oldUri and newUri.
type fileOperationsParams struct {
	Files []struct {
		URI    string `json:"uri"`
		OldURI string `json:"oldUri"`
		NewURI string `json:"newUri"`
	} `json:"files"`
}

// handleFileOperations applies a didCreateFiles, didDeleteFiles or
// didRenameFiles notification to the index, off the read loop as watched-file
// events are: a folder renamed can be thousands of files.
func (s *Server) handleFileOperations(_ context.Context, method string, rawParams []byte) {
	var params fileOperationsParams
	if err := json.Unmarshal(rawParams, &params); err != nil || len(params.Files) == 0 {
		return
	}

	s.safeGo("fileOperations", func() {
		if changes := s.fileOperationChanges(method, &params); len(changes) > 0 {
			s.applyWatchedFileChanges(changes)
		}
	})
}

// fileOperationChanges is the watched-file events a file operation
// notification amounts to: a rename is its old path deleted and its new one
// created.
func (s *Server) fileOperationChanges(method string, params *fileOperationsParams) []protocol.FileEvent {
	var changes []protocol.FileEvent

	for _, f := range params.Files {
		switch method {
		case protocol.MethodWorkspaceDidCreateFiles:
			changes = append(changes, s.fileOperationEvents(f.URI, protocol.FileChangeTypeCreated)...)
		case protocol.MethodWorkspaceDidDeleteFiles:
			changes = append(changes, s.fileOperationEvents(f.URI, protocol.FileChangeTypeDeleted)...)
		case protocol.MethodWorkspaceDidRenameFiles:
			changes = append(changes, s.fileOperationEvents(f.OldURI, protocol.FileChangeTypeDeleted)...)
			changes = append(changes, s.fileOperationEvents(f.NewURI, protocol.FileChangeTypeCreated)...)
		}
	}

	return changes
}

// fileOperationEvents is the watched-file events one created or deleted path
// amounts to. A file is itself. A folder is the CFML files in it: those on
// disk for one created (or renamed to), those the index holds under it for
// one deleted (or renamed from), whose files are gone from disk.
func (s *Server) fileOperationEvents(rawURI string, kind protocol.FileChangeType) []protocol.FileEvent {
	if rawURI == "" {
		return nil
	}

	path := cfpath.FromURI(rawURI)
	if path == "" {
		return nil
	}

	if kind == protocol.FileChangeTypeCreated {
		if info, err := s.FS.Stat(path); err == nil && info.IsDir() {
			var events []protocol.FileEvent
			for _, f := range cfpath.CollectCFML(s.FS, []string{path}) {
				events = append(events, protocol.FileEvent{URI: uri.File(f), Type: kind})
			}

			return events
		}

		return []protocol.FileEvent{{URI: uri.URI(rawURI), Type: kind}}
	}

	if cfpath.IsCFMLFile(path) || strings.HasSuffix(path, ".json") || strings.HasSuffix(path, ".xml") {
		return []protocol.FileEvent{{URI: uri.URI(rawURI), Type: kind}}
	}

	// A deleted path with no CFML extension is taken for a folder: what the
	// index holds under it went with it.
	prefix := strings.TrimSuffix(path, "/") + "/"

	var events []protocol.FileEvent

	for _, u := range s.index.ComponentFiles() {
		if strings.HasPrefix(cfpath.FromURI(string(u)), prefix) {
			events = append(events, protocol.FileEvent{URI: u, Type: kind})
		}
	}

	return events
}
