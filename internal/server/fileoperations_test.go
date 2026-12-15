package server

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// fileOperation applies a file operation notification as the handler does,
// without the goroutine.
func fileOperation(t *testing.T, s *Server, method string, files ...map[string]string) {
	t.Helper()

	raw, err := json.Marshal(map[string]any{"files": files})
	if err != nil {
		t.Fatal(err)
	}

	var params fileOperationsParams
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatal(err)
	}

	if changes := s.fileOperationChanges(method, &params); len(changes) > 0 {
		s.applyWatchedFileChanges(changes)
	}
}

// Files created, renamed and deleted in the editor reach the index: a file
// created is indexed, a rename moves it, and a folder deleted takes the
// components in it.
func TestFileOperationsKeepTheIndexInStep(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	created := filepath.Join(dir, "New.cfc")
	writeCFC(t, created, "component {\n\tfunction freshlyAdded() {}\n}\n")

	fileOperation(t, s, protocol.MethodWorkspaceDidCreateFiles, map[string]string{"uri": string(uri.File(created))})

	if got := indexedCount(t, s, "freshlyAdded"); got != 1 {
		t.Fatalf("after didCreateFiles, freshlyAdded is indexed %d times", got)
	}

	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	renamed := filepath.Join(sub, "Renamed.cfc")
	if err := os.Rename(created, renamed); err != nil {
		t.Fatal(err)
	}

	fileOperation(t, s, protocol.MethodWorkspaceDidRenameFiles, map[string]string{"oldUri": string(uri.File(created)), "newUri": string(uri.File(renamed))})

	if s.index.HasFile(uri.File(created)) || !s.index.HasFile(uri.File(renamed)) {
		t.Fatalf("after didRenameFiles: old indexed %v, new %v", s.index.HasFile(uri.File(created)), s.index.HasFile(uri.File(renamed)))
	}

	// A folder created, with a component in it, indexes the component.
	more := filepath.Join(sub, "deeper")
	if err := os.Mkdir(more, 0o755); err != nil {
		t.Fatal(err)
	}

	writeCFC(t, filepath.Join(more, "Deep.cfc"), "component {\n\tfunction deepOne() {}\n}\n")
	fileOperation(t, s, protocol.MethodWorkspaceDidCreateFiles, map[string]string{"uri": string(uri.File(more))})

	if got := indexedCount(t, s, "deepOne"); got != 1 {
		t.Fatalf("a folder created: deepOne indexed %d times", got)
	}

	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	fileOperation(t, s, protocol.MethodWorkspaceDidDeleteFiles, map[string]string{"uri": string(uri.File(sub))})

	if got := indexedCount(t, s, "freshlyAdded") + indexedCount(t, s, "deepOne"); got != 0 {
		t.Errorf("a folder deleted left %d of its functions indexed", got)
	}
}

// File operations are asked for only from an editor that does not watch
// files for the server, which would report each one twice.
func TestFileOperationsAreAskedForOnlyWithoutFileWatching(t *testing.T) {
	s := newTestServer()

	asked := func() bool {
		b, err := json.Marshal(s.capabilities().Workspace.FileOperations)
		if err != nil {
			t.Fatal(err)
		}

		return strings.Contains(string(b), "didCreate") && strings.Contains(string(b), "didDelete") && strings.Contains(string(b), "didRename")
	}

	if !asked() {
		t.Error("an editor that does not watch files is not asked for file operations")
	}

	s.watchedFilesDynamic = true

	if asked() {
		t.Error("an editor that watches files is asked for file operations too")
	}
}
