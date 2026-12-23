package server

import (
	"context"
	"sync"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type blockingDiagConn struct {
	jsonrpc2.Conn
	blockFirst chan struct{}
	firstHit   chan struct{}
	firstOnce  sync.Once

	mu   sync.Mutex
	sent []*protocol.PublishDiagnosticsParams
}

func (c *blockingDiagConn) Notify(_ context.Context, method string, params any) error {
	if method != protocol.MethodTextDocumentPublishDiagnostics {
		return nil
	}

	p, ok := params.(*protocol.PublishDiagnosticsParams)
	if !ok {
		return nil
	}

	c.firstOnce.Do(func() {
		close(c.firstHit)
		<-c.blockFirst
	})

	c.mu.Lock()
	c.sent = append(c.sent, p)
	c.mu.Unlock()

	return nil
}

func (c *blockingDiagConn) snapshot() []*protocol.PublishDiagnosticsParams {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]*protocol.PublishDiagnosticsParams, len(c.sent))
	copy(out, c.sent)

	return out
}

func TestDiagSenderDoesNotBlockPublishersOnStalledClient(t *testing.T) {
	conn := &blockingDiagConn{
		blockFirst: make(chan struct{}),
		firstHit:   make(chan struct{}),
	}

	s := NewServer(conn, cflog.NewLogger(false))
	s.startDiagSender()
	t.Cleanup(s.stopDiagSender)

	u1 := uri.File("/ws/a.cfm")
	u2 := uri.File("/ws/b.cfm")

	// First publish reaches Notify and blocks there, simulating a stalled client.
	s.setDiagnostics(context.Background(), u1, sourceParse, []protocol.Diagnostic{{Message: protocol.String("first")}})

	select {
	case <-conn.firstHit:
	case <-time.After(2 * time.Second):
		t.Fatal("sender did not begin delivering first notification")
	}

	// Subsequent publishes while the client is stalled must return immediately
	// (never blocked by diagSendMu), and repeated updates for u2 coalesce.
	done := make(chan struct{})

	go func() {
		s.setDiagnostics(context.Background(), u2, sourceParse, []protocol.Diagnostic{{Message: protocol.String("stale-1")}})
		s.setDiagnostics(context.Background(), u2, sourceParse, []protocol.Diagnostic{{Message: protocol.String("stale-2")}})
		s.setDiagnostics(context.Background(), u2, sourceParse, []protocol.Diagnostic{{Message: protocol.String("latest")}})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		close(conn.blockFirst)
		t.Fatal("setDiagnostics blocked on a stalled client")
	}

	// Unblock the client and verify u2's coalesced latest snapshot arrives.
	close(conn.blockFirst)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := conn.snapshot()
		if len(got) >= 2 {
			if len(got) != 2 {
				t.Fatalf("expected 2 notifications (u1 + coalesced u2), got %d", len(got))
			}

			if got[1].URI != u2 || len(got[1].Diagnostics) != 1 || got[1].Diagnostics[0].Message != protocol.String("latest") {
				t.Fatalf("second notification = %+v, want u2 with message 'latest'", got[1])
			}

			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for coalesced notification; got %d", len(conn.snapshot()))
}

func TestDiagStopDuringBlockedWrite(t *testing.T) {
	c := &blockingDiagConn{blockFirst: make(chan struct{}), firstHit: make(chan struct{})}
	defer close(c.blockFirst)

	s := NewServer(c, cflog.NewLogger(false))
	s.startDiagSender()
	s.setDiagnostics(context.Background(), uri.File("/a.cfm"), sourceParse, []protocol.Diagnostic{{Message: protocol.String("a")}})

	select {
	case <-c.firstHit:
	case <-time.After(time.Second):
		t.Fatal("no notification")
	}

	stopped := make(chan struct{})

	go func() { s.stopDiagSender(); close(stopped) }()

	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop blocked on transport")
	}
}

type panicOnceDiagConn struct {
	jsonrpc2.Conn
	panicURI uri.URI
	mu       sync.Mutex
	sent     []*protocol.PublishDiagnosticsParams
}

func (c *panicOnceDiagConn) Notify(_ context.Context, method string, params any) error {
	if method != protocol.MethodTextDocumentPublishDiagnostics {
		return nil
	}

	p, ok := params.(*protocol.PublishDiagnosticsParams)
	if !ok {
		return nil
	}

	if p.URI == c.panicURI {
		panic("boom in diagnostics notify")
	}

	c.mu.Lock()
	c.sent = append(c.sent, p)
	c.mu.Unlock()

	return nil
}

func TestDiagSenderRecoversFromNotifyPanic(t *testing.T) {
	badURI := uri.File("/ws/bad.cfm")
	goodURI := uri.File("/ws/good.cfm")
	conn := &panicOnceDiagConn{panicURI: badURI}

	s := NewServer(conn, cflog.NewLogger(false))
	s.startDiagSender()
	t.Cleanup(s.stopDiagSender)

	s.setDiagnostics(context.Background(), badURI, sourceParse, []protocol.Diagnostic{{Message: protocol.String("bad")}})
	s.setDiagnostics(context.Background(), goodURI, sourceParse, []protocol.Diagnostic{{Message: protocol.String("good")}})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn.mu.Lock()
		n := len(conn.sent)

		var gotURI uri.URI
		if n > 0 {
			gotURI = conn.sent[0].URI
		}

		conn.mu.Unlock()

		if n > 0 {
			if gotURI != goodURI {
				t.Fatalf("delivered URI = %v, want %v", gotURI, goodURI)
			}

			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatal("sender did not deliver diagnostics after recovering from panic")
}
