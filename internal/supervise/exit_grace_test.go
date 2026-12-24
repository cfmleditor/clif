package supervise

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"go.lsp.dev/jsonrpc2"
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
