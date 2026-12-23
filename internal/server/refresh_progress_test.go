package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// recordConn records the requests the server makes of the client and the
// progress it sends, in order, and refuses the requests refuse names.
type recordConn struct {
	fakeConn

	refuse string

	mu     sync.Mutex
	events []string // "call <method>" or "progress <kind> <message>"
}

func (c *recordConn) Call(_ context.Context, method string, _, _ any) (jsonrpc2.ID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.events = append(c.events, "call "+method)

	if method == c.refuse {
		return jsonrpc2.ID{}, errors.New("refused")
	}

	return jsonrpc2.ID{}, nil
}

func (c *recordConn) Notify(_ context.Context, method string, params any) error {
	if method != protocol.MethodProgress {
		return nil
	}

	b, err := json.Marshal(params)
	if err != nil {
		return err
	}

	var p struct {
		Value struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"value"`
	}

	_ = json.Unmarshal(b, &p)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.events = append(c.events, "progress "+p.Value.Kind+" "+p.Value.Message)

	return nil
}

func (c *recordConn) taken() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := c.events
	c.events = nil

	return out
}

func refreshServer(t *testing.T) (*Server, *recordConn) {
	t.Helper()

	conn := &recordConn{}
	s := NewServer(conn, cflog.NewLogger(false))
	s.Features.SemanticTokens, s.Features.InlayHints, s.References = true, true, true
	s.refreshes = refreshSupport{semanticTokens: true, inlayHints: true, codeLens: true}
	s.clientReady.Store(true)
	t.Cleanup(s.stopRefresh)

	return s, conn
}

var allRefreshes = []string{
	"call " + protocol.MethodWorkspaceSemanticTokensRefresh,
	"call " + protocol.MethodWorkspaceInlayHintRefresh,
	"call " + protocol.MethodWorkspaceCodeLensRefresh,
}

// A burst of changes is one refresh, of what the client takes and the session
// serves, sent once the burst is over.
func TestARefreshIsSentOnceForABurst(t *testing.T) {
	s, conn := refreshServer(t)

	for range 5 {
		s.scheduleRefresh()
		time.Sleep(refreshDelay / 10)
	}

	if got := conn.taken(); len(got) != 0 {
		t.Fatalf("refreshes during the burst: %v", got)
	}

	time.Sleep(2 * refreshDelay)

	if got := conn.taken(); !slices.Equal(got, allRefreshes) {
		t.Fatalf("after the burst: %v, want %v", got, allRefreshes)
	}

	// A feature switched off, or a client that does not take one, is not
	// asked; references off means no code lenses.
	s.Features.InlayHints, s.References = false, false
	s.refreshes.semanticTokens = false
	s.scheduleRefresh()
	time.Sleep(2 * refreshDelay)

	if got := conn.taken(); len(got) != 0 {
		t.Fatalf("refreshes for nothing served: %v", got)
	}
}

// No refresh is sent before the client says it is initialized, or once the
// session is shutting down.
func TestNoRefreshBeforeInitializedOrAfterShutdown(t *testing.T) {
	s, conn := refreshServer(t)

	s.clientReady.Store(false)
	s.scheduleRefresh()
	time.Sleep(2 * refreshDelay)

	if got := conn.taken(); len(got) != 0 {
		t.Fatalf("refreshes before initialized: %v", got)
	}

	s.clientReady.Store(true)
	s.scheduleRefresh()
	s.stopRefresh()
	s.scheduleRefresh()
	time.Sleep(2 * refreshDelay)

	if got := conn.taken(); len(got) != 0 {
		t.Fatalf("refreshes after shutdown: %v", got)
	}
}

// Indexing the workspace ends with a refresh, so what the editor was given
// while the index filled is asked for again.
func TestIndexingTheWorkspaceRefreshesTheEditor(t *testing.T) {
	s, conn := refreshServer(t)
	dir := t.TempDir()
	s.WorkspaceFolders = []string{dir}
	s.addWorkspaceRoot(dir)

	s.indexWorkspace()
	time.Sleep(2 * refreshDelay)

	if got := conn.taken(); !slices.Equal(got, allRefreshes) {
		t.Fatalf("after indexing: %v, want %v", got, allRefreshes)
	}
}

func TestRefreshesFollowTheClient(t *testing.T) {
	yes := true

	got := clientRefreshes(protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
		SemanticTokens: &protocol.SemanticTokensWorkspaceClientCapabilities{RefreshSupport: &yes},
		CodeLens:       &protocol.CodeLensWorkspaceClientCapabilities{},
	}})

	if want := (refreshSupport{semanticTokens: true}); got != want {
		t.Errorf("refreshes %+v, want %+v", got, want)
	}

	if got := clientRefreshes(protocol.ClientCapabilities{}); got != (refreshSupport{}) {
		t.Errorf("a client with no workspace capabilities takes %+v", got)
	}
}

// A progress asks the client for its token first, and reports nothing on one
// it was not given: a client that does not take progress, one not yet
// initialized, or one that refused.
func TestProgressIsShownOnlyOnATokenTheClientCreated(t *testing.T) {
	conn := &recordConn{}
	s := NewServer(conn, cflog.NewLogger(false))
	ctx := context.Background()

	run := func() []string {
		p := s.startProgress(ctx, "Lint", "a.cfm", nil, nil)
		p.end(ctx, "")

		return conn.taken()
	}

	if got := run(); len(got) != 0 {
		t.Fatalf("a client that does not take progress was sent %v", got)
	}

	s.workDoneProgress = true

	if got := run(); len(got) != 0 {
		t.Fatalf("a client not yet initialized was sent %v", got)
	}

	s.clientReady.Store(true)

	want := []string{"call " + protocol.MethodWindowWorkDoneProgressCreate, "progress begin a.cfm", "progress end "}
	if got := run(); !slices.Equal(got, want) {
		t.Fatalf("progress %v, want %v", got, want)
	}

	conn.refuse = protocol.MethodWindowWorkDoneProgressCreate

	if got := run(); !slices.Equal(got, want[:1]) {
		t.Fatalf("after a refused token: %v, want only the request", got)
	}
}

// Indexing reports how many files are done, at most every progressInterval,
// and ends with the total.
func TestIndexingReportsItsProgress(t *testing.T) {
	conn := &recordConn{}
	s := NewServer(conn, cflog.NewLogger(false))
	s.workDoneProgress = true
	s.clientReady.Store(true)

	var done atomic.Int64

	stop := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		s.indexProgress(200, &done, stop)
	}()

	for i := range 8 {
		done.Store(int64(25 * (i + 1)))
		time.Sleep(progressInterval / 2)
	}

	close(stop)
	<-finished

	got := conn.taken()
	if len(got) < 4 || got[0] != "call "+protocol.MethodWindowWorkDoneProgressCreate || !strings.HasPrefix(got[1], "progress begin ") || !strings.HasSuffix(got[1], "/200 files") || got[len(got)-1] != "progress end 200 files indexed" {
		t.Fatalf("progress %v, want the token, a begin, reports and an end", got)
	}

	reports := 0

	for _, e := range got[2 : len(got)-1] {
		if !strings.HasPrefix(e, "progress report") {
			t.Fatalf("progress %v: %q between begin and end", got, e)
		}

		reports++
	}

	// Eight updates over four intervals: no more reports than intervals.
	if reports == 0 || reports > 5 {
		t.Fatalf("%d reports in %v, want one per interval at most", reports, got)
	}
}

// A cancellable progress shows a cancel button, and pressing it stops the work
// behind it; once the progress has ended, or for one that took no cancel, the
// button's request does nothing.
func TestTheCancelButtonStopsTheWork(t *testing.T) {
	conn := &recordConn{}
	s := NewServer(conn, cflog.NewLogger(false))
	s.workDoneProgress = true
	s.clientReady.Store(true)

	ctx := context.Background()

	press := func(p *workProgress) {
		raw, err := json.Marshal(map[string]any{"token": p.token})
		if err != nil {
			t.Fatal(err)
		}

		s.handleWorkDoneProgressCancel(raw)
	}

	work, cancel := context.WithCancel(ctx)
	defer cancel()

	p := s.startProgress(work, "Lint", "a.cfm", nil, cancel)
	press(p)

	if work.Err() == nil {
		t.Fatal("the cancel button did not stop the work")
	}

	p.end(ctx, "")

	var cancelled atomic.Bool

	later := s.startProgress(ctx, "Lint", "b.cfm", nil, func() { cancelled.Store(true) })
	later.end(ctx, "")
	press(later)

	plain := s.startProgress(ctx, "Indexing", "c", nil, nil)
	press(plain)
	plain.end(ctx, "")

	if cancelled.Load() {
		t.Error("a progress that had ended was cancelled")
	}
}
