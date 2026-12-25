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
	write("gone.cfm", `<cfinclude template="old.cfm">`)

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

	if err := os.Remove(filepath.Join(dir, "gone.cfm")); err != nil {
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

	if incs := shared.IncludesForFile(at("gone.cfm")); len(incs) != 0 {
		t.Errorf("gone.cfm still has includes %v, want empty", incs)
	}

	if stamp := shared.DiskStampOf(at("gone.cfm")); stamp != (index.DiskStamp{}) {
		t.Errorf("gone.cfm still has disk stamp %+v, want zero", stamp)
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

func TestWorkspaceSymbolLongQueryRanksExactFirstAndCaps(t *testing.T) {
	s := NewServer(nil, cflog.NewLogger(false))
	defer s.Close()

	fileURI := uri.File(filepath.Join(t.TempDir(), "Many.cfc"))

	funcs := make([]parser.FunctionDef, 0, workspaceSymbolLongQueryLimit+12)
	for i := range workspaceSymbolLongQueryLimit + 10 {
		funcs = append(funcs, parser.FunctionDef{
			Name: "zz_find_" + string(rune('a'+(i%26))) + "_" + string(rune('0'+(i/26)%10)) + "_" + string(rune('0'+(i/260)%10)) + "_" + string(rune('0'+(i/2600)%10)),
			URI:  fileURI,
		})
	}

	funcs = append(funcs,
		parser.FunctionDef{Name: "findExact", URI: fileURI},
		parser.FunctionDef{Name: "find", URI: fileURI},
	)

	s.index.IndexFileFromResult(fileURI, funcs, nil)

	raw, err := json.Marshal(protocol.WorkspaceSymbolParams{Query: "find"})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleWorkspaceSymbol(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleWorkspaceSymbol failed: %v", err)
	}

	syms, ok := res.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("unexpected result type %T", res)
	}

	if len(syms) != workspaceSymbolLongQueryLimit {
		t.Fatalf("got %d symbols, want cap %d", len(syms), workspaceSymbolLongQueryLimit)
	}

	if syms[0].Name != "find" {
		t.Fatalf("first ranked symbol = %q, want exact match %q", syms[0].Name, "find")
	}

	if syms[1].Name != "findExact" {
		t.Fatalf("second ranked symbol = %q, want prefix match %q", syms[1].Name, "findExact")
	}
}

func TestCompletionFromCacheCachesInheritedAndOmitsBuiltinsFromCompCache(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "Base.cfc")
	childPath := filepath.Join(dir, "Child.cfc")

	baseSrc := "component { function baseOnly() {} function sharedName() {} }"
	childSrc := "component extends=\"Base\" { function sharedName() {} function childOnly() {} }"

	if err := os.WriteFile(basePath, []byte(baseSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(childPath, []byte(childSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewServer(nil, cflog.NewLogger(false))
	defer s.Close()

	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	childURI := uri.File(childPath)
	s.setDocument(childURI, childSrc)
	s.rebuildFileCompletionCache(childURI)

	cachedFile := s.compCache.GetFile(childURI)
	if cachedFile == nil {
		t.Fatal("expected non-nil per-file completion cache entry")
	}

	if len(cachedFile) >= len(getBuiltinFuncItems()) {
		t.Fatalf("expected compCache.GetFile to omit static builtins, got %d items", len(cachedFile))
	}

	items := s.completionFromCache(childURI, 0)
	hasLabel := func(want string) bool {
		for i := range items {
			if items[i].Label == want {
				return true
			}
		}

		return false
	}

	for _, want := range []string{"arrayLen", "childOnly", "sharedName", "baseOnly"} {
		if !hasLabel(want) {
			t.Errorf("completionFromCache missing %q", want)
		}
	}

	s.mu.RLock()
	_, cached := s.inheritedCache[childURI]
	s.mu.RUnlock()

	if !cached {
		t.Fatal("expected inheritedCache entry to be populated for open document")
	}

	closeRaw, err := json.Marshal(protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: childURI},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidClose(context.Background(), closeRaw); err != nil {
		t.Fatal(err)
	}

	s.mu.RLock()
	_, stillCached := s.inheritedCache[childURI]
	s.mu.RUnlock()

	if stillCached {
		t.Fatal("expected handleDidClose to evict inheritedCache entry")
	}
}

func TestDidSaveClearsEditedDocsAndUpdatesSharedStamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Saved.cfc")
	v1 := "component { function v1() {} }"
	v2 := "component { function v2() {} }"

	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}

	shared := index.New()

	s := NewServer(nil, cflog.NewLogger(false), shared)
	defer s.Close()

	s.WorkspaceFolders = []string{dir}
	s.indexWorkspaceInitial()

	docURI := uri.File(path)
	s.setDocument(docURI, v2)
	s.mu.Lock()
	s.editedDocs[docURI] = true
	s.mu.Unlock()

	if err := os.WriteFile(path, []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}

	saveRaw, err := json.Marshal(protocol.DidSaveTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidSave(context.Background(), saveRaw); err != nil {
		t.Fatalf("handleDidSave failed: %v", err)
	}

	s.mu.RLock()
	stillEdited := s.editedDocs[docURI]
	s.mu.RUnlock()

	if stillEdited {
		t.Fatal("expected handleDidSave to clear editedDocs")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := shared.DiskStampOf(docURI), index.StampOf(info); got != want {
		t.Fatalf("shared DiskStamp after didSave = %+v, want %+v", got, want)
	}
}

func TestTypeHierarchyDeduplicatesSupertypesAndSubtypes(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "Base.cfc")
	childPath := filepath.Join(dir, "Child.cfc")

	if err := os.WriteFile(basePath, []byte("component { function a() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(childPath, []byte(`component extends="Base" implements="Base" { function b() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewServer(nil, cflog.NewLogger(false))
	defer s.Close()

	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	supRaw, err := json.Marshal(protocol.TypeHierarchySupertypesParams{
		Item: protocol.TypeHierarchyItem{Name: "Child", URI: uri.File(childPath)},
	})
	if err != nil {
		t.Fatal(err)
	}

	supRes, err := s.handleTypeHierarchySupertypes(context.Background(), supRaw)
	if err != nil {
		t.Fatal(err)
	}

	supertypes, ok := supRes.([]protocol.TypeHierarchyItem)
	if !ok {
		t.Fatalf("unexpected supertypes type %T", supRes)
	}

	if len(supertypes) != 1 {
		t.Fatalf("got %d supertypes, want 1 deduplicated item: %+v", len(supertypes), supertypes)
	}

	subRaw, err := json.Marshal(protocol.TypeHierarchySubtypesParams{
		Item: protocol.TypeHierarchyItem{Name: "Base", URI: uri.File(basePath)},
	})
	if err != nil {
		t.Fatal(err)
	}

	subRes, err := s.handleTypeHierarchySubtypes(context.Background(), subRaw)
	if err != nil {
		t.Fatal(err)
	}

	subtypes, ok := subRes.([]protocol.TypeHierarchyItem)
	if !ok {
		t.Fatalf("unexpected subtypes type %T", subRes)
	}

	if len(subtypes) != 1 {
		t.Fatalf("got %d subtypes, want 1 deduplicated item: %+v", len(subtypes), subtypes)
	}
}

func TestServerCloseAbortsInitLinterAndIndex(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Sample.cfc"), []byte("component { function a() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewServer(nil, cflog.NewLogger(false))
	cfs := &countingFS{}
	s.WorkspaceFolders = []string{dir}
	s.FS = cfs

	s.Close()
	s.indexWorkspaceOnce(false)
	s.initLinter()

	if s.workspaceIndexed.Load() {
		t.Fatal("expected indexWorkspaceOnce to abort on closed server")
	}

	if reads := cfs.reads.Load(); reads != 0 {
		t.Fatalf("expected 0 reads after Close(), got %d", reads)
	}

	s.mu.RLock()
	linter := s.linter
	s.mu.RUnlock()

	if linter != nil {
		t.Fatal("expected initLinter to leave s.linter nil after Close()")
	}
}
