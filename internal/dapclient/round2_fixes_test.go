package dapclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestCallWrapsErrClosed(t *testing.T) {
	t.Parallel()

	clientConn, serverConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()

	c := New(clientConn, nil)

	go func() {
		// net.Pipe is unbuffered; read both the header and body writes before closing.
		buf := make([]byte, 512)
		_, _ = serverConn.Read(buf)
		_, _ = serverConn.Read(buf)

		c.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := c.Call(ctx, "threads", nil, nil)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("expected error wrapping ErrClosed, got %v", err)
	}
}
