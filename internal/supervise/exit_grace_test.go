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

type hungChild struct {
	stream  jsonrpc2.Stream
	killed  chan struct{}
	didKill atomic.Bool
}

func (c *hungChild) Stream() jsonrpc2.Stream { return c.stream }
func (c *hungChild) Wait() int {
	<-c.killed

	return 1
}

func (c *hungChild) Kill() {
	if c.didKill.CompareAndSwap(false, true) {
		close(c.killed)
	}
}

func TestSupervisorKillsHungChildAfterEditorDisconnect(t *testing.T) {
	edSide, supSide := net.Pipe()
	childSide, supChildSide := net.Pipe()

	defer func() { _ = childSide.Close() }()

	// Drain childSide so writes never block.
	go func() { _, _ = io.Copy(io.Discard, childSide) }()

	child := &hungChild{
		stream: jsonrpc2.NewStream(supChildSide),
		killed: make(chan struct{}),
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
