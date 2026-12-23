package server

import (
	"context"
	"sync"

	cflog "github.com/cfmleditor/clif/internal/log"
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
	cancel  context.CancelFunc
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
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel = cancel
	q.mu.Unlock()

	go s.runDiagSender(ctx)
}

// StopDiagnostics releases the session writer even after an abrupt disconnect.
func (s *Server) StopDiagnostics() { s.stopDiagSender() }

func (s *Server) stopDiagSender() {
	q := &s.diagSender

	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()

		return
	}

	q.stopped = true
	cancel := q.cancel
	q.order = nil
	q.latest = nil
	q.mu.Unlock()

	// Transport writes can block until the connection is closed. Never
	// wait for a writer here, since shutdown must be able to close it.
	if cancel != nil {
		cancel()
	}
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

func (s *Server) runDiagSender(ctx context.Context) {
	q := &s.diagSender

	for {
		params, ok := q.pop()
		if !ok {
			select {
			case <-q.wake:
			case <-ctx.Done():
				return
			}

			if q.isStopped() {
				return
			}

			continue
		}

		s.sendDiagNotification(ctx, params)
	}
}

func (s *Server) sendDiagNotification(ctx context.Context, params *protocol.PublishDiagnosticsParams) {
	defer func() {
		if r := recover(); r != nil {
			cflog.Recovered(s.log, "panic sending diagnostics", r, cflog.String("uri", string(params.URI)))
		}
	}()

	s.notify(ctx, protocol.MethodTextDocumentPublishDiagnostics, params)
}

func (q *diagSender) pop() (*protocol.PublishDiagnosticsParams, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.stopped || len(q.order) == 0 {
		return nil, false
	}

	key := q.order[0]
	q.order[0] = "" // the array outlives the slice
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
