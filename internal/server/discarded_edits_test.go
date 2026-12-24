package server

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/uri"
)

func sendDoc(t *testing.T, handle func(context.Context, []byte) (any, error), params map[string]any) {
	t.Helper()

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := handle(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
}

// editUnsaved opens A.cfc in a session on idx and changes it without saving.
func editUnsaved(t *testing.T, idx *index.Index, last string) (s *Server, docURI uri.URI) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "A.cfc")
	saved := "component { function saved() {} }"

	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}

	s = NewServer(nil, cflog.NewLogger(false), idx)
	t.Cleanup(s.Close)

	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	docURI = uri.File(path)
	sendDoc(t, s.handleDidOpen, map[string]any{"textDocument": map[string]any{"uri": docURI, "languageId": "cfml", "version": 1, "text": saved}})

	for i, text := range []string{"component { function typed() {} }", last} {
		if text != "" {
			sendDoc(t, s.handleDidChange, map[string]any{
				"textDocument":   map[string]any{"uri": docURI, "version": i + 2},
				"contentChanges": []map[string]any{{"text": text}},
			})
		}
	}

	// An edit outside a function body is indexed a moment after it.
	if last == "" {
		waitForIndex(t, idx, docURI, "typed", "saved")
	}

	return s, docURI
}

func waitForIndex(t *testing.T, idx *index.Index, docURI uri.URI, want, gone string) {
	t.Helper()

	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if idx.FunctionInFile(docURI, want) != nil && idx.FunctionInFile(docURI, gone) == nil {
			return
		}
	}

	t.Fatalf("the index does not hold %s in place of %s", want, gone)
}

func waitForSaved(t *testing.T, idx *index.Index, docURI uri.URI) {
	t.Helper()

	waitForIndex(t, idx, docURI, "saved", "typed")
}

func TestClosingWithoutSavingIndexesTheFileAgain(t *testing.T) {
	idx := index.New()
	s, docURI := editUnsaved(t, idx, "")

	sendDoc(t, s.handleDidClose, map[string]any{"textDocument": map[string]any{"uri": docURI}})
	waitForSaved(t, idx, docURI)
}

// The edit is undone, but closed before the undo was indexed: the text is the
// file's and the index is not.
func TestClosingAnUndoneEditIndexesTheFileAgain(t *testing.T) {
	idx := index.New()
	s, docURI := editUnsaved(t, idx, "component { function saved() {} }")

	idx.IndexFile(docURI, "component { function typed() {} }")
	sendDoc(t, s.handleDidClose, map[string]any{"textDocument": map[string]any{"uri": docURI}})
	waitForSaved(t, idx, docURI)
}

// An editor that goes without closing its documents leaves its unsaved edits in
// the index the other editors of a daemon share.
func TestASessionsUnsavedEditsLeaveTheSharedIndexWithIt(t *testing.T) {
	idx := index.New()
	s, docURI := editUnsaved(t, idx, "")

	s.Close()
	waitForSaved(t, idx, docURI)
}

func TestClosingADocumentWithNoFileForgetsIt(t *testing.T) {
	idx := index.New()
	s, docURI := editUnsaved(t, idx, "")

	if err := os.Remove(filepath.Join(s.WorkspaceFolders[0], "A.cfc")); err != nil {
		t.Fatal(err)
	}

	sendDoc(t, s.handleDidClose, map[string]any{"textDocument": map[string]any{"uri": docURI}})

	for end := time.Now().Add(5 * time.Second); idx.HasFile(docURI); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a component with no file is still indexed")
		}
	}
}

// A re-index asked for while one is running follows it.
func TestAReindexAskedForDuringOneIsRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "A.cfc")

	if err := os.WriteFile(path, []byte("component { function saved() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The shared index holds an older version of the file, which an initial
	// index of a joining session trusts and a re-index does not.
	idx := index.New()
	docURI := uri.File(path)
	idx.IndexFile(docURI, "component { function typed() {} }")

	s := NewServer(nil, cflog.NewLogger(false), idx)
	defer s.Close()

	s.WorkspaceFolders = []string{dir}

	s.indexing.Store(true)
	s.indexWorkspace() // returns at once: one is running

	if idx.FunctionInFile(docURI, "saved") != nil {
		t.Fatal("two runs indexed at once")
	}

	s.indexing.Store(false)
	s.indexWorkspaceInitial()
	waitForSaved(t, idx, docURI)
}
