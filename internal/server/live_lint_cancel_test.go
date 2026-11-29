package server

import (
	"context"
	"testing"

	"go.lsp.dev/uri"
)

// TestALintPassThatEndsLateLeavesTheNewerOneCancellable: each pass cancels
// the one before it for the same file. A cancelled pass that finished after
// its successor began deleted the file's entry, which was by then the
// successor's, so the pass after that could not cancel it, and it went on to
// publish its diagnostics over the newer ones.
func TestALintPassThatEndsLateLeavesTheNewerOneCancellable(t *testing.T) {
	s := newTestServer()
	doc := uri.URI("file:///w/Svc.cfc")

	ctxA, finishA := s.beginLintScan(context.Background(), doc)
	ctxB, finishB := s.beginLintScan(context.Background(), doc)

	defer finishB()

	if ctxA.Err() == nil {
		t.Fatal("starting B did not cancel A")
	}

	finishA() // A ends after B began.

	_, finishC := s.beginLintScan(context.Background(), doc)
	defer finishC()

	if ctxB.Err() == nil {
		t.Error("starting C did not cancel B: A's end removed B's entry")
	}
}
