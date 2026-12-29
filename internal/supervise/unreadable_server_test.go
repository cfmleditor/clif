package supervise

import (
	"context"
	"io"
	"sync/atomic"
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// garbling is a fake server the first reads of whose output fail with errs.
type garbling struct {
	*fakeServer

	stream jsonrpc2.Stream
}

func (g *garbling) Stream() jsonrpc2.Stream { return g.stream }

// runGarbling supervises a server whose first process's output fails to read
// with errs, and gives how many processes were started.
func runGarbling(t *testing.T, editorEnd jsonrpc2.Stream, errs ...error) (<-chan int, *atomic.Int32) {
	t.Helper()

	started := &atomic.Int32{}
	done := make(chan int, 1)
	opts := Options{Editor: editorEnd, Start: func() (Child, error) {
		f := startFake(behaviour{})
		if started.Add(1) > 1 {
			return f, nil
		}

		return &garbling{fakeServer: f, stream: &unreadable{Stream: f.stream, errs: errs}}, nil
	}}

	go func() { done <- Run(context.Background(), opts) }()

	return done, started
}

// One message of the server's that cannot be read is left out: the relay stopped
// there, with the server still running, and the editor heard nothing more.
func TestAnUnreadableMessageFromTheServerIsSkipped(t *testing.T) {
	e, editorEnd := newEditor(t, 64)
	done, started := runGarbling(t, editorEnd, jsonrpc2.ErrParse, jsonrpc2.ErrInvalidRequest)

	e.start()

	if code := endSession(t, e, done, 2); code != 0 || started.Load() != 1 {
		t.Errorf("exit code %d after %d servers, want 0 after 1", code, started.Load())
	}
}

// A server whose output cannot be read at all is replaced, not waited for.
func TestAServerWhoseOutputBreaksIsReplaced(t *testing.T) {
	e, editorEnd := newEditor(t, 64)
	done, started := runGarbling(t, editorEnd, io.ErrUnexpectedEOF)

	e.start()
	e.notify(protocol.MethodTextDocumentDidOpen, `{"textDocument":{"uri":"file:///a.cfm","languageId":"cfml","version":1,"text":"x"}}`)

	if code := endSession(t, e, done, 2); code != 0 || started.Load() != 2 {
		t.Errorf("exit code %d after %d servers, want 0 after 2", code, started.Load())
	}
}
