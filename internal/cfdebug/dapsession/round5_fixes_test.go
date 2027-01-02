package dapsession

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestRound5_AttachDoesNotDeadlockOnPreInitializedEvents(t *testing.T) {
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

			send := func(v any) {
				b, err := json.Marshal(v)
				if err != nil {
					return
				}

				_, _ = fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n%s", len(b), b)
			}

			if req.Command == "initialize" {
				// Emit non-initialized events BEFORE sending initialized.
				send(map[string]any{
					"type":  "event",
					"event": "output",
					"body":  map[string]any{"output": "banner-1\n"},
				})
				send(map[string]any{
					"type":  "event",
					"event": "output",
					"body":  map[string]any{"output": "banner-2\n"},
				})
			}

			send(map[string]any{
				"type": "response", "request_seq": req.Seq, "command": req.Command, "success": true,
			})

			if req.Command == "attach" {
				send(map[string]string{"type": "event", "event": "initialized"})
			}
		}
	}()

	var (
		mu   sync.Mutex
		msgs []string
	)

	s, err := Attach(context.Background(), &Options{
		Addr:    ln.Addr().String(),
		Timeout: 2 * time.Second,
		OnEvent: func(e cfdebug.Event) {
			if e.Kind == cfdebug.EventMessage {
				mu.Lock()

				msgs = append(msgs, e.Message)

				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("Attach deadlocked or failed on pre-initialized events: %v", err)
	}

	defer s.Detach()

	mu.Lock()

	got := append([]string(nil), msgs...)

	mu.Unlock()

	if len(got) < 2 || got[0] != "banner-1" || got[1] != "banner-2" {
		t.Fatalf("pre-initialized events not delivered in FIFO order: %q", got)
	}
}
