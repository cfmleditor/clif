package server

import (
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"go.lsp.dev/uri"
)

// A panic writing one parse result into the index is recorded and the file
// left out; it does not escape the goroutine draining the results, where it
// ended the language server.
func TestApplyingAnIndexResultSurvivesAPanic(t *testing.T) {
	s := newTestServer()
	logger := &fieldLogger{records: make(map[string][]any)}
	s.log = logger

	// A nil parse result panics inside applyIndexResult.
	if s.applyIndexResultRecovered(uri.File("/x/bad.cfc"), "/x/bad.cfc", nil, index.DiskStamp{}) {
		t.Fatal("a result that panicked was reported as indexed")
	}

	// A nil dereference can terminate the Windows test process before the
	// deferred recovery runs. Require the explicit precondition panic.
	if got, ok := logger.field("panic applying an index result", "panic"); !ok || got != "nil index parse result" {
		t.Fatalf("expected an explicit index panic, got %q", got)
	}
}
