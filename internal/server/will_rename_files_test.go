package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func TestWillRenameFiles_CapabilityAdvertised(t *testing.T) {
	s := newTestServer()

	ws := s.capabilities().Workspace
	if ws == nil || ws.FileOperations == nil || len(ws.FileOperations.WillRename.Filters) == 0 {
		t.Fatal("expected Workspace.FileOperations.WillRename capability to be advertised")
	}
}

func TestWillRenameFiles_UpdatesComponentAndIncludeReferences(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "models"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "services"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "views"), 0o750); err != nil {
		t.Fatal(err)
	}

	oldCFC := filepath.Join(dir, "models", "User.cfc")
	newCFC := filepath.Join(dir, "models", "Account.cfc")
	oldInclude := filepath.Join(dir, "views", "header.cfm")
	newInclude := filepath.Join(dir, "views", "top_header.cfm")

	if err := os.WriteFile(oldCFC, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(oldInclude, []byte("<h1>Hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	consumerPath := filepath.Join(dir, "services", "UserService.cfc")

	consumerSrc := `import models.User;
component extends="models.User" {
	function make() {
		var a = new models.User();
		var b = createObject("component", "models.User");
		include "../views/header.cfm";
		return a;
	}
}
`
	if err := os.WriteFile(consumerPath, []byte(consumerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	pagePath := filepath.Join(dir, "views", "index.cfm")

	pageSrc := `<cfinclude template="header.cfm">
<cfinclude template="/views/header.cfm">
`
	if err := os.WriteFile(pagePath, []byte(pageSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.clientDocChanges = false

	params := protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{OldURI: string(cfpath.ToURI(oldCFC)), NewURI: string(cfpath.ToURI(newCFC))},
			{OldURI: string(cfpath.ToURI(oldInclude)), NewURI: string(cfpath.ToURI(newInclude))},
		},
	}

	res, err := s.handleWillRenameFiles(context.Background(), mustMarshal(params))
	if err != nil {
		t.Fatalf("handleWillRenameFiles: %v", err)
	}

	we, ok := res.(*protocol.WorkspaceEdit)
	if !ok || we == nil {
		t.Fatalf("expected non-nil WorkspaceEdit, got %#v", res)
	}

	consumerEdits := we.Changes[cfpath.ToURI(consumerPath)]
	if len(consumerEdits) != 5 {
		t.Fatalf("expected 5 edits in UserService.cfc (import, extends, new, createObject, include), got %d: %+v", len(consumerEdits), consumerEdits)
	}

	for i := range 4 {
		if consumerEdits[i].NewText != "models.Account" {
			t.Errorf("edit %d: want models.Account, got %q", i, consumerEdits[i].NewText)
		}
	}

	if consumerEdits[4].NewText != "../views/top_header.cfm" {
		t.Errorf("include edit: want ../views/top_header.cfm, got %q", consumerEdits[4].NewText)
	}

	pageEdits := we.Changes[cfpath.ToURI(pagePath)]
	if len(pageEdits) != 2 {
		t.Fatalf("expected 2 edits in index.cfm, got %d: %+v", len(pageEdits), pageEdits)
	}

	if pageEdits[0].NewText != "top_header.cfm" {
		t.Errorf("relative cfinclude: want top_header.cfm, got %q", pageEdits[0].NewText)
	}

	if pageEdits[1].NewText != "/views/top_header.cfm" {
		t.Errorf("root-relative cfinclude: want /views/top_header.cfm, got %q", pageEdits[1].NewText)
	}
}
