package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"slices"
	"strings"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// diagnosticRefreshDelay is how long a diagnostics refresh waits for the next
// change: the sources of one edit (parse, structure, lint) land within it.
const diagnosticRefreshDelay = 100 * time.Millisecond

// Pull diagnostics (textDocument/diagnostic, workspace/diagnostic).
//
// The diagnostics come from the store every source already writes to
// (diagnosticStore): a pull answers what a push would have carried, so the
// two models cannot disagree. A session pulls only when the client both pulls
// and takes workspace/diagnostic/refresh. Without the refresh, what a source
// finds after the pull (CFLint, the debounced structure check, a reloaded
// known-issues file) would not reach the editor until the document next
// changed. A pulling session pushes nothing: an editor keeps pushed and pulled
// diagnostics apart, and would show each one twice. It is asked to pull again
// instead (scheduleDiagnosticRefresh).

// clientPullsDiagnostics reports whether the client pulls diagnostics and
// takes the refresh request that tells it to pull again.
func clientPullsDiagnostics(caps *protocol.ClientCapabilities) bool {
	if caps.TextDocument == nil || caps.TextDocument.Diagnostic == nil || caps.Workspace == nil || caps.Workspace.Diagnostics == nil {
		return false
	}

	r := caps.Workspace.Diagnostics.RefreshSupport

	return r != nil && *r
}

// diagnosticProvider is advertised to a session that pulls; nil otherwise, so
// a pushing client is never sent both.
func (s *Server) diagnosticProvider() protocol.DiagnosticProvider {
	if !s.pullDiagnostics {
		return nil
	}

	return &protocol.DiagnosticOptions{
		// A file's diagnostics change with others: an unresolved call when
		// the component it calls changes, a known-issues file's entries.
		InterFileDependencies: true,
		WorkspaceDiagnostics:  true,
	}
}

// publishDiagnostics sends params to a pushing client, and asks a pulling one
// to pull again.
func (s *Server) publishDiagnostics(ctx context.Context, params *protocol.PublishDiagnosticsParams) {
	if s.pullDiagnostics {
		s.scheduleDiagnosticRefresh()

		return
	}

	if s.enqueueDiagPush(params) {
		return
	}

	s.notify(ctx, protocol.MethodTextDocumentPublishDiagnostics, params)
}

// scheduleDiagnosticRefresh sends workspace/diagnostic/refresh once for a
// burst of changes, diagnosticRefreshDelay after the last.
func (s *Server) scheduleDiagnosticRefresh() {
	r := &s.diagRefresh

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.stopped {
		return
	}

	if r.timer != nil {
		r.timer.Reset(diagnosticRefreshDelay)

		return
	}

	r.timer = time.AfterFunc(diagnosticRefreshDelay, func() {
		defer s.recoverPanic("diagnosticRefresh")

		r.mu.Lock()
		r.timer = nil
		stopped := r.stopped
		r.mu.Unlock()

		// Before initialized the client has pulled nothing it could refresh;
		// its first pulls read the store as it then stands.
		if !stopped && s.clientReady.Load() {
			s.call(context.Background(), protocol.MethodWorkspaceDiagnosticRefresh, nil)
		}
	})
}

// stopDiagnosticRefresh ends the refreshes for a session shutting down.
func (s *Server) stopDiagnosticRefresh() {
	r := &s.diagRefresh

	r.mu.Lock()
	defer r.mu.Unlock()

	r.stopped = true

	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// diagnosticsResultID names a set of diagnostics by its content, so a client
// asking again with the id of what it holds is told it is unchanged without
// the server keeping a version per file.
func diagnosticsResultID(d []protocol.Diagnostic) string {
	b, err := json.Marshal(d)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:12])
}

// handleDocumentDiagnostic answers textDocument/diagnostic with the
// document's merged diagnostics, or "unchanged" when the client already holds
// them.
func (s *Server) handleDocumentDiagnostic(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DocumentDiagnosticParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	items := s.diagnosticsFor(params.TextDocument.URI)
	if items == nil {
		items = []protocol.Diagnostic{}
	}

	id := diagnosticsResultID(items)

	if params.PreviousResultID != nil && *params.PreviousResultID == id && id != "" {
		return &protocol.RelatedUnchangedDocumentDiagnosticReport{
			Kind: "unchanged", ResultID: id,
		}, nil
	}

	return &protocol.RelatedFullDocumentDiagnosticReport{
		Kind: "full", ResultID: &id, Items: items,
	}, nil
}

// handleWorkspaceDiagnostic answers workspace/diagnostic: the files the
// editor does not have open that hold diagnostics (a known-issues file's, a
// workspace scan's), and an empty report for each file the client last held
// some for that now has none. Open files are answered by document pulls.
func (s *Server) handleWorkspaceDiagnostic(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.WorkspaceDiagnosticParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	previous := make(map[string]string, len(params.PreviousResultIds))
	for _, p := range params.PreviousResultIds {
		previous[diagKey(p.URI)] = p.Value
	}

	type file struct {
		uri   uri.URI
		items []protocol.Diagnostic
	}

	var files []file

	st := &s.diag

	st.mu.Lock()

	for key, f := range st.files {
		if st.open[key] {
			continue
		}

		if items := st.mergedLocked(key, f); len(items) > 0 {
			files = append(files, file{f.uri, items})
		}
	}

	st.mu.Unlock()

	reported := make(map[string]bool, len(files))
	for _, f := range files {
		reported[diagKey(f.uri)] = true
	}

	// A file the client holds diagnostics for that now has none, and is not
	// open, is cleared.
	for _, p := range params.PreviousResultIds {
		key := diagKey(p.URI)
		if !reported[key] && !s.isDiagnosticsOpen(p.URI) {
			reported[key] = true

			files = append(files, file{p.URI, []protocol.Diagnostic{}})
		}
	}

	slices.SortFunc(files, func(a, b file) int { return strings.Compare(string(a.uri), string(b.uri)) })

	report := &protocol.WorkspaceDiagnosticReport{Items: make([]protocol.WorkspaceDocumentDiagnosticReport, 0, len(files))}

	for _, f := range files {
		id := diagnosticsResultID(f.items)

		if prev, ok := previous[diagKey(f.uri)]; ok && prev == id && id != "" {
			report.Items = append(report.Items, &protocol.WorkspaceUnchangedDocumentDiagnosticReport{
				Kind: "unchanged", ResultID: id,
				URI: f.uri,
			})

			continue
		}

		report.Items = append(report.Items, &protocol.WorkspaceFullDocumentDiagnosticReport{
			Kind: "full", ResultID: &id, Items: f.items,
			URI: f.uri,
		})
	}

	return report, nil
}
