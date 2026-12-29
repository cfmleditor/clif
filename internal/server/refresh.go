package server

import (
	"context"
	"sync"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// refreshDelay is how long a refresh waits for the next change to the index
// before it is sent: a checkout arrives as a burst of watched-file batches,
// and one refresh after the last is what the editor needs.
const refreshDelay = 300 * time.Millisecond

// refreshSupport is which workspace refresh requests the client said at
// initialize it takes.
type refreshSupport struct {
	semanticTokens, inlayHints, codeLens bool
}

// clientRefreshes reads which refresh requests the client takes.
func clientRefreshes(caps protocol.ClientCapabilities) refreshSupport {
	w := caps.Workspace
	if w == nil {
		return refreshSupport{}
	}

	on := func(b *bool) bool { return b != nil && *b }

	var r refreshSupport

	if w.SemanticTokens != nil {
		r.semanticTokens = on(w.SemanticTokens.RefreshSupport)
	}

	if w.InlayHint != nil {
		r.inlayHints = on(w.InlayHint.RefreshSupport)
	}

	if w.CodeLens != nil {
		r.codeLens = on(w.CodeLens.RefreshSupport)
	}

	return r
}

// refresher sends the editor the workspace refresh requests, once for a
// burst of changes.
type refresher struct {
	mu      sync.Mutex
	timer   *time.Timer
	stopped bool
}

// scheduleRefresh asks the editor, refreshDelay after the last of a burst of
// calls, to ask again for what the index decides: semantic tokens, inlay
// hints and code lenses. (Inline values come from the debugger's stopped
// frame, not the index.)
//
// An editor asks for those when a document opens or changes, and an answer
// reads the index as it stands: a parameter hint for a call into a component
// not indexed yet, a code lens counting references, a semantic token for a
// function another file declares. Without a refresh, what it was given before
// indexing finished, or before a file changed on disk or was saved, stayed on
// screen until the document itself was next edited.
//
// Lint and route diagnostics of the open documents read the same things and
// are the server's to publish, so they are worked out again too: an extends
// target reported as missing stayed so after its file was created.
//
// Called when the workspace has been indexed, when watched files changed the
// index, and when a component is saved.
func (s *Server) scheduleRefresh() {
	s.sourceChanges.Add(1)

	r := &s.refresh

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.stopped {
		return
	}

	if r.timer != nil {
		r.timer.Reset(refreshDelay)

		return
	}

	r.timer = time.AfterFunc(refreshDelay, func() {
		defer s.recoverPanic("refresh")

		r.mu.Lock()
		r.timer = nil
		stopped := r.stopped
		r.mu.Unlock()

		if !stopped {
			s.sendRefresh(context.Background())
			s.rediagnoseOpen()
		}
	})
}

// rediagnoseOpen lints every open document again that no pass has read since
// the last change scheduleRefresh was told of, and checks its routes.
func (s *Server) rediagnoseOpen() {
	changes := s.sourceChanges.Load()

	var stale []uri.URI

	s.mu.RLock()

	open := make([]uri.URI, 0, len(s.documents))
	lints := s.Linting && s.linter != nil

	for u := range s.documents {
		open = append(open, u)

		if lints && s.lintedAt[u] < changes {
			stale = append(stale, u)
		}
	}

	s.mu.RUnlock()

	for _, u := range open {
		s.scheduleRouteDiagnostics(u)
	}

	s.relint(stale, func(u uri.URI) {
		if _, stillOpen := s.getDocument(u); stillOpen && !s.closed.Load() {
			s.runDiagnostics(context.Background(), u)
		}
	})
}

// stopRefresh ends the refreshes for a session that is shutting down.
func (s *Server) stopRefresh() {
	r := &s.refresh

	r.mu.Lock()
	defer r.mu.Unlock()

	r.stopped = true

	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// sendRefresh sends the refresh requests the client takes, for the features
// this session serves. Not before the client has said it is initialized: an
// index that finished before then is the one its first requests read.
func (s *Server) sendRefresh(ctx context.Context) {
	if !s.clientReady.Load() {
		return
	}

	for _, m := range []struct {
		on     bool
		method string
	}{
		{s.refreshes.semanticTokens && s.Features.SemanticTokens, protocol.MethodWorkspaceSemanticTokensRefresh},
		{s.refreshes.inlayHints && s.Features.InlayHints, protocol.MethodWorkspaceInlayHintRefresh},
		{s.refreshes.codeLens && s.codeLensProvider() != nil, protocol.MethodWorkspaceCodeLensRefresh},
	} {
		if m.on {
			s.call(ctx, m.method, nil)
		}
	}
}
