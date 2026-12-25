package supervise

import (
	"context"
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// unreadable is a stream whose first reads fail with errs, as a frame whose
// body is not JSON-RPC does.
type unreadable struct {
	jsonrpc2.Stream

	errs []error
}

func (u *unreadable) Read(ctx context.Context) (jsonrpc2.Message, int64, error) {
	if len(u.errs) > 0 {
		err := u.errs[0]
		u.errs = u.errs[1:]

		return nil, 0, err
	}

	return u.Stream.Read(ctx)
}

// One message that cannot be read ended the editor's session, with no restart.
func TestAnUnreadableMessageDoesNotEndTheSession(t *testing.T) {
	e, editorEnd := newEditor(t, 64)
	done := run(t, &unreadable{Stream: editorEnd, errs: []error{jsonrpc2.ErrParse, jsonrpc2.ErrInvalidRequest}}, &servers{plan: []behaviour{{}}}, Options{})

	e.start()
	e.notify(protocol.MethodTextDocumentDidOpen, `{"textDocument":{"uri":"file:///a.cfm","languageId":"cfml","version":1,"text":"x"}}`)

	if code := endSession(t, e, done, 2); code != 0 {
		t.Fatalf("exit code %d, want 0", code)
	}
}
