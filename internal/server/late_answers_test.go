package server

import (
	"context"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/lint"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/uri"
)

// A lint timer that fires as the next one is set took the next one's entry with
// it, so closing the document no longer stopped that one.
func TestAFiredLintTimerLeavesTheNextOneItsEntry(t *testing.T) {
	s := newTestServer()
	s.Linting, s.linter, s.conn = true, &lint.NativeRunner{}, &fakeConn{}

	const doc = uri.URI("file:///w/a.cfm")

	s.scheduleLiveLint(doc)

	// Held, the lock keeps the timer that fires from its entry until another
	// has taken it.
	next := time.NewTimer(time.Hour)
	defer next.Stop()

	s.mu.Lock()
	time.Sleep(2 * liveLintDebounce)

	s.lintTimers[doc] = next
	s.mu.Unlock()

	time.Sleep(liveLintDebounce)

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lintTimers[doc] != next {
		t.Error("the next timer's entry is gone")
	}
}

// What a document calls is read again under changed settings.
func TestCallsAreReadAgainWithANewResolver(t *testing.T) {
	s := newTestServer()

	const (
		doc = uri.URI("file:///w/a.cfc")
		src = "component { function go() { save(); } }"
	)

	openDoc(t, s, doc, src)

	file := cfpath.FromURI(string(doc))

	before := s.callsParse(doc, file, src)
	if s.callsParse(doc, file, src) != before {
		t.Fatal("the same text is read twice")
	}

	s.invalidateResolver()

	if s.callsParse(doc, file, src) == before {
		t.Error("the calls are still those read under the old settings")
	}
}

// A panic while the references are looked up kept the document locked, and every
// later request on it waited for good.
func TestAPanicFindingReferencesUnlocksTheDocument(t *testing.T) {
	s := newTestServer()
	s.References = true

	const doc = uri.URI("file:///w/a.cfc")

	openDoc(t, s, doc, "component { function go() { var rows = 1; } }")

	index := s.index
	s.index = nil

	func() {
		defer func() { _ = recover() }()

		_, _ = s.handleReferences(context.Background(), []byte(`{"textDocument":{"uri":"file:///w/a.cfc"},"position":{"line":0,"character":34},"context":{"includeDeclaration":true}}`))

		t.Error("nothing panicked, so nothing was tested")
	}()

	s.index = index
	unlocked := make(chan struct{})

	go func() {
		s.lockDocOnly(doc)()
		close(unlocked)
	}()

	select {
	case <-unlocked:
	case <-time.After(5 * time.Second):
		t.Error("the document is still locked")
	}
}
