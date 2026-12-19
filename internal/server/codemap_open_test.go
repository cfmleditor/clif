package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// A code map built with open asks the editor to show it with a
// window/showDocument request. It was sent as a notification, which the
// protocol has no such thing as: VS Code's client, whose Generate Code Map asks
// for open, dropped it, so the map was written and never opened.
func TestGeneratedCodeMapIsOpenedWithARequest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.cfm"), []byte("<cfset x = 1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	peer := servePipe(t, func(s *Server) { s.addWorkspaceRoot(dir) })

	writeFrame(t, peer, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": protocol.MethodWorkspaceExecuteCommand,
		"params": protocol.ExecuteCommandParams{
			Command:   "clif.generateCodeMap",
			Arguments: lspAnyArgs(map[string]any{"format": "html", "open": true}),
		},
	})

	for {
		frame, err := peer.readFrame()
		if err != nil {
			t.Fatalf("no window/showDocument arrived: %v", err)
		}

		var msg map[string]jsontext.Value
		if err := json.Unmarshal(frame, &msg); err != nil {
			t.Fatal(err)
		}

		if string(msg["method"]) != `"`+protocol.MethodWindowShowDocument+`"` {
			continue
		}

		id, isRequest := msg["id"]
		if !isRequest {
			t.Fatalf("window/showDocument was sent as a notification, which a client drops: %s", frame)
		}

		var params protocol.ShowDocumentParams
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			t.Fatal(err)
		}

		if !strings.HasSuffix(string(params.URI), ".html") || params.External == nil || !*params.External {
			t.Errorf("expected the map's HTML, opened outside the editor; got %+v", params)
		}

		writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"success": true}})

		return
	}
}
