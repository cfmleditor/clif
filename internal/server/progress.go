package server

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// progressInterval is how often a running progress reports, at most.
const progressInterval = 250 * time.Millisecond

// clientShowsProgress reports whether the client takes progress the server
// starts (window/workDoneProgress/create).
func clientShowsProgress(caps protocol.ClientCapabilities) bool {
	return caps.Window != nil && caps.Window.WorkDoneProgress != nil && *caps.Window.WorkDoneProgress
}

// workProgress is one piece of work shown in the editor's progress UI.
//
// The editor shows only progress whose token it created, at the server's
// request (window/workDoneProgress/create); a $/progress on any other token
// is one it never asked for, which a strict client logs as an error. So a
// progress starts by asking for its token, and one the client did not grant
// (it does not take progress, has not said it is initialized, or refused)
// reports nothing, at no cost to the work it would have shown.
type workProgress struct {
	s     *Server
	token protocol.String

	mu      sync.Mutex
	started bool
	ended   bool
	last    time.Time
	pct     uint32
}

// startProgress begins a progress titled title, with message as its first
// line and pct as its percentage (nil for work with no measure of how far it
// has gone), or answers one that reports nothing. It waits for the client to
// create the token: call it off the read loop.
//
// With a cancel, the editor shows a cancel button, and pressing it
// (window/workDoneProgress/cancel) calls cancel: the work stops and ends its
// progress as it would have anyway. Only work it is safe to abandon takes one.
func (s *Server) startProgress(ctx context.Context, title, message string, pct *uint32, cancel context.CancelFunc) *workProgress {
	p := &workProgress{s: s}
	if !s.workDoneProgress || !s.clientReady.Load() || s.conn == nil {
		return p
	}

	p.token = protocol.String(fmt.Sprintf("clif-%d", s.progressSeq.Add(1)))

	jsonrpc2.Async(ctx)

	if _, err := s.conn.Call(ctx, protocol.MethodWindowWorkDoneProgressCreate, &protocol.WorkDoneProgressCreateParams{Token: p.token}, nil); err != nil {
		return p
	}

	p.started, p.last = true, time.Now()
	if pct != nil {
		p.pct = *pct
	}

	begin := &protocol.WorkDoneProgressBegin{Kind: "begin", Title: title, Message: &message, Percentage: pct}
	if cancel != nil {
		begin.Cancellable = new(true)

		s.progressCancels.Store(p.token, cancel)
	}

	p.send(ctx, begin)

	return p
}

// report updates the progress to done of total, with message, at most once
// every progressInterval and only when the percentage moved.
func (p *workProgress) report(ctx context.Context, done, total int, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.started || p.ended || total <= 0 {
		return
	}

	pct := conv.Uint32(min(100, done*100/total))
	if pct == p.pct || time.Since(p.last) < progressInterval {
		return
	}

	p.pct, p.last = pct, time.Now()
	p.send(ctx, &protocol.WorkDoneProgressReport{Kind: "report", Message: &message, Percentage: &pct})
}

// end ends the progress, with message as its last line; once.
func (p *workProgress) end(ctx context.Context, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.started || p.ended {
		return
	}

	p.ended = true
	p.s.progressCancels.Delete(p.token)

	end := &protocol.WorkDoneProgressEnd{Kind: "end"}
	if message != "" {
		end.Message = &message
	}

	p.send(ctx, end)
}

func (p *workProgress) send(ctx context.Context, value any) {
	p.s.notify(ctx, protocol.MethodProgress, map[string]any{"token": p.token, "value": value})
}

// indexProgress shows the workspace being indexed: started once the client
// has said it is initialized (indexing begins before, at initialize, and an
// index finished by then needs no progress), and reporting how many of total
// files are done, read from done, until stop is closed.
func (s *Server) indexProgress(total int, done *atomic.Int64, stop <-chan struct{}) {
	if !s.workDoneProgress || total == 0 {
		return
	}

	ctx := context.Background()
	tick := time.NewTicker(progressInterval)

	defer tick.Stop()

	var p *workProgress

	for {
		select {
		case <-stop:
			if p != nil {
				p.end(ctx, fmt.Sprintf("%d files indexed", total))
			}

			return
		case <-tick.C:
			if p == nil {
				if !s.clientReady.Load() {
					continue
				}

				n := int(done.Load())
				// Not cancellable: every feature reads the index, and one
				// abandoned part way is wrong rather than smaller.
				p = s.startProgress(ctx, "Indexing CFML workspace", fmt.Sprintf("%d/%d files", n, total), new(conv.Uint32(min(100, n*100/total))), nil)

				continue
			}

			n := int(done.Load())
			p.report(ctx, n, total, fmt.Sprintf("%d/%d files", n, total))
		}
	}
}

// handleWorkDoneProgressCancel stops the work behind a cancellable progress
// whose cancel button the user pressed. A token that is not running (ended
// already, or never cancellable) is ignored.
func (s *Server) handleWorkDoneProgressCancel(rawParams []byte) {
	var params struct {
		Token jsontext.Value `json:"token"`
	}

	if err := json.Unmarshal(rawParams, &params); err != nil {
		return
	}

	// Every token the server makes is a string.
	var token string
	if err := json.Unmarshal(params.Token, &token); err != nil {
		return
	}

	if v, ok := s.progressCancels.LoadAndDelete(protocol.String(token)); ok {
		if cancel, ok := v.(context.CancelFunc); ok {
			cancel()
		}
	}
}
