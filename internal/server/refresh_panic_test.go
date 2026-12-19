package server

import (
	"context"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/jsonrpc2"
)

// panickingConn panics on every request, after saying it was asked.
type panickingConn struct {
	fakeConn

	asked chan string
}

func (c *panickingConn) Call(_ context.Context, method string, _, _ any) (jsonrpc2.ID, error) {
	c.asked <- method

	panic("boom")
}

// The refresh timers run on goroutines no handler's recovery covers: a panic
// there ended the process, and with it this test.
func TestAPanicInARefreshTimerIsRecovered(t *testing.T) {
	conn := &panickingConn{asked: make(chan string, 2)}
	s := NewServer(conn, cflog.NewLogger(false))
	s.clientReady.Store(true)
	s.refreshes.semanticTokens = true
	s.Features.SemanticTokens = true

	s.scheduleRefresh()
	s.scheduleDiagnosticRefresh()

	for range 2 {
		select {
		case <-conn.asked:
		case <-time.After(10 * time.Second):
			t.Fatal("a refresh was not sent")
		}
	}

	// Long enough for an unrecovered panic to take the process down.
	time.Sleep(200 * time.Millisecond)
}
