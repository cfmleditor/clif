//go:build !wasm

package daemon

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/server"
	"github.com/cfmleditor/clif/internal/testutil"
)

func TestServeDoesNotClobberLiveDaemon(t *testing.T) {
	t.Parallel()

	sock := filepath.Join(testutil.SocketDir(t, "cfc"), "d.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- Serve(ctx, sock, cflog.NewLogger(false), index.New(), nil, &server.Settings{})
	}()

	// Wait for first daemon to listen.
	var dialErr error

	for range 50 {
		c, err := (&net.Dialer{Timeout: 100 * time.Millisecond}).DialContext(ctx, "unix", sock)
		if err == nil {
			_ = c.Close()
			dialErr = nil

			break
		}

		dialErr = err

		time.Sleep(20 * time.Millisecond)
	}

	if dialErr != nil {
		t.Fatalf("first daemon never started listening: %v", dialErr)
	}

	// Second Serve on the same socket path must fail without removing the live socket.
	if err := Serve(ctx, sock, cflog.NewLogger(false), index.New(), nil, &server.Settings{}); err == nil {
		t.Fatal("expected second Serve on live socket to return error")
	}

	// Verify the first daemon is still reachable at sock.
	c, err := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "unix", sock)
	if err != nil {
		t.Fatalf("live daemon socket was clobbered: %v", err)
	}

	_ = c.Close()

	cancel()

	if err := <-done; err != nil {
		t.Fatalf("first Serve returned error on cancel: %v", err)
	}
}
