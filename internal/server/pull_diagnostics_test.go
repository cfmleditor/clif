package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// diagConn records, beside what recordConn records, the diagnostics pushed.
type diagConn struct {
	recordConn
}

func (c *diagConn) Notify(ctx context.Context, method string, params any) error {
	if method == protocol.MethodTextDocumentPublishDiagnostics {
		c.mu.Lock()
		c.events = append(c.events, "notify "+method)
		c.mu.Unlock()

		return nil
	}

	return c.recordConn.Notify(ctx, method, params)
}

func diagServer(t *testing.T, pull bool) (*Server, *diagConn) {
	t.Helper()

	conn := &diagConn{}
	s := NewServer(conn, cflog.NewLogger(false))
	s.pullDiagnostics = pull
	s.clientReady.Store(true)
	t.Cleanup(s.stopDiagnosticRefresh)

	return s, conn
}

func documentDiagnostic(t *testing.T, s *Server, u uri.URI, previous string) any {
	t.Helper()

	p := protocol.DocumentDiagnosticParams{TextDocument: protocol.TextDocumentIdentifier{URI: u}}
	if previous != "" {
		p.PreviousResultID = &previous
	}

	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleDocumentDiagnostic(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func fullReport(t *testing.T, res any) *protocol.FullDocumentDiagnosticReport {
	t.Helper()

	full, ok := res.(*protocol.RelatedFullDocumentDiagnosticReport)
	if !ok {
		t.Fatalf("report is %T, want a full one", res)
	}

	if full.Kind != "full" || full.ResultID == nil || full.Items == nil {
		t.Fatalf("malformed full report: %+v", full)
	}

	return &full.FullDocumentDiagnosticReport
}

var aDiagnostic = []protocol.Diagnostic{{Message: protocol.String("unclosed tag"), Range: protocol.Range{End: protocol.Position{Character: 4}}}}

// A pulling session pushes nothing: each change asks the editor, once for a
// burst, to pull again, and a pull answers what the store holds, or
// "unchanged" when the editor holds it already.
func TestAPullingSessionIsAskedToPullAgain(t *testing.T) {
	s, conn := diagServer(t, true)
	ctx := context.Background()
	u := uri.File("/ws/a.cfm")

	s.diagnosticsOpened(ctx, u)
	s.setDiagnostics(ctx, u, sourceParse, aDiagnostic)
	s.setDiagnostics(ctx, u, sourceLint, aDiagnostic)

	time.Sleep(3 * diagnosticRefreshDelay)

	if got, want := conn.taken(), []string{"call " + protocol.MethodWorkspaceDiagnosticRefresh}; !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}

	full := fullReport(t, documentDiagnostic(t, s, u, ""))
	if len(full.Items) != 2 {
		t.Fatalf("pulled %d diagnostics, want both sources'", len(full.Items))
	}

	if res, ok := documentDiagnostic(t, s, u, *full.ResultID).(*protocol.RelatedUnchangedDocumentDiagnosticReport); !ok || res.ResultID != *full.ResultID {
		t.Errorf("a pull with the current id answered %#v", res)
	}

	s.setDiagnostics(ctx, u, sourceParse, nil)
	s.setDiagnostics(ctx, u, sourceLint, nil)

	if cleared := fullReport(t, documentDiagnostic(t, s, u, *full.ResultID)); len(cleared.Items) != 0 || *cleared.ResultID == *full.ResultID {
		t.Errorf("after clearing: %+v", cleared)
	}
}

// A pushing session is never offered pulls, and publishes as it always has.
func TestAPushingSessionPublishes(t *testing.T) {
	s, conn := diagServer(t, false)

	if p := s.capabilities().DiagnosticProvider; p != nil {
		t.Errorf("diagnosticProvider advertised to a pushing client: %#v", p)
	}

	s.setDiagnostics(context.Background(), uri.File("/ws/a.cfm"), sourceParse, aDiagnostic)
	time.Sleep(3 * diagnosticRefreshDelay)

	if got, want := conn.taken(), []string{"notify " + protocol.MethodTextDocumentPublishDiagnostics}; !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}

	s.pullDiagnostics = true

	if p, ok := s.capabilities().DiagnosticProvider.(*protocol.DiagnosticOptions); !ok || !p.WorkspaceDiagnostics || !p.InterFileDependencies {
		t.Errorf("diagnosticProvider for a pulling client: %#v", s.capabilities().DiagnosticProvider)
	}
}

// The workspace pull reports the closed files with diagnostics, leaves open
// ones to document pulls, clears a file whose diagnostics went, and answers
// "unchanged" for what the editor holds.
func TestTheWorkspacePullReportsClosedFiles(t *testing.T) {
	s, _ := diagServer(t, true)
	ctx := context.Background()
	open, closed, fixed := uri.File("/ws/open.cfm"), uri.File("/ws/closed.cfm"), uri.File("/ws/fixed.cfm")

	s.diagnosticsOpened(ctx, open)
	s.setDiagnostics(ctx, open, sourceParse, aDiagnostic)
	s.setDiagnostics(ctx, closed, sourceParse, aDiagnostic)

	pull := func(previous []protocol.PreviousResultId) map[uri.URI]protocol.WorkspaceDocumentDiagnosticReport {
		t.Helper()

		raw, err := json.Marshal(protocol.WorkspaceDiagnosticParams{PreviousResultIds: previous})
		if err != nil {
			t.Fatal(err)
		}

		res, err := s.handleWorkspaceDiagnostic(ctx, raw)
		if err != nil {
			t.Fatal(err)
		}

		out := map[uri.URI]protocol.WorkspaceDocumentDiagnosticReport{}

		report, ok := res.(*protocol.WorkspaceDiagnosticReport)
		if !ok {
			t.Fatalf("workspace report is %T", res)
		}

		for _, item := range report.Items {
			switch r := item.(type) {
			case *protocol.WorkspaceFullDocumentDiagnosticReport:
				out[r.URI] = r
			case *protocol.WorkspaceUnchangedDocumentDiagnosticReport:
				out[r.URI] = r
			}
		}

		return out
	}

	first := pull(nil)
	if len(first) != 1 {
		t.Fatalf("reported %v, want the closed file alone", first)
	}

	full, ok := first[closed].(*protocol.WorkspaceFullDocumentDiagnosticReport)
	if !ok || len(full.Items) != 1 {
		t.Fatalf("closed file: %#v", first[closed])
	}

	again := pull([]protocol.PreviousResultId{{URI: closed, Value: *full.ResultID}, {URI: fixed, Value: "stale"}})

	if _, ok := again[closed].(*protocol.WorkspaceUnchangedDocumentDiagnosticReport); !ok {
		t.Errorf("closed file, held already: %#v", again[closed])
	}

	cleared, ok := again[fixed].(*protocol.WorkspaceFullDocumentDiagnosticReport)
	if !ok || len(cleared.Items) != 0 {
		t.Fatalf("a file whose diagnostics went is not cleared: %#v", again[fixed])
	}

	if _, ok := pull([]protocol.PreviousResultId{{URI: fixed, Value: *cleared.ResultID}})[fixed].(*protocol.WorkspaceUnchangedDocumentDiagnosticReport); !ok {
		t.Error("a cleared file is cleared again on every pull")
	}
}

func TestClientPullsDiagnosticsOnlyWithRefresh(t *testing.T) {
	pulls := &protocol.TextDocumentClientCapabilities{Diagnostic: &protocol.DiagnosticClientCapabilities{}}

	for _, tc := range []struct {
		name string
		caps protocol.ClientCapabilities
		want bool
	}{
		{"nothing", protocol.ClientCapabilities{}, false},
		{"pull without refresh", protocol.ClientCapabilities{TextDocument: pulls, Workspace: &protocol.WorkspaceClientCapabilities{}}, false},
		{"refresh off", protocol.ClientCapabilities{TextDocument: pulls, Workspace: &protocol.WorkspaceClientCapabilities{
			Diagnostics: &protocol.DiagnosticWorkspaceClientCapabilities{RefreshSupport: new(false)},
		}}, false},
		{"pull and refresh", protocol.ClientCapabilities{TextDocument: pulls, Workspace: &protocol.WorkspaceClientCapabilities{
			Diagnostics: &protocol.DiagnosticWorkspaceClientCapabilities{RefreshSupport: new(true)},
		}}, true},
	} {
		if got := clientPullsDiagnostics(&tc.caps); got != tc.want {
			t.Errorf("%s: pulls = %v, want %v", tc.name, got, tc.want)
		}
	}
}
