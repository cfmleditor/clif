package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// TestCodeActionsOfferTheWorkspaceReports covers the only way a client such as
// Zed, which cannot run a server command itself, reaches the workspace scan and
// the report exports: they are offered with the cursor on a word and on blank
// space alike.
func TestCodeActionsOfferTheWorkspaceReports(t *testing.T) {
	srv := newTestServer()
	docURI := uri.URI("file:///test.cfc")
	srv.setDocument(docURI, "component {\n\n\tfunction f() {\n\t\tGetReport();\n\t}\n}\n")

	for _, pos := range []protocol.Position{{Line: 3, Character: 4}, {Line: 1, Character: 0}} {
		req := makeCall(t, protocol.MethodTextDocumentCodeAction, protocol.CodeActionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Range:        protocol.Range{Start: pos},
		})

		res, err := srv.handleCodeAction(context.Background(), req)
		if err != nil {
			t.Fatalf("handleCodeAction: %v", err)
		}

		actions, _ := res.([]protocol.CodeAction)

		var commands []string
		for _, a := range actions {
			commands = append(commands, a.Command.Command)
		}

		for _, want := range []string{"clif.scanWorkspace", "clif.exportUnresolved", "clif.exportLint"} {
			if !slices.Contains(commands, want) {
				t.Errorf("line %d: %s not offered; got %v", pos.Line, want, commands)
			}
		}
	}
}

// codeActionsFor asks for the actions at the start of docURI, limited to only.
func codeActionsFor(t *testing.T, srv *Server, docURI uri.URI, only ...protocol.CodeActionKind) []protocol.CodeAction {
	t.Helper()

	req := makeCall(t, protocol.MethodTextDocumentCodeAction, protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Context:      protocol.CodeActionContext{Only: only},
	})

	res, err := srv.handleCodeAction(context.Background(), req)
	if err != nil {
		t.Fatalf("handleCodeAction: %v", err)
	}

	actions, _ := res.([]protocol.CodeAction)

	return actions
}

// The server's views and housekeeping are source actions: the only way a
// client with no picker for server commands (Zed) reaches them, kept out of a
// quick-fix menu (VS Code lists source actions apart). Each names a command
// the server advertises, and the server runs it with the arguments given.
func TestCodeActionsOfferTheServersViewsAsSourceActions(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer()
	srv.addWorkspaceRoot(dir)

	path := filepath.Join(dir, "test.cfc")
	if err := os.WriteFile(path, []byte("component {\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	docURI := uri.File(path)
	srv.setDocument(docURI, "component {\n}\n")

	advertised := srv.capabilities().ExecuteCommandProvider.Commands

	var source []protocol.CodeAction

	for _, a := range codeActionsFor(t, srv, docURI) {
		if a.Kind != nil && *a.Kind == sourceClifKind {
			source = append(source, a)
		}
	}

	var commands []string
	for _, a := range source {
		commands = append(commands, a.Command.Command)
	}

	for _, want := range []string{
		"clif.openActiveApplicationFile", "clif.showFileIndex", "clif.showResolvers", "clif.showConnections",
		"clif.reindex", "clif.generateCodeMap", "clif.showCodeMapStats",
	} {
		if !slices.Contains(commands, want) {
			t.Errorf("%s is not offered as a source action; got %v", want, commands)
		}
	}

	for _, a := range source {
		if !slices.Contains(advertised, a.Command.Command) {
			t.Errorf("%q runs %s, which the server does not advertise", a.Title, a.Command.Command)
		}

		req := makeCall(t, protocol.MethodWorkspaceExecuteCommand, protocol.ExecuteCommandParams{
			Command: a.Command.Command, Arguments: a.Command.Arguments,
		})

		result, err := srv.handleExecuteCommand(t.Context(), req)
		if err != nil {
			t.Errorf("%q: the server refuses its own arguments: %v", a.Title, err)
		}

		// The map is written in the background, which the server has nothing
		// to wait on; t.TempDir's removal, racing that write, failed with
		// "directory not empty". Cleanups run last first, so this wait comes
		// before it.
		if m, ok := result.(map[string]any); ok {
			if out, ok := m["path"].(string); ok {
				t.Cleanup(func() { waitForFile(out) })
			}
		}
	}

	for _, a := range codeActionsFor(t, srv, docURI, protocol.CodeActionKindQuickFix) {
		if a.Kind != nil && *a.Kind == sourceClifKind {
			t.Errorf("%q answers a request for quick fixes", a.Title)
		}
	}

	if got := codeActionsFor(t, srv, docURI, protocol.CodeActionKindSource); len(got) != len(source) {
		t.Errorf("a request for source actions got %d actions, want the %d source.clif ones", len(got), len(source))
	}
}

// waitForFile waits, a while at most, for path to exist.
func waitForFile(path string) {
	for range 50 {
		if _, err := os.Stat(path); err == nil {
			return
		}

		time.Sleep(100 * time.Millisecond)
	}
}
