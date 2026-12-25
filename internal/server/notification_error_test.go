package server

import (
	"encoding/json/jsontext"
	"testing"

	"go.lsp.dev/protocol"
)

// jsonrpc2 closes the connection when a notification's handler returns an
// error, so one that cannot be read, or that panics, ended the session.
func TestABadNotificationDoesNotEndTheSession(t *testing.T) {
	const doc = `{"textDocument":{"uri":"file:///ws/N.cfc","languageId":"cfml","version":1,"text":"component {\n\n}"}}`

	for _, c := range []struct{ name, method, params string }{
		{"open", protocol.MethodTextDocumentDidOpen, `{"textDocument":{"uri":null,"text":5}}`},
		{"change", protocol.MethodTextDocumentDidChange, `5`},
		{"close", protocol.MethodTextDocumentDidClose, `{"textDocument":{"uri":5}}`},
		{"save", protocol.MethodTextDocumentDidSave, `{"textDocument":{"uri":null}}`},
		{"watched files", protocol.MethodWorkspaceDidChangeWatchedFiles, `5`},
		{"configuration", protocol.MethodWorkspaceDidChangeConfiguration, `5`},
		{"folders", protocol.MethodWorkspaceDidChangeWorkspaceFolders, `5`},
		{"renamed files", protocol.MethodWorkspaceDidRenameFiles, `5`},
		{"initialized", protocol.MethodInitialized, `5`},
		{"unknown", "nope/nope", `5`},
		// With no index, opening a document panics.
		{"a panic", protocol.MethodTextDocumentDidOpen, doc},
	} {
		t.Run(c.name, func(t *testing.T) {
			peer := servePipe(t, func(s *Server) {
				if c.name == "a panic" {
					s.index = nil
				}
			})

			writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "method": c.method, "params": jsontext.Value(c.params)})
			writeFrame(t, peer, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": protocol.MethodTextDocumentFoldingRange,
				"params": map[string]any{"textDocument": map[string]any{"uri": "file:///ws/N.cfc"}},
			})

			if msg := responseTo(t, peer, 1); msg["result"] == nil {
				t.Errorf("answered %s", msg["error"])
			}
		})
	}
}
