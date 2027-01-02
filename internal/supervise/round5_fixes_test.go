package supervise

import (
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

func TestRound5_WithoutReplayedStateDropsQueuedResponses(t *testing.T) {
	t.Parallel()

	resp := jsonrpc2.NewResponse(jsonrpc2.NewNumberID(7), jsonrpc2.RawMessage(`{"ok":true}`), nil)
	call := jsonrpc2.NewCall(jsonrpc2.NewNumberID(8), protocol.MethodTextDocumentHover, nil)
	notif := jsonrpc2.NewNotification(protocol.MethodTextDocumentDidOpen, nil)

	got := withoutReplayedState([]jsonrpc2.Message{resp, call, notif})
	if len(got) != 1 || got[0] != call {
		t.Fatalf("withoutReplayedState retained %d messages (%v), want only the call", len(got), got)
	}
}
