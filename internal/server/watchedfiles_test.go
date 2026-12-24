package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func writeCFC(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileEvent(path string, kind protocol.FileChangeType) protocol.FileEvent {
	return protocol.FileEvent{URI: uri.File(path), Type: kind}
}

// indexedNames reports the files the index holds a function of this name in.
func indexedCount(t *testing.T, s *Server, name string) int {
	t.Helper()

	return len(s.index.Lookup(name))
}

// TestWatchedFileCreateIsIndexed covers a component that did not exist when
// indexWorkspace ran — a branch switch that adds a file, or codegen output.
func TestWatchedFileCreateIsIndexed(t *testing.T) {
	dir := t.TempDir()

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}

	path := filepath.Join(dir, "New.cfc")
	writeCFC(t, path, "component {\n\tfunction freshlyAdded() {}\n}\n")

	if got := indexedCount(t, srv, "freshlyAdded"); got != 0 {
		t.Fatalf("precondition: index already holds freshlyAdded (%d)", got)
	}

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeCreated)})

	if got := indexedCount(t, srv, "freshlyAdded"); got != 1 {
		t.Errorf("after create event: freshlyAdded indexed %d times, want 1", got)
	}
}

// TestWatchedFileChangeReplacesTheOldEntries is the git-checkout case: the file
// on disk is not the file that was indexed at startup. The old function must go
// as well as the new one arriving — an index that only ever grows answers
// go-to-definition with a function that no longer exists.
func TestWatchedFileChangeReplacesTheOldEntries(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "Svc.cfc")
	writeCFC(t, path, "component {\n\tfunction beforeCheckout() {}\n}\n")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	if got := indexedCount(t, srv, "beforeCheckout"); got != 1 {
		t.Fatalf("precondition: beforeCheckout indexed %d times, want 1", got)
	}

	writeCFC(t, path, "component {\n\tfunction afterCheckout() {}\n}\n")
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})

	if got := indexedCount(t, srv, "afterCheckout"); got != 1 {
		t.Errorf("afterCheckout indexed %d times, want 1", got)
	}

	if got := indexedCount(t, srv, "beforeCheckout"); got != 0 {
		t.Errorf("beforeCheckout still indexed %d times after the file stopped declaring it", got)
	}
}

func TestWatchedBinaryReplacementClearsOldDefinitions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Svc.cfc")
	writeCFC(t, path, "component { function beforeReplacement() {} }")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	if got := indexedCount(t, srv, "beforeReplacement"); got != 1 {
		t.Fatalf("before replacement: indexed %d definitions, want 1", got)
	}

	changed := []protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)}
	writeCFC(t, path, "\x00\x01\x02")
	srv.applyWatchedFileChanges(changed)

	if got := indexedCount(t, srv, "beforeReplacement"); got != 0 {
		t.Errorf("after binary replacement: %d old definitions remain", got)
	}

	writeCFC(t, path, "component { function afterReplacement() {} }")
	srv.applyWatchedFileChanges(changed)

	if got := indexedCount(t, srv, "afterReplacement"); got != 1 {
		t.Errorf("after restoring text: indexed %d definitions, want 1", got)
	}
}

// TestWatchedFileDeleteRemovesFromIndex covers a file deleted on disk, and with
// it the ORM entity registration keyed by its name.
func TestWatchedFileDeleteRemovesFromIndex(t *testing.T) {
	dir := t.TempDir()

	writeCFC(t, filepath.Join(dir, "Application.cfc"), "component {\n\tthis.ormEnabled = true;\n}\n")

	path := filepath.Join(dir, "Gone.cfc")
	writeCFC(t, path, "component persistent=\"true\" {\n\tfunction willVanish() {}\n}\n")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	if got := indexedCount(t, srv, "willVanish"); got != 1 {
		t.Fatalf("precondition: willVanish indexed %d times, want 1", got)
	}

	// Asserted rather than assumed: if the fixture stopped registering an
	// entity, the check below would pass for the wrong reason.
	if len(srv.index.EntityCandidates("Gone")) == 0 {
		t.Fatal("precondition: Gone was not registered as an ORM entity")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeDeleted)})

	if got := indexedCount(t, srv, "willVanish"); got != 0 {
		t.Errorf("willVanish still indexed %d times after its file was deleted", got)
	}

	if len(srv.index.EntityCandidates("Gone")) != 0 {
		t.Error("ORM entity Gone still registered after its file was deleted")
	}
}

// TestARenamedEntityIsNotKeptUnderItsOldName: the server registered an
// entity with SetEntity on every index and never dropped one, so a file whose
// entityname changed stayed registered under the old name, and its file name
// was filed as a declared entity name beside it.
func TestARenamedEntityIsNotKeptUnderItsOldName(t *testing.T) {
	dir := t.TempDir()

	writeCFC(t, filepath.Join(dir, "Application.cfc"), "component {\n\tthis.ormEnabled = true;\n}\n")

	path := filepath.Join(dir, "Writer.cfc")
	writeCFC(t, path, "component persistent=\"true\" entityName=\"Author\" {}\n")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	if len(srv.index.NamedEntities("Author")) != 1 {
		t.Fatal("precondition: Author was not registered as an ORM entity")
	}

	if got := srv.index.NamedEntities("Writer"); len(got) != 0 {
		t.Errorf("the file's name was registered as a declared entity name: %v", got)
	}

	writeCFC(t, path, "component persistent=\"true\" entityName=\"Poet\" {}\n")
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})

	if got := srv.index.NamedEntities("Author"); len(got) != 0 {
		t.Errorf("Author still registered to %v after the file renamed its entity", got)
	}

	if len(srv.index.NamedEntities("Poet")) != 1 {
		t.Error("Poet was not registered after the rename")
	}
}

// TestTheEditorsEntityWritersAgree: an open buffer's reparse
// (reindexFromParseResult) and the workspace walk (applyIndexResult)
// both record the file's entity. The reparse registered one only inside the
// Application's cfcLocation and, once it could drop as well as add, dropped
// what the walk had just registered, so a persistent component outside that
// location came and went with the order the two ran in. It must also replace
// a renamed entity and never file the file's own name as a declared one.
func TestTheEditorsEntityWritersAgree(t *testing.T) {
	dir := t.TempDir()

	writeCFC(t, filepath.Join(dir, "Application.cfc"),
		"component {\n\tthis.ormEnabled = true;\n\tthis.ormSettings = { cfcLocation = \"models\" };\n}\n")

	if err := os.MkdirAll(filepath.Join(dir, "other"), 0o750); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "other", "Writer.cfc")
	docURI := cfpath.ToURI(path)
	text := "component persistent=\"true\" entityName=\"Author\" {}\n"
	writeCFC(t, path, text)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}

	srv.applyIndexResult(docURI, srv.parseContentForIndex(docURI, text), index.DiskStamp{})
	srv.reindexFromParseResult(docURI, parser.Parse(docURI, text))

	if got := srv.index.NamedEntities("Author"); len(got) != 1 {
		t.Fatalf("after the walk and a reparse, Author is declared by %v, want Writer.cfc", got)
	}

	if got := srv.index.NamedEntities("Writer"); len(got) != 0 {
		t.Errorf("the file's name was registered as a declared entity name: %v", got)
	}

	renamed := "component persistent=\"true\" entityName=\"Poet\" {}\n"
	srv.reindexFromParseResult(docURI, parser.Parse(docURI, renamed))

	if got := srv.index.NamedEntities("Author"); len(got) != 0 {
		t.Errorf("Author still registered to %v after the buffer renamed its entity", got)
	}

	if len(srv.index.NamedEntities("Poet")) != 1 {
		t.Error("Poet was not registered after the buffer renamed its entity")
	}
}

// TestABufferOutsideTheWorkspaceDeclaresNoEntity: a component opened from
// another project is not in the workspace, so its reparse must not register its
// entity in the shared index.
func TestABufferOutsideTheWorkspaceDeclaresNoEntity(t *testing.T) {
	workspace, elsewhere := t.TempDir(), t.TempDir()

	path := filepath.Join(elsewhere, "Writer.cfc")
	docURI := cfpath.ToURI(path)
	text := "component persistent=\"true\" entityName=\"Author\" {}\n"
	writeCFC(t, path, text)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{workspace}

	srv.reindexFromParseResult(docURI, parser.Parse(docURI, text))

	if got := srv.index.EntityCandidates("Author"); len(got) != 0 {
		t.Errorf("a buffer outside the workspace registered Author: %v", got)
	}

	// One the resolver's lazy index registered follows the buffer, since that
	// index never reads the file again.
	srv.index.IndexFile(docURI, text)

	renamed := "component persistent=\"true\" entityName=\"Poet\" {}\n"
	srv.reindexFromParseResult(docURI, parser.Parse(docURI, renamed))

	if got := srv.index.EntityCandidates("Author"); len(got) != 0 {
		t.Errorf("a lazily indexed file outside the workspace kept Author after its buffer renamed it: %v", got)
	}

	if got := srv.index.EntityCandidates("Poet"); len(got) != 1 {
		t.Errorf("a lazily indexed file outside the workspace did not take Poet: %v", got)
	}
}

// TestWatchedFileChangeSkipsOpenDocuments: the editor's buffer outranks disk.
// A watcher event for an open file is either the editor's own save, which
// didSave already handled, or an external change the editor will reload and
// report itself — reading disk here can only file older content.
func TestWatchedFileChangeSkipsOpenDocuments(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "Open.cfc")
	writeCFC(t, path, "component {\n\tfunction onDisk() {}\n}\n")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}

	docURI := uri.File(path)
	srv.setDocument(docURI, "component {\n\tfunction inTheBuffer() {}\n}\n")
	srv.reparseDocument(docURI, "component {\n\tfunction inTheBuffer() {}\n}\n")

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})

	if got := indexedCount(t, srv, "inTheBuffer"); got != 1 {
		t.Errorf("buffer function inTheBuffer indexed %d times, want 1 — disk overwrote the open buffer", got)
	}

	if got := indexedCount(t, srv, "onDisk"); got != 0 {
		t.Errorf("disk function onDisk indexed %d times, want 0 — an open document was read from disk", got)
	}
}

func TestOpenBufferDiskMetadataFollowsSaveAndWatcherEvents(t *testing.T) {
	const (
		dispatch = `component { function mode(value="self") { if (arguments.value eq "query") { return q; } else { return this; } } }`
		buffer   = `component { function inBuffer() {} }`
	)

	dir := t.TempDir()
	path := filepath.Join(dir, "Modes.cfc")
	u := uri.File(path)
	doc := protocol.TextDocumentIdentifier{URI: u}
	plain := strings.Replace(dispatch, `"self"`, `"none"`, 1)
	writeDisk := func(text string) {
		t.Helper()
		writeCFC(t, path, text)

		stamp := time.Unix(1_700_000_000, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	writeDisk(plain)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	ctx := context.Background()

	open := protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: u, Version: 1, Text: buffer},
	}
	if _, err := srv.handleDidOpen(ctx, mustJSON(t, open)); err != nil {
		t.Fatal(err)
	}

	checkBuffer := func(stage string) {
		t.Helper()

		result, err := srv.handleDocumentSymbol(ctx, mustJSON(t, protocol.DocumentSymbolParams{TextDocument: doc}))
		if err != nil {
			t.Fatal(err)
		}

		symbols, ok := result.([]protocol.DocumentSymbol)
		if !ok || len(symbols) != 1 || len(symbols[0].Children) != 1 || symbols[0].Children[0].Name != "inBuffer" {
			t.Fatalf("%s: document symbols = %v, want Modes -> [inBuffer]", stage, result)
		}
	}

	// The saved body determines whether an apparent return is conditional on
	// the self mode, even while the editor indexes different buffer symbols.
	fd := &parser.FunctionDef{URI: u, Name: "mode", ReturnComponent: "$builtin.struct"}
	checkReturn := func(stage, want string) {
		t.Helper()

		if got := srv.getResolver().ReturnComponentOf(fd); got != want {
			t.Fatalf("%s: disk-backed return = %q, want %q", stage, got, want)
		}
	}
	checkReturn("open", "$builtin.struct")

	writeDisk(dispatch)

	changes := []protocol.TextDocumentContentChangeEvent{
		&protocol.TextDocumentContentChangeWholeDocument{Text: buffer + " "},
	}
	if err := callDidChange(t, srv, u, changes); err != nil {
		t.Fatal(err)
	}

	checkBuffer("buffer edit")
	checkReturn("buffer edit before disk notification", "$builtin.struct")

	if _, err := srv.handleDidSave(ctx, mustJSON(t, protocol.DidSaveTextDocumentParams{TextDocument: doc})); err != nil {
		t.Fatal(err)
	}

	checkReturn("save", "")

	writeDisk(plain)
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})
	checkReturn("watched change", "$builtin.struct")

	if indexedCount(t, srv, "inBuffer") != 1 || indexedCount(t, srv, "mode") != 0 {
		t.Fatal("watcher replaced the open buffer's index entries with disk symbols")
	}

	writeDisk(dispatch)
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})
	checkReturn("watched replacement", "")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeDeleted)})
	checkReturn("watched deletion", "$builtin.struct")
	checkBuffer("watched deletion")
	writeDisk(dispatch)
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeCreated)})
	checkReturn("watched recreation", "")
	checkBuffer("watched recreation")
}

// TestWatchedFileDeleteAppliesToOpenDocuments is the deliberate exception to
// the rule above. Content is the editor's to report; existence is not. An entry
// pointing at a path that is gone resolves go-to-definition to nothing and has
// no way back; TestAnOpenDocumentIsIndexedAgainOnceItsFileIsBack has the return.
func TestWatchedFileDeleteAppliesToOpenDocuments(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "Doomed.cfc")
	src := "component {\n\tfunction stillOpen() {}\n}\n"
	writeCFC(t, path, src)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}

	docURI := uri.File(path)
	srv.setDocument(docURI, src)
	srv.reparseDocument(docURI, src)

	if got := indexedCount(t, srv, "stillOpen"); got != 1 {
		t.Fatalf("precondition: stillOpen indexed %d times, want 1", got)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeDeleted)})

	if got := indexedCount(t, srv, "stillOpen"); got != 0 {
		t.Errorf("stillOpen indexed %d times after its file was deleted while open, want 0", got)
	}
}

// TestWatchedFileChangeIgnoresPathsOutsideTheIndexScope: a workspace that has
// narrowed indexing does not want a file indexed just because it changed.
func TestWatchedFileChangeIgnoresPathsOutsideTheIndexScope(t *testing.T) {
	dir := t.TempDir()

	inside := filepath.Join(dir, "in")
	outside := filepath.Join(dir, "out")

	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	srv := newTestServer()
	srv.WorkspaceFolders = []string{inside}

	path := filepath.Join(outside, "Stray.cfc")
	writeCFC(t, path, "component {\n\tfunction outOfScope() {}\n}\n")

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeCreated)})

	if got := indexedCount(t, srv, "outOfScope"); got != 0 {
		t.Errorf("outOfScope indexed %d times, want 0 — a file outside the workspace folders was indexed", got)
	}
}

// TestWatchedFileVanishedBeforeReadIsRemoved: a created-then-deleted file
// inside one batch, or one the watcher caught mid-write, must not leave the
// previous contents indexed as though they were current.
func TestWatchedFileVanishedBeforeReadIsRemoved(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "Flicker.cfc")
	writeCFC(t, path, "component {\n\tfunction wasThere() {}\n}\n")

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()

	if got := indexedCount(t, srv, "wasThere"); got != 1 {
		t.Fatalf("precondition: wasThere indexed %d times, want 1", got)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// A *Changed* event, not a delete — the file is already gone by the time
	// the batch is applied.
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeChanged)})

	if got := indexedCount(t, srv, "wasThere"); got != 0 {
		t.Errorf("wasThere indexed %d times after its file vanished, want 0", got)
	}
}

func TestClientWatchesFiles(t *testing.T) {
	yes, no := true, false

	cases := []struct {
		name string
		caps protocol.ClientCapabilities
		want bool
	}{
		{"no workspace capabilities", protocol.ClientCapabilities{}, false},
		{
			"workspace but no didChangeWatchedFiles",
			protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{}},
			false,
		},
		{
			"didChangeWatchedFiles with no dynamicRegistration",
			protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
				DidChangeWatchedFiles: &protocol.DidChangeWatchedFilesClientCapabilities{},
			}},
			false,
		},
		{
			"dynamicRegistration false",
			protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
				DidChangeWatchedFiles: &protocol.DidChangeWatchedFilesClientCapabilities{DynamicRegistration: &no},
			}},
			false,
		},
		{
			"dynamicRegistration true",
			protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
				DidChangeWatchedFiles: &protocol.DidChangeWatchedFilesClientCapabilities{DynamicRegistration: &yes},
			}},
			true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientWatchesFiles(tc.caps); got != tc.want {
				t.Errorf("clientWatchesFiles = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWatchedMappingIncludesAndSelectedCFConfigRefresh(t *testing.T) {
	dir := t.TempDir()

	files := map[string]string{"Application.cfc": `component {include "paths.cfm";}`, "paths.cfm": `<cfset this.mappings["/app"]="./old">`, "server.json": `{"cfconfig":{"file":"selected.json"}}`, "selected.json": `{"mappings":{"/server":"old"}}`}
	for name, content := range files {
		writeCFC(t, filepath.Join(dir, name), content)
	}

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}

	cfpath.InvalidateAppMappingsCache()

	before := srv.getResolver()
	if got := before.EffectiveMappings(dir); got["app"] != filepath.Join(dir, "old") || got["server"] != filepath.Join(dir, "old") {
		t.Fatalf("initial mappings=%v", got)
	}

	writeCFC(t, filepath.Join(dir, "paths.cfm"), `<cfset this.mappings["/app"]="./changed">`)
	writeCFC(t, filepath.Join(dir, "selected.json"), `{"mappings":{"/server":"changed"}}`)
	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(filepath.Join(dir, "paths.cfm"), protocol.FileChangeTypeChanged), fileEvent(filepath.Join(dir, "selected.json"), protocol.FileChangeTypeChanged)})

	after := srv.getResolver()
	if before == after {
		t.Fatal("resolver not refreshed")
	}

	if got := after.EffectiveMappings(dir); got["app"] != filepath.Join(dir, "changed") || got["server"] != filepath.Join(dir, "changed") {
		t.Fatalf("stale mappings=%v", got)
	}
}

// TestAnOpenDocumentIsIndexedAgainOnceItsFileIsBack: switching to a branch
// without a file and back deletes and creates it while its document is open.
// The deletion took its functions out of the index, and neither the watcher's
// report of the new file nor a save put them back, only an edit did.
func TestAnOpenDocumentIsIndexedAgainOnceItsFileIsBack(t *testing.T) {
	const src = "component {\n\tfunction stillOpen() {}\n}\n"

	for name, back := range map[string]func(*testing.T, *Server, string){
		"watcher": func(_ *testing.T, srv *Server, path string) {
			srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeCreated)})
		},
		"save": func(t *testing.T, srv *Server, path string) {
			t.Helper()

			_, err := srv.handleDidSave(t.Context(), mustJSON(t, protocol.DidSaveTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri.File(path)},
			}))
			if err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "Branch.cfc")
			writeCFC(t, path, src)

			srv := newTestServer()
			srv.WorkspaceFolders = []string{dir}

			docURI := uri.File(path)
			srv.setDocument(docURI, src)
			srv.reparseDocument(docURI, src)

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(path, protocol.FileChangeTypeDeleted)})

			if got := indexedCount(t, srv, "stillOpen"); got != 0 {
				t.Fatalf("precondition: indexed %d times once deleted, want 0", got)
			}

			writeCFC(t, path, src)
			back(t, srv, path)

			if got := indexedCount(t, srv, "stillOpen"); got != 1 {
				t.Errorf("indexed %d times once its file was back, want 1", got)
			}
		})
	}
}
