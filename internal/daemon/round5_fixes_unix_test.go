//go:build unix

package daemon

import (
	"net"
	"testing"
	"time"
)

func TestRound5_ProxyReturnsNilWhenExitArrivesAfterDaemonClose(t *testing.T) {
	closed := make(chan struct{})

	done, send, _ := proxyFromEditor(t, func(c net.Conn) {
		_ = c.Close()

		close(closed)
	})

	<-closed
	// Give proxy a moment to enter the fromDaemon grace select, then send exit:
	// watch observes exit before conn.Write fails with EPIPE, so proxy must return nil.
	time.Sleep(editorGrace / 20)
	send(frame(`{"jsonrpc":"2.0","method":"exit"}`))

	if err := proxyResult(t, done); err != nil {
		t.Fatalf("proxy = %v, want nil when exit arrived before editorGrace elapsed", err)
	}
}
