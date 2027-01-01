package supervise

import (
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

func TestFromEditorDoesNotDuplicateInitializeBeforeReplayReadsIt(t *testing.T) {
	t.Parallel()

	s := &supervisor{
		restarting:    true,
		initRead:      false,
		editorPending: map[jsonrpc2.ID]string{},
		serverPending: map[jsonrpc2.ID]pendingServerCall{},
		configuring:   map[jsonrpc2.ID]bool{},
		registering:   map[jsonrpc2.ID][]string{},
		registered:    map[string]bool{},
		docs:          map[string]*document{},
	}

	call := jsonrpc2.NewCall(jsonrpc2.NewNumberID(1), protocol.MethodInitialize, jsonrpc2.RawMessage(`{}`))

	out, stream, _ := s.fromEditor(call)
	if out != nil || stream != nil {
		t.Fatalf("expected nil out/stream while restarting before replay reads initParams, got %v / %v", out, stream)
	}

	if len(s.queue) != 0 {
		t.Fatalf("expected initialize not to be queued before replay reads initParams, got queue len %d", len(s.queue))
	}

	if s.initParams == nil {
		t.Fatal("expected initParams to be recorded for replay")
	}
}
