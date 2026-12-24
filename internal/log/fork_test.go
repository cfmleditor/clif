package log

import (
	"sync"
	"testing"
)

type recordingSink struct {
	mu   sync.Mutex
	msgs []string
}

func (s *recordingSink) Log(_ int, msg string) {
	s.mu.Lock()
	s.msgs = append(s.msgs, msg)
	s.mu.Unlock()
}

func (s *recordingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.msgs)
}

func TestForkIsolatesSinks(t *testing.T) {
	base := NewLogger(false)
	a := Fork(base)
	b := Fork(base)

	sinkA := &recordingSink{}
	sinkB := &recordingSink{}

	ta, ok := a.(Teeable)
	if !ok {
		t.Fatal("forked logger a does not implement Teeable")
	}

	tb, ok := b.(Teeable)
	if !ok {
		t.Fatal("forked logger b does not implement Teeable")
	}

	ta.Attach(sinkA)
	tb.Attach(sinkB)

	a.Info("hello a")
	b.Info("hello b")

	if sinkA.count() != 1 {
		t.Fatalf("sinkA got %d messages, want 1", sinkA.count())
	}

	if sinkB.count() != 1 {
		t.Fatalf("sinkB got %d messages, want 1", sinkB.count())
	}

	// Detaching B must not silence A.
	tb.Attach(nil)
	a.Info("still active")
	b.Info("detached")

	if sinkA.count() != 2 {
		t.Fatalf("sinkA got %d messages after B detached, want 2", sinkA.count())
	}

	if sinkB.count() != 1 {
		t.Fatalf("sinkB got %d messages after detach, want 1", sinkB.count())
	}
}
