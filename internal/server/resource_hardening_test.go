package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type countingFS struct {
	vfs.OS
	reads atomic.Int64
}

func (f *countingFS) ReadFile(name string) ([]byte, error) {
	f.reads.Add(1)

	return f.OS.ReadFile(name)
}

func (f *countingFS) ReadFileString(name string) (string, error) {
	f.reads.Add(1)

	return f.OS.ReadFileString(name)
}

func TestServerCloseClearsSessionResources(t *testing.T) {
	s := NewServer(nil, cflog.NewLogger(false))
	docURI := uri.File(filepath.Join(t.TempDir(), "Test.cfc"))

	s.setDocument(docURI, "component { function foo() {} }")

	scanCtx, finish := s.beginLintScan(context.Background(), docURI)
	defer finish()

	s.mu.Lock()
	s.cacheTimers[docURI] = time.AfterFunc(time.Hour, func() {})
	s.reindexTimers[docURI] = time.AfterFunc(time.Hour, func() {})
	s.lintTimers[docURI] = time.AfterFunc(time.Hour, func() {})
	s.routeDiag = map[uri.URI]*structureState{
		docURI: {timer: time.AfterFunc(time.Hour, func() {})},
	}
	s.parseResults[docURI] = &parser.ParseResult{URI: docURI}
	s.mu.Unlock()

	s.Close()

	if scanCtx.Err() == nil {
		t.Fatal("expected Close() to cancel in-flight lint scan")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.documents) != 0 || len(s.parseResults) != 0 {
		t.Fatalf("expected documents and parseResults cleared, got %d/%d", len(s.documents), len(s.parseResults))
	}

	if len(s.cacheTimers) != 0 || len(s.reindexTimers) != 0 || len(s.lintTimers) != 0 || len(s.lintCancels) != 0 {
		t.Fatal("expected all timer and cancel maps cleared on Close()")
	}

	if len(s.routeDiag) != 0 {
		t.Fatalf("expected routeDiag cleared on Close(), got %d", len(s.routeDiag))
	}
}

func TestDidCloseCancelsLintAndPrunesDiagnosticStore(t *testing.T) {
	s := NewServer(nil, cflog.NewLogger(false))
	defer s.Close()

	docURI := uri.File(filepath.Join(t.TempDir(), "CloseMe.cfc"))
	s.setDocument(docURI, "component { function a() {} }")
	s.diagnosticsOpened(context.Background(), docURI)
	s.diagnosticsRan(docURI, sourceLint)
	s.storeDiagnostics(docURI, sourceLint, []protocol.Diagnostic{{Message: protocol.String("x")}})

	scanCtx, finish := s.beginLintScan(context.Background(), docURI)
	defer finish()

	raw, err := json.Marshal(protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidClose(context.Background(), raw); err != nil {
		t.Fatalf("handleDidClose failed: %v", err)
	}

	if scanCtx.Err() == nil {
		t.Fatal("expected handleDidClose to cancel in-flight lint scan")
	}

	s.diag.mu.Lock()
	remaining := len(s.diag.files)
	s.diag.mu.Unlock()

	if remaining != 0 {
		t.Fatalf("expected diagnosticStore.files pruned after didClose, got %d entries", remaining)
	}
}

func TestSharedIndexInitialSkipsAlreadyIndexedFiles(t *testing.T) {
	dir := t.TempDir()
	cfc := filepath.Join(dir, "Sample.cfc")

	if err := os.WriteFile(cfc, []byte("component { function hello() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	fileURI := uri.File(cfc)

	shared := index.New()
	shared.IndexFile(fileURI, "component { function hello() {} }")

	// Use a second Server sharing the already-populated index and verify
	// indexWorkspaceInitial marks workspaceIndexed without re-reading CFCs
	// already present in the shared index.
	s := NewServer(nil, cflog.NewLogger(false), shared)
	defer s.Close()

	cfs := &countingFS{}
	s.WorkspaceFolders = []string{dir}
	s.FS = cfs

	s.indexWorkspaceInitial()

	if !s.workspaceIndexed.Load() {
		t.Fatal("expected workspaceIndexed to be true")
	}

	if reads := cfs.reads.Load(); reads != 0 {
		t.Fatalf("expected 0 CFC reads when shared index already contains file, got %d", reads)
	}
}
