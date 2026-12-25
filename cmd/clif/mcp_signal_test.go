package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
)

// A signal ends the server while it waits for a request: its client may never
// write another or close the pipe.
func TestMCPServeEndsWhenItsContextDoes(t *testing.T) {
	in, client := io.Pipe()
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		done <- serveUntil(ctx, func() error { return (&mcp.Server{}).Serve(in, io.Discard) })
	}()

	select {
	case err := <-done:
		t.Fatalf("serving ended before the signal: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("a signal is not an error, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still serving after the signal")
	}
}

func TestMCPServeReportsItsError(t *testing.T) {
	want := errors.New("broken pipe")
	if err := serveUntil(t.Context(), func() error { return want }); !errors.Is(err, want) {
		t.Errorf("got %v, want %v", err, want)
	}
}

// The caller detaches a debug session and closes the map after serving, so a
// panic comes back to it as an error rather than ending the process first.
func TestMCPServeReturnsAPanic(t *testing.T) {
	err := serveUntil(t.Context(), func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("got %v, want an error naming the panic", err)
	}
}

func TestMCPServeContextWaitIdleSynchronizesInFlightCall(t *testing.T) {
	in, client := io.Pipe()
	defer func() { _ = client.Close() }()

	started := make(chan struct{})
	release := make(chan struct{})

	srv := &mcp.Server{
		LookupDocs: func(_, _, _ string, _ int) (any, error) {
			close(started)
			<-release

			return map[string]any{"ok": true}, nil
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		done <- serveUntil(ctx, func() error { return srv.ServeContext(ctx, in, io.Discard) })
	}()

	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lookup_docs","arguments":{"query":"len"}}}` + "\n"
	if _, err := io.WriteString(client, req); err != nil {
		t.Fatal(err)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tool handler never started")
	}

	// Signal cancels ctx while tool handler is still running.
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil on context cancel, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveUntil did not return after cancel")
	}

	waitDone := make(chan struct{})

	go func() {
		srv.WaitIdle()
		close(waitDone)
	}()

	select {
	case <-waitDone:
		t.Fatal("WaitIdle returned while tool handler was still running")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)

	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitIdle did not return after tool handler finished")
	}
}

// A call that never ends, its answer read by nobody, kept the server running
// after it was told to stop; one waiting for a breakpoint did for two minutes.
func TestMCPStopDoesNotWaitForeverForACall(t *testing.T) {
	for name, detachEndsIt := range map[string]bool{"stuck": false, "waiting for a breakpoint": true} {
		t.Run(name, func(t *testing.T) {
			release, started := make(chan struct{}), make(chan struct{})
			end := sync.OnceFunc(func() { close(release) })

			defer end()

			srv := &mcp.Server{
				LookupDocs: func(_, _, _ string, _ int) (any, error) {
					close(started)
					<-release

					return "", nil
				},
			}

			grace := 50 * time.Millisecond
			if detachEndsIt {
				srv.CloseDebug, grace = end, time.Hour
			}

			go func() {
				_ = srv.Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lookup_docs","arguments":{"query":"len"}}}`+"\n"), io.Discard)
			}()

			<-started

			stopped := make(chan struct{})

			go func() {
				waitForMCPCall(srv, grace)
				close(stopped)
			}()

			select {
			case <-stopped:
			case <-time.After(10 * time.Second):
				t.Fatal("still waiting for the call")
			}
		})
	}
}
