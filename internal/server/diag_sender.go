package server

import (
	"context"
	"sync"

	"go.lsp.dev/protocol"
)

// diagSender decouples storing diagnostics from writing push notifications to
// the LSP connection. Publishers enqueue the latest merged snapshot per URI
// under diagSendMu without waiting on stdout/socket I/O, so a slow or stalled
// client cannot block didClose, didChange, or background lint/structure timers.
//
// Updates for the same URI coalesce to the newest snapshot while preserving
// FIFO ordering across distinct URIs, so an older set can never overtake a
// newer one and memory stays bounded by the number of dirty files.
type diagSender struct {
	mu      sync.Mutex
	started bool
	stopped bool
	order   []string
	latest  map[string]*protocol.PublishDiagnosticsParams
	wake    chan struct{}
	done    chan struct{}
}

func (s *Server) startDiagSender() {
	q := &s.diagSender

	q.mu.Lock()
	if q.started || q.stopped {
		q.mu.Unlock()

		return
	}

	q.started = true
	q.latest = make(map[string]*protocol.PublishDiagnosticsParams)
	q.wake = make(chan struct{}, 1)
	q.done = make(chan struct{})
	q.mu.Unlock()

	go s.runDiagSender()
}

func (s *Server) stopDiagSender() {
	q := &s.diagSender

	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()

		return
	}

	q.stopped = true
	started := q.started
	wake := q.wake
	done := q.done
	q.order = nil
	q.latest = nil
	q.mu.Unlock()

	if !started {
		return
	}

	select {
	case wake <- struct{}{}:
	default:
	}

	<-done
}

// enqueueDiagPush queues params for asynchronous delivery when the session's
// sender goroutine is active, returning true. Returns false when no sender is
// running (e.g. unit tests calling setDiagnostics without initialize) so the
// caller falls back to synchronous delivery.
func (s *Server) enqueueDiagPush(params *protocol.PublishDiagnosticsParams) bool {
	q := &s.diagSender

	q.mu.Lock()
	if !q.started {
		q.mu.Unlock()

		return false
	}

	if q.stopped {
		q.mu.Unlock()

		return true
	}

	key := diagKey(params.URI)
	if _, queued := q.latest[key]; !queued {
		q.order = append(q.order, key)
	}

	q.latest[key] = params
	wake := q.wake
	q.mu.Unlock()

	select {
	case wake <- struct{}{}:
	default:
	}

	return true
}

func (s *Server) runDiagSender() {
	q := &s.diagSender
	defer close(q.done)

	for {
		params, ok := q.pop()
		if !ok {
			<-q.wake

			if q.isStopped() {
				return
			}

			continue
		}

		s.notify(context.Background(), protocol.MethodTextDocumentPublishDiagnostics, params)
	}
}

func (q *diagSender) pop() (*protocol.PublishDiagnosticsParams, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.stopped || len(q.order) == 0 {
		return nil, false
	}

	key := q.order[0]
	q.order = q.order[1:]
	params := q.latest[key]
	delete(q.latest, key)

	if len(q.order) == 0 {
		q.order = nil
	}

	return params, true
}

func (q *diagSender) isStopped() bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.stopped
}
