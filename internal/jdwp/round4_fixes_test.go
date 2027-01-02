package jdwp

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

type failWriteConn struct {
	net.Conn
	writeErr error
	closed   bool
}

func (f *failWriteConn) Write([]byte) (int, error) { return 3, f.writeErr }
func (f *failWriteConn) Close() error {
	f.closed = true

	return f.Conn.Close()
}

func TestRound4_CmdContextClosesConnOnPartialWriteError(t *testing.T) {
	t.Parallel()

	a, b := net.Pipe()
	defer func() { _ = b.Close() }()

	fw := &failWriteConn{Conn: a, writeErr: errors.New("short write")}
	c := &Conn{
		nc:      fw,
		pending: map[uint32]chan reply{},
		closing: make(chan struct{}),
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if _, err := c.cmdContext(ctx, 1, 1, "Test", nil); err == nil {
		t.Fatal("expected write error")
	}

	if !fw.closed {
		t.Fatal("expected connection to be closed after write error")
	}

	select {
	case <-c.closing:
	default:
		t.Fatal("expected c.closing to be closed after write error")
	}
}
