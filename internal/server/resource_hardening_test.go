package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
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
	names sync.Map // the paths read
}

func (f *countingFS) count(name string) {
	f.reads.Add(1)
	f.names.Store(name, true)
}

func (f *countingFS) ReadFile(name string) ([]byte, error) {
	f.count(name)

	return f.OS.ReadFile(name)
}

func (f *countingFS) ReadFileString(name string) (string, error) {
	f.count(name)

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

	first := NewServer(nil, cflog.NewLogger(false), shared)
	defer first.Close()

	first.WorkspaceFolders = []string{dir}
	first.indexWorkspace()

	if !shared.HasFile(fileURI) {
		t.Fatal("the first session did not index the file")
	}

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

// Nothing told the index of these changes: the editor that watched the files had
// closed, and what kept the daemon running does not watch them. A session joining
// it reads what changed, and only that.
func TestAJoiningSessionReadsWhatChangedOnDisk(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) uri.URI { return uri.File(filepath.Join(dir, name)) }
	write := func(name, text string) {
		t.Helper()

		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("Same.cfc", "component { function same() {} }")
	write("Changed.cfc", "component { function before() {} }")
	write("Gone.cfc", "component { function gone() {} }")
	write("same.cfm", `<cfinclude template="a.cfm">`)
	write("changed.cfm", `<cfinclude template="a.cfm">`)

	shared := index.New()

	first := NewServer(nil, cflog.NewLogger(false), shared)
	first.WorkspaceFolders = []string{dir}
	first.indexWorkspaceInitial()
	first.Close()

	write("Changed.cfc", "component { function afterwards() {} }")
	write("changed.cfm", `<cfinclude template="other.cfm">`)
	write("New.cfc", "component { function added() {} }")

	if err := os.Remove(filepath.Join(dir, "Gone.cfc")); err != nil {
		t.Fatal(err)
	}

	second := NewServer(nil, cflog.NewLogger(false), shared)
	defer second.Close()

	cfs := &countingFS{}
	second.WorkspaceFolders = []string{dir}
	second.FS = cfs
	second.indexWorkspaceInitial()

	for name, want := range map[string]string{"Same.cfc": "same", "Changed.cfc": "afterwards", "New.cfc": "added"} {
		if shared.FunctionInFile(at(name), want) == nil {
			t.Errorf("%s: %s is not indexed", name, want)
		}
	}

	if shared.FunctionInFile(at("Changed.cfc"), "before") != nil {
		t.Error("Changed.cfc still has the function it lost")
	}

	if shared.HasFile(at("Gone.cfc")) {
		t.Error("Gone.cfc is still indexed")
	}

	if incs := shared.IncludesForFile(at("changed.cfm")); len(incs) != 1 || incs[0] != "other.cfm" {
		t.Errorf("changed.cfm includes %v, want other.cfm", incs)
	}

	for name, want := range map[string]bool{
		"Same.cfc": false, "same.cfm": false, "Changed.cfc": true, "changed.cfm": true, "New.cfc": true,
	} {
		if _, read := cfs.names.Load(filepath.Join(dir, name)); read != want {
			t.Errorf("%s read: %v, want %v", name, read, want)
		}
	}
}
