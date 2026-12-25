package server

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A file created outside the editor is indexed first and the resolver's paths
// are dropped after. A completion between the two found no parent and was kept
// under the new index's generation, so the parent's functions were missing until
// something else changed.
func TestInheritedCompletionsFollowThePathsAsWellAsTheIndex(t *testing.T) {
	const child = "component extends=\"Base\" {\n\tfunction own() {\n\t\t\n\t}\n}\n"

	dir := t.TempDir()
	path, base := filepath.Join(dir, "Child.cfc"), filepath.Join(dir, "Base.cfc")
	writeCFC(t, path, child)

	s := newTestServer()
	s.FS = vfs.OS{}
	s.WorkspaceFolders = []string{dir}

	docURI := uri.File(path)
	s.setDocument(docURI, child)
	s.reparseDocument(docURI, child)

	inherits := func() bool {
		return slices.ContainsFunc(s.completionFromCache(docURI, 2), func(it protocol.CompletionItem) bool { return it.Label == "fromBase" })
	}

	if inherits() {
		t.Fatal("inherits from a file that does not exist")
	}

	writeCFC(t, base, "component {\n\tfunction fromBase() {}\n}\n")

	// The two steps of applyWatchedFileChanges, with a completion between.
	s.applyWatchedFileChange(base, protocol.FileChangeTypeCreated)
	inherits()
	s.getResolver().InvalidatePaths()

	if !inherits() {
		t.Error("the new parent's functions are not offered")
	}
}
