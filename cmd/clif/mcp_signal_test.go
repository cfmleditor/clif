package main

import (
	"context"
	"errors"
	"io"
	"strings"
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
