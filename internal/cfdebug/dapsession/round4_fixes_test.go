package dapsession

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestRound4_FailedAttachDoesNotEmitExited(t *testing.T) {
	t.Parallel()

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = ln.Close() }()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}

		// Close immediately so initialize fails during handshake.
		_ = conn.Close()
	}()

	var exited atomic.Bool

	_, err = Attach(context.Background(), &Options{
		Addr:    ln.Addr().String(),
		Timeout: time.Second,
		OnEvent: func(e cfdebug.Event) {
			if e.Kind == cfdebug.EventExited {
				exited.Store(true)
			}
		},
	})
	if err == nil {
		t.Fatal("expected Attach to fail")
	}

	time.Sleep(50 * time.Millisecond)

	if exited.Load() {
		t.Fatal("failed Attach emitted stray EventExited")
	}
}

func TestRound4_DetachIdempotentAndClosesDoneSynchronously(t *testing.T) {
	t.Parallel()

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = ln.Close() }()

	var disconnects atomic.Int32

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		br := bufio.NewReader(conn)
		for {
			data, err := readFrame(br)
			if err != nil {
				return
			}

			var req struct {
				Command string `json:"command"`
				Seq     int    `json:"seq"`
			}

			_ = json.Unmarshal(data, &req)
			if req.Command == "disconnect" {
				disconnects.Add(1)
			}

			resp, err := json.Marshal(map[string]any{
				"type": "response", "request_seq": req.Seq, "command": req.Command, "success": true,
			})
			if err != nil {
				return
			}

			_, _ = fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n%s", len(resp), resp)

			if req.Command == "attach" {
				ev, err := json.Marshal(map[string]string{"type": "event", "event": "initialized"})
				if err != nil {
					return
				}

				_, _ = fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n%s", len(ev), ev)
			}
		}
	}()

	s, err := Attach(context.Background(), &Options{Addr: ln.Addr().String(), Timeout: time.Second})
	if err != nil {
		t.Fatalf("Attach failed: %v", err)
	}

	s.Detach()

	select {
	case <-s.Done():
	default:
		t.Fatal("expected Done() to be closed synchronously when Detach returns")
	}

	// Second Detach must be a no-op.
	s.Detach()

	if got := disconnects.Load(); got != 1 {
		t.Fatalf("disconnect RPC count = %d, want 1", got)
	}
}

func TestRound4_SetValueRejectsBareScope(t *testing.T) {
	t.Parallel()

	s := &Session{
		stops: []*cfdebug.Stop{{Thread: 1}},
	}

	if err := s.SetValue(1, 0, "variables", "1"); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("expected error rejecting bare scope assignment, got %v", err)
	}
}
