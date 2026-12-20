package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// A request the server understood and could not answer fails with
// RequestFailed. jsonrpc2 writes a plain Go error with code 0, which neither
// JSON-RPC nor the protocol defines, and every refusal went out that way: an
// unknown command, a rename refused, a command missing its document.
func TestAFailedRequestSaysRequestFailed(t *testing.T) {
	peer := servePipe(t, func(*Server) {})

	writeFrame(t, peer, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": protocol.MethodWorkspaceExecuteCommand,
		"params": protocol.ExecuteCommandParams{Command: "clif.noSuchCommand"},
	})

	msg := responseTo(t, peer, 1)

	var wire struct {
		Code    int64  `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(msg["error"], &wire); err != nil {
		t.Fatalf("want an error, got %s", msg["error"])
	}

	if wire.Code != int64(protocol.LSPErrorCodesRequestFailed) || wire.Message != "unknown command: clif.noSuchCommand" {
		t.Errorf("got code %d %q, want RequestFailed (%d) with the handler's message", wire.Code, wire.Message, protocol.LSPErrorCodesRequestFailed)
	}
}

// An error that already has a code keeps it: a cancelled request is
// RequestCancelled, not RequestFailed.
func TestACodedErrorKeepsItsCode(t *testing.T) {
	plain := errors.New("plain")
	for _, tc := range []struct {
		err  error
		want jsonrpc2.Code
	}{
		{plain, jsonrpc2.Code(protocol.LSPErrorCodesRequestFailed)},
		{protocol.ErrRequestCancelled, protocol.CodeRequestCancelled},
		{jsonrpc2.Errorf(jsonrpc2.InternalError, "boom"), jsonrpc2.InternalError},
	} {
		h := coded(func(context.Context, *jsonrpc2.Request) (any, error) { return nil, tc.err })

		_, err := h(t.Context(), nil)

		var wire *jsonrpc2.Error
		if !errors.As(err, &wire) || wire.Code != tc.want || wire.Message != tc.err.Error() {
			t.Errorf("%v: got %v, want code %d with its message", tc.err, err, tc.want)
		}
	}

	h := coded(func(context.Context, *jsonrpc2.Request) (any, error) { return "ok", nil })
	if result, err := h(t.Context(), nil); result != "ok" || err != nil {
		t.Errorf("a success passes through: %v %v", result, err)
	}
}

// A handler that panics answers InternalError, which is what it is, rather
// than RequestFailed. A server without its document locks panics on a document
// request: writing to a nil map, not dereferencing nil, which on Windows can
// corrupt memory when recovered (golang/go#81238).
func TestAPanickingHandlerSaysInternalError(t *testing.T) {
	peer := servePipe(t, func(s *Server) { s.docLocks = nil })

	writeFrame(t, peer, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": protocol.MethodTextDocumentDocumentSymbol,
		"params": map[string]any{"textDocument": map[string]any{"uri": "file:///a.cfc"}},
	})

	msg := responseTo(t, peer, 1)

	var wire struct {
		Code int64 `json:"code"`
	}
	if err := json.Unmarshal(msg["error"], &wire); err != nil || wire.Code != int64(jsonrpc2.InternalError) {
		t.Fatalf("got %s, want InternalError (%d) from a handler that panicked", msg["error"], jsonrpc2.InternalError)
	}
}
