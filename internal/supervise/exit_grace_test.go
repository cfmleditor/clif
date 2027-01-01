package supervise

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// halfClosed is a pipe whose Close ends only what the child reads, as closing a
// child process's stdin does: its output stays readable until it closes that.
type halfClosed struct {
	io.Reader
	io.WriteCloser
}

type hungChild struct {
	stream  jsonrpc2.Stream
	killed  chan struct{}
	out     io.Closer // its output, which ends with the process
	didKill atomic.Bool
}

func (c *hungChild) Stream() jsonrpc2.Stream { return c.stream }
func (c *hungChild) Wait() int {
	<-c.killed

	return 1
}

func (c *hungChild) Kill() {
	if c.didKill.CompareAndSwap(false, true) {
		_ = c.out.Close()

		close(c.killed)
	}
}

func TestSupervisorKillsHungChildAfterEditorDisconnect(t *testing.T) {
	edSide, supSide := net.Pipe()
	childIn, toChild := io.Pipe()
	fromChild, childOut := io.Pipe()

	defer func() { _ = childOut.Close() }()

	// Drain the child's input so writes never block.
	go func() { _, _ = io.Copy(io.Discard, childIn) }()

	child := &hungChild{
		stream: jsonrpc2.NewStream(halfClosed{fromChild, toChild}),
		killed: make(chan struct{}),
		out:    childOut,
	}

	done := make(chan int, 1)

	go func() {
		done <- Run(context.Background(), Options{
			Start:     func() (Child, error) { return child, nil },
			Editor:    jsonrpc2.NewStream(supSide),
			ExitGrace: 50 * time.Millisecond,
		})
	}()

	// Close editor side immediately; child ignores EOF and must be killed after ExitGrace.
	_ = edSide.Close()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor hung waiting for child that ignored stdin EOF")
	}

	if !child.didKill.Load() {
		t.Fatal("expected supervisor to Kill() child after ExitGrace")
	}
}

// A daemon goes on after its own editor closes, for the editors that joined it.
// It says its session is over by closing its output, and is left to end when it
// is done: it used to be killed ExitGrace later, cutting the others off.
func TestSupervisorLeavesAChildThatEndedItsSessionRunning(t *testing.T) {
	edSide, supSide := net.Pipe()
	childIn, toChild := io.Pipe()
	fromChild, childOut := io.Pipe()

	// The daemon: its session ends with its input.
	go func() {
		_, _ = io.Copy(io.Discard, childIn)
		_ = childOut.Close()
	}()

	child := &hungChild{
		stream: jsonrpc2.NewStream(halfClosed{fromChild, toChild}),
		killed: make(chan struct{}),
		out:    childOut,
	}

	done := make(chan int, 1)

	go func() {
		done <- Run(context.Background(), Options{
			Start:     func() (Child, error) { return child, nil },
			Editor:    jsonrpc2.NewStream(supSide),
			ExitGrace: 50 * time.Millisecond,
		})
	}()

	_ = edSide.Close()

	select {
	case <-done:
		t.Fatalf("the supervisor ended while the daemon ran (killed: %v)", child.didKill.Load())
	case <-time.After(500 * time.Millisecond):
	}

	// Its last editor goes, and it exits.
	close(child.killed)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the supervisor did not end with the daemon")
	}

	if child.didKill.Load() {
		t.Fatal("the daemon was killed")
	}
}

func TestSupervisorRestartQueueBounded(t *testing.T) {
	edSide, supSide := net.Pipe()
	defer func() {
		_ = edSide.Close()
		_ = supSide.Close()
	}()

	editorStream := jsonrpc2.NewStream(supSide)
	sup := &supervisor{
		opts:          Options{Editor: editorStream},
		docs:          make(map[string]*document),
		editorPending: make(map[jsonrpc2.ID]string),
		serverPending: make(map[jsonrpc2.ID]pendingServerCall),
		restarting:    true,
	}

	for i := range maxRestartQueue {
		call := jsonrpc2.NewCall(jsonrpc2.NewNumberID(int64(i+1)), "textDocument/hover", nil)

		out, stream, closeAfter := sup.fromEditor(call)
		if out != nil || stream != nil || closeAfter {
			t.Fatalf("call %d unexpectedly forwarded while queue not full", i)
		}
	}

	if got := len(sup.queue); got != maxRestartQueue {
		t.Fatalf("queue len = %d, want %d", got, maxRestartQueue)
	}

	// An excess call gets an immediate ContentModified error response to the
	// editor and is not left dangling in editorPending.
	overflowID := jsonrpc2.NewNumberID(int64(maxRestartQueue + 1))
	overflowCall := jsonrpc2.NewCall(overflowID, "textDocument/hover", nil)

	out, stream, closeAfter := sup.fromEditor(overflowCall)
	if closeAfter || stream != editorStream {
		t.Fatalf("overflow call returned stream=%v closeAfter=%v, want editorStream/false", stream, closeAfter)
	}

	resp, ok := out.(*jsonrpc2.Response)
	if !ok {
		t.Fatalf("overflow reply type = %T, want *jsonrpc2.Response", out)
	}

	if resp.Err() == nil {
		t.Fatal("expected error response for overflow call")
	}

	if _, pending := sup.editorPending[overflowID]; pending {
		t.Fatal("overflow call remained in editorPending")
	}

	// Excess notifications are dropped without growing the queue.
	note := jsonrpc2.NewNotification("$/progress", nil)

	out, stream, _ = sup.fromEditor(note)
	if out != nil || stream != nil {
		t.Fatalf("overflow notification unexpectedly returned out=%v stream=%v", out, stream)
	}

	if got := len(sup.queue); got != maxRestartQueue {
		t.Fatalf("queue grew to %d after overflow, want %d", got, maxRestartQueue)
	}
}

// With the queue full, an edit made after the replay took its snapshot was
// dropped, and the new server's text was no longer the editor's; so were
// shutdown and exit.
func TestAFullRestartQueueKeepsWhatChangesTheSession(t *testing.T) {
	sup := &supervisor{
		docs:          map[string]*document{},
		editorPending: map[jsonrpc2.ID]string{},
		serverPending: map[jsonrpc2.ID]pendingServerCall{},
		restarting:    true,
		snapshot:      true,
		queue:         make([]jsonrpc2.Message, maxRestartQueue),
	}

	change := jsonrpc2.RawMessage(`{"textDocument":{"uri":"file:///a.cfc","version":2},"contentChanges":[{"text":"x"}]}`)

	for _, msg := range []jsonrpc2.Message{
		jsonrpc2.NewNotification(protocol.MethodTextDocumentDidChange, change),
		jsonrpc2.NewCall(jsonrpc2.NewNumberID(1), protocol.MethodShutdown, nil),
		jsonrpc2.NewNotification(protocol.MethodExit, nil),
	} {
		before := len(sup.queue)

		if out, _, _ := sup.fromEditor(msg); out != nil || len(sup.queue) != before+1 {
			t.Errorf("%T was not queued: sent %v, queue %d to %d", msg, out, before, len(sup.queue))
		}
	}
}
