// Package dapsession is a cfdebug.Debugger that drives another engine's own
// debugger over the Debug Adapter Protocol: Lucee's Extension Debugger, which
// runs inside the server and listens on a TCP port. clif's prompt and MCP
// tools use it as they use the Adobe ColdFusion session, which reads the JVM
// itself over JDWP.
//
// It adds nothing the adapter lacks: there are no JVM locals, compiled-class
// list or class catchpoints here, and those return cfdebug.ErrUnsupported.
package dapsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
	"github.com/cfmleditor/clif/internal/dapclient"
)

// Options configure an attachment.
type Options struct {
	// OnEvent receives stops, breakpoint changes, messages and the end of the
	// session. It is called from one goroutine, in order.
	OnEvent func(cfdebug.Event)
	// Addr is where the adapter listens, "host:port".
	Addr string
	// Secret is the adapter's shared secret (Lucee's LUCEE_DAP_SECRET).
	Secret string
	// PathMaps translate the server's paths (Remote) to this machine's (Local).
	PathMaps    []cfdebug.PathMap
	SourceRoots []string
	// Engine is what the adapter debugs, reported by Engine().
	Engine cfdebug.Engine
	// Timeout bounds the connection and each handshake step (default 15s).
	Timeout time.Duration
}

type breakpoint struct {
	file, path, cond string
	hit, logMsg      string
	id, line, actual int
	dapID            int
	verified         bool
	deleted          bool
}

// Session is one attachment to an adapter.
type Session struct {
	c    *dapclient.Client
	opts Options
	// mu guards everything below; no call to the adapter is made holding it.
	mu         sync.Mutex
	bpSyncMu   sync.Mutex // serializes setBreakpoints calls so out-of-order responses cannot overwrite newer state
	bps        []*breakpoint
	bpsByPath  map[string][]*breakpoint
	bpsByDAPID map[int]*breakpoint
	nextBP     int
	stops      []*cfdebug.Stop
	stopGen    uint64
	frames     map[cfdebug.ThreadID][]frame
	srcLine    map[string][]string
	emitMu     sync.Mutex
	done       chan struct{}
	once       sync.Once
	closed     bool

	detaching atomic.Bool
}

type frame struct {
	loc cfdebug.Location
	id  int
}

var _ cfdebug.Debugger = (*Session)(nil)

// Attach connects to the adapter, attaches, and runs the handshake.
func Attach(ctx context.Context, o *Options) (*Session, error) {
	if o == nil {
		return nil, errors.New("dapsession: options required")
	}

	opts := *o
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}

	s := &Session{
		opts:       opts,
		bpsByPath:  map[string][]*breakpoint{},
		bpsByDAPID: map[int]*breakpoint{},
		frames:     map[cfdebug.ThreadID][]frame{},
		done:       make(chan struct{}),
		srcLine:    map[string][]string{},
	}

	initialized := make(chan struct{}, 1)

	var (
		evMu     sync.Mutex
		attached bool
		aborted  bool
		pending  []dapclient.Event
	)

	c, err := dapclient.Dial(ctx, opts.Addr, opts.Timeout, func(e dapclient.Event) {
		if e.Name == "initialized" {
			select {
			case initialized <- struct{}{}:
			default:
			}

			return
		}

		evMu.Lock()
		if aborted {
			evMu.Unlock()

			return
		}

		if !attached {
			pending = append(pending, e)
			evMu.Unlock()

			return
		}
		evMu.Unlock()

		s.onEvent(e)
	})
	if err != nil {
		return nil, fmt.Errorf("cannot connect to the debugger at %s: %w", opts.Addr, err)
	}

	s.c = c

	if err := s.handshake(ctx, initialized); err != nil {
		// Attach reports the error; the connection closing is not news.
		s.detaching.Store(true)

		evMu.Lock()
		aborted = true
		pending = nil
		evMu.Unlock()

		s.c.Close()

		return nil, err
	}

	// Drain any events that arrived during the handshake in FIFO order before
	// handing off directly to dapclient's eventLoop. Keeping attached=false
	// while draining guarantees s.onEvent is never invoked concurrently.
	for {
		evMu.Lock()
		if len(pending) == 0 {
			attached = true
			evMu.Unlock()

			break
		}

		batch := pending
		pending = nil
		evMu.Unlock()

		for _, e := range batch {
			s.onEvent(e)
		}
	}

	go func() {
		<-c.Done()
		s.finish("The debugger's connection closed.")
	}()

	return s, nil
}

func (s *Session) call(ctx context.Context, cmd string, args, out any) error {
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()

	return s.c.Call(ctx, cmd, args, out)
}

func (s *Session) handshake(ctx context.Context, initialized <-chan struct{}) error {
	init := map[string]any{
		"clientID": "clif", "clientName": "clif", "adapterID": "cfml",
		"linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path",
		"supportsVariableType": true,
	}

	if err := s.call(ctx, "initialize", init, nil); err != nil {
		return err
	}

	host, port, err := net.SplitHostPort(s.opts.Addr)
	if err != nil {
		host, port, _ = strings.Cut(s.opts.Addr, ":")
	}

	args := map[string]any{
		"type": "cfml", "request": "attach", "name": "clif",
		"hostName": host, "secret": s.opts.Secret,
	}

	if n := atoi(port); n > 0 {
		args["port"] = n
	}

	if len(s.opts.PathMaps) > 0 {
		var ts []map[string]string
		for _, m := range s.opts.PathMaps {
			ts = append(ts, map[string]string{"idePrefix": m.Local, "serverPrefix": m.Remote})
		}

		args["pathTransforms"] = ts
	}

	// Some adapters answer attach only after configurationDone, others before
	// they send `initialized`: send it, then take whichever comes first.
	attached := make(chan error, 1)

	go func() { attached <- s.call(ctx, "attach", args, nil) }()

	select {
	case <-initialized:
	case err := <-attached:
		if err != nil {
			return err
		}

		attached <- nil
	case <-time.After(s.opts.Timeout):
		return errors.New("the debugger did not answer the attach request")
	}

	// Adapters that take it send an empty configurationDone happily; one that
	// does not support it only needs it to be harmless.
	_ = s.call(ctx, "configurationDone", nil, nil)

	select {
	case err := <-attached:
		return err
	case <-time.After(s.opts.Timeout):
		return errors.New("the debugger did not finish attaching")
	}
}

func atoi(s string) int {
	n := 0

	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}

		n = n*10 + int(r-'0')
	}

	return n
}

func (s *Session) emit(e cfdebug.Event) {
	if s.opts.OnEvent != nil {
		s.emitMu.Lock()
		s.opts.OnEvent(e)
		s.emitMu.Unlock()
	}
}

func (s *Session) finish(msg string) {
	s.once.Do(func() {
		if s.detaching.Load() {
			msg = ""
		}

		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		close(s.done)

		if msg != "" {
			s.emit(cfdebug.Event{Kind: cfdebug.EventExited, Message: msg})
		}
	})
}

// onEvent handles an adapter event, in order.
func (s *Session) onEvent(e dapclient.Event) {
	switch e.Name {
	case "stopped":
		var b struct {
			Reason           string `json:"reason"`
			Description      string `json:"description"`
			Text             string `json:"text"`
			ThreadID         uint64 `json:"threadId"`
			HitBreakpointIDs []int  `json:"hitBreakpointIds"`
		}

		if json.Unmarshal(e.Body, &b) == nil {
			s.stopped(&b.Reason, b.Text, b.Description, cfdebug.ThreadID(b.ThreadID), b.HitBreakpointIDs)
		}
	case "continued":
		var b struct {
			ThreadID uint64 `json:"threadId"`
			All      bool   `json:"allThreadsContinued"`
		}

		if json.Unmarshal(e.Body, &b) == nil {
			s.mu.Lock()
			s.dropLocked(cfdebug.ThreadID(b.ThreadID), b.All)
			s.mu.Unlock()
		}
	case "terminated", "exited":
		s.finish("The debuggee ended.")
	case "breakpoint":
		var b struct {
			Breakpoint struct {
				Line     int  `json:"line"`
				ID       int  `json:"id"`
				Verified bool `json:"verified"`
			} `json:"breakpoint"`
		}

		if json.Unmarshal(e.Body, &b) == nil {
			s.breakpointChanged(b.Breakpoint.ID, b.Breakpoint.Line, b.Breakpoint.Verified)
		}
	case "output":
		var b struct {
			Output string `json:"output"`
		}

		if json.Unmarshal(e.Body, &b) == nil && strings.TrimSpace(b.Output) != "" {
			s.emit(cfdebug.Event{Kind: cfdebug.EventMessage, Message: strings.TrimRight(b.Output, "\r\n")})
		}
	}
}

func (s *Session) hasStopLocked(t cfdebug.ThreadID) bool {
	for _, st := range s.stops {
		if st.Thread == t {
			return true
		}
	}

	return false
}

func (s *Session) dropLocked(t cfdebug.ThreadID, all bool) {
	s.stopGen++

	if all {
		clear(s.frames)
		s.stops = s.stops[:0]

		return
	}

	delete(s.frames, t)

	keep := s.stops[:0]

	for _, st := range s.stops {
		if st.Thread != t {
			keep = append(keep, st)
		}
	}

	s.stops = keep
}

func (s *Session) stopped(reason *string, text, desc string, t cfdebug.ThreadID, hits []int) {
	// A stop whose stack cannot be read is still a stop: the adapter holds the
	// thread, and saying nothing would leave the request stuck unseen.
	var where cfdebug.Location

	frames, err := s.fetchFrames(t)
	if err != nil || len(frames) == 0 {
		s.emit(cfdebug.Event{Kind: cfdebug.EventMessage, Message: fmt.Sprintf("thread %d stopped, but its stack could not be read", t)})
	} else {
		where = frames[0].loc
	}

	name := s.threadName(t)
	st := &cfdebug.Stop{Thread: t, ThreadName: name, Reason: mapReason(*reason), Location: where}

	if st.Reason == "exception" {
		st.Exception = cmpOr(text, desc)
	}

	s.mu.Lock()

	for _, h := range hits {
		if h == 0 {
			continue
		}

		if bp, ok := s.bpsByDAPID[h]; ok {
			st.Breakpoint = bp.id
			bp.verified = true
		}
	}

	s.dropLocked(t, false)

	if err == nil {
		s.frames[t] = frames
	}

	s.stops = append(s.stops, st)
	s.mu.Unlock()

	s.emit(cfdebug.Event{Kind: cfdebug.EventStopped, Stop: st})
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

func mapReason(r string) string {
	switch r {
	case "breakpoint", "step", "pause", "exception":
		return r
	}

	return "step"
}

func (s *Session) threadName(t cfdebug.ThreadID) string {
	ts, err := s.Threads()
	if err != nil {
		return ""
	}

	for _, x := range ts {
		if x.ID == t {
			return x.Name
		}
	}

	return ""
}

// fetchFrames fetches a thread's stack without modifying the cache.
func (s *Session) fetchFrames(t cfdebug.ThreadID) ([]frame, error) {
	var out struct {
		Frames []struct {
			Source *struct {
				Path string `json:"path"`
				Name string `json:"name"`
			} `json:"source"`
			Name string `json:"name"`
			ID   int    `json:"id"`
			Line int    `json:"line"`
		} `json:"stackFrames"`
	}

	if err := s.call(context.Background(), "stackTrace", map[string]any{"threadId": uint64(t)}, &out); err != nil {
		return nil, err
	}

	fs := make([]frame, 0, len(out.Frames))

	for _, f := range out.Frames {
		loc := cfdebug.Location{Method: f.Name, Line: f.Line}

		if f.Source != nil {
			loc.Source = cmpOr(f.Source.Path, f.Source.Name)
		}

		loc.CFML = cfdebug.IsCFMLPath(loc.Source)
		fs = append(fs, frame{loc: loc, id: f.ID})
	}

	return fs, nil
}

// loadFrames fetches and caches a thread's stack if the thread remained
// stopped across the RPC.
func (s *Session) loadFrames(t cfdebug.ThreadID) ([]frame, error) {
	s.mu.Lock()
	gen := s.stopGen
	wasStopped := s.hasStopLocked(t)
	s.mu.Unlock()

	fs, err := s.fetchFrames(t)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if wasStopped && s.stopGen == gen && s.hasStopLocked(t) {
		s.frames[t] = fs
	}
	s.mu.Unlock()

	return fs, nil
}

func (s *Session) frameID(t cfdebug.ThreadID, idx int) (int, error) {
	s.mu.Lock()
	fs, ok := s.frames[t]
	s.mu.Unlock()

	if !ok {
		var err error
		if fs, err = s.loadFrames(t); err != nil {
			return 0, err
		}
	}

	if idx < 0 || idx >= len(fs) {
		return 0, fmt.Errorf("no frame %d", idx)
	}

	return fs[idx].id, nil
}

// ---- cfdebug.Debugger -----------------------------------------------------

// VM names the adapter.
func (s *Session) VM() string { return "a debug adapter" }

// Engine is the engine the adapter debugs.
func (s *Session) Engine() cfdebug.Engine { return s.opts.Engine }

// CompiledTemplates is unknown to a DAP debugger.
func (s *Session) CompiledTemplates() int { return 0 }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Detach disconnects from the adapter, leaving the server running.
func (s *Session) Detach() {
	if !s.detaching.CompareAndSwap(false, true) {
		<-s.done

		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_ = s.c.Call(ctx, "disconnect", map[string]any{"terminateDebuggee": false}, nil)

	s.c.Close()
	s.finish("")
}

// CompiledClasses is not something a DAP debugger lists.
func (s *Session) CompiledClasses(string) []cfdebug.ClassInfo { return nil }

// LocalPath finds a template on this machine.
func (s *Session) LocalPath(src string) string {
	return cfdebug.ResolveLocal(src, s.opts.PathMaps, s.opts.SourceRoots)
}

// SourceLines reads a local file.
func (s *Session) SourceLines(local string) ([]string, error) {
	return cfdebug.ReadSourceLines(local)
}

// Locals has no meaning without a JVM.
func (s *Session) Locals(cfdebug.ThreadID, int) ([]cfdebug.Variable, error) {
	return nil, cfdebug.ErrUnsupported
}

// CatchException is not supported: a DAP debugger's exception filters are its own.
func (s *Session) CatchException(string) error {
	return fmt.Errorf("catchpoints on a Java class: %w", cfdebug.ErrUnsupported)
}

// ClearCatches clears nothing: none can be set.
func (s *Session) ClearCatches() int { return 0 }

// Stopped lists the stopped threads, oldest first.
func (s *Session) Stopped() []cfdebug.Stop {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]cfdebug.Stop, 0, len(s.stops))
	for _, st := range s.stops {
		out = append(out, *st)
	}

	return out
}

// Threads lists the adapter's threads.
func (s *Session) Threads() ([]cfdebug.ThreadInfo, error) {
	var out struct {
		Threads []struct {
			Name string `json:"name"`
			ID   uint64 `json:"id"`
		} `json:"threads"`
	}

	if err := s.call(context.Background(), "threads", nil, &out); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	held := map[cfdebug.ThreadID]bool{}
	for _, st := range s.stops {
		held[st.Thread] = true
	}

	ts := make([]cfdebug.ThreadInfo, 0, len(out.Threads))
	for _, t := range out.Threads {
		id := cfdebug.ThreadID(t.ID)
		ts = append(ts, cfdebug.ThreadInfo{ID: id, Name: t.Name, Stopped: held[id], Running: !held[id]})
	}

	return ts, nil
}

// Frames lists a stopped thread's stack.
func (s *Session) Frames(t cfdebug.ThreadID) ([]cfdebug.Frame, error) {
	if t == 0 {
		st := s.Stopped()
		if len(st) == 0 {
			return nil, errors.New("no thread is stopped")
		}

		t = st[len(st)-1].Thread
	}

	fs, err := s.loadFrames(t)
	if err != nil {
		return nil, err
	}

	out := make([]cfdebug.Frame, len(fs))
	for i := range fs {
		out[i] = cfdebug.Frame{Index: i, Location: fs[i].loc}
	}

	return out, nil
}

func (s *Session) thread(t cfdebug.ThreadID) (cfdebug.ThreadID, error) {
	if t != 0 {
		return t, nil
	}

	st := s.Stopped()
	if len(st) == 0 {
		return 0, errors.New("no thread is stopped")
	}

	return st[len(st)-1].Thread, nil
}

// SetBreakpoint sets a breakpoint, resending the file's set (DAP replaces them
// per file).
func (s *Session) SetBreakpoint(file string, line int, cond string) (cfdebug.BreakpointInfo, error) {
	return s.SetBreakpointWith(file, line, cfdebug.BreakpointOptions{Condition: cond})
}

// SetBreakpointWith is SetBreakpoint with a hit condition and a log message,
// which the engine's debugger judges itself.
func (s *Session) SetBreakpointWith(file string, line int, o cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error) {
	if file == "" || line < 1 {
		return cfdebug.BreakpointInfo{}, errors.New("a breakpoint needs a template and a line number")
	}

	// The adapter runs in the server, with a working directory of its own: a file
	// found from this one is named in full.
	path := s.LocalPath(file)
	if path == "" {
		path = file
	} else if full, err := filepath.Abs(path); err == nil {
		path = full
	}

	s.mu.Lock()
	s.nextBP++
	bp := &breakpoint{id: s.nextBP, file: file, path: path, line: line, cond: o.Condition, hit: o.HitCondition, logMsg: o.LogMessage}
	s.bps = append(s.bps, bp)
	s.bpsByPath[path] = append(s.bpsByPath[path], bp)
	s.mu.Unlock()

	if err := s.sendBreakpoints(path); err != nil {
		s.mu.Lock()
		s.removeBreakpointLocked(bp.id)
		s.mu.Unlock()

		return cfdebug.BreakpointInfo{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.info(bp), nil
}

// SetFunctionBreakpoint is not offered: the adapters in front of other engines'
// debuggers take a file and line.
func (s *Session) SetFunctionBreakpoint(string, cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error) {
	return cfdebug.BreakpointInfo{}, cfdebug.ErrUnsupported
}

func (s *Session) info(bp *breakpoint) cfdebug.BreakpointInfo {
	bi := cfdebug.BreakpointInfo{
		ID: bp.id, File: bp.file, Line: bp.line, ActualLine: bp.line, Condition: bp.cond,
		HitCondition: bp.hit, LogMessage: bp.logMsg,
	}
	if bp.actual != 0 {
		bi.ActualLine = bp.actual
	}

	if bp.verified {
		bi.Sources = []string{bp.path}
	}

	return bi
}

func (s *Session) sendBreakpoints(path string) error {
	s.bpSyncMu.Lock()
	defer s.bpSyncMu.Unlock()

	s.mu.Lock()

	list := s.bpsByPath[path]
	mine := make([]*breakpoint, len(list))
	copy(mine, list)

	// Never nil: an empty list is how a file's breakpoints are cleared, and
	// Lucee ignores a null one.
	specs := make([]map[string]any, 0, len(mine))

	for _, bp := range mine {
		spec := map[string]any{"line": bp.line}
		if bp.cond != "" {
			spec["condition"] = bp.cond
		}

		if bp.hit != "" {
			spec["hitCondition"] = bp.hit
		}

		if bp.logMsg != "" {
			spec["logMessage"] = bp.logMsg
		}

		specs = append(specs, spec)
	}
	s.mu.Unlock()

	var out struct {
		Breakpoints []struct {
			Message  string `json:"message"`
			ID       int    `json:"id"`
			Line     int    `json:"line"`
			Verified bool   `json:"verified"`
		} `json:"breakpoints"`
	}

	req := map[string]any{"source": map[string]any{"path": path}, "breakpoints": specs}

	if err := s.call(context.Background(), "setBreakpoints", req, &out); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, bp := range mine {
		if i >= len(out.Breakpoints) {
			break
		}

		if bp.deleted {
			continue
		}

		r := out.Breakpoints[i]
		if bp.dapID != 0 && bp.dapID != r.ID && s.bpsByDAPID[bp.dapID] == bp {
			delete(s.bpsByDAPID, bp.dapID)
		}

		bp.dapID, bp.verified = r.ID, r.Verified
		if r.ID != 0 {
			s.bpsByDAPID[r.ID] = bp
		}

		if r.Line > 0 {
			bp.actual = r.Line
		}
	}

	return nil
}

func (s *Session) breakpointChanged(dapID, line int, verified bool) {
	s.mu.Lock()

	var info *cfdebug.BreakpointInfo

	if dapID != 0 {
		if bp, ok := s.bpsByDAPID[dapID]; ok {
			bp.verified = verified

			if line > 0 {
				bp.actual = line
			}

			bi := s.info(bp)
			info = &bi
		}
	}
	s.mu.Unlock()

	if info != nil && verified {
		s.emit(cfdebug.Event{
			Kind: cfdebug.EventBreakpointResolved, Breakpoint: info,
			Message: fmt.Sprintf("Breakpoint %d resolved at %s:%d", info.ID, info.File, info.ActualLine),
		})
	}
}

// Breakpoints lists the breakpoints.
func (s *Session) Breakpoints() []cfdebug.BreakpointInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]cfdebug.BreakpointInfo, 0, len(s.bps))
	for _, bp := range s.bps {
		out = append(out, s.info(bp))
	}

	return out
}

func (s *Session) removeBreakpointLocked(id int) (int, map[string]bool) {
	n := 0
	paths := map[string]bool{}

	keep := s.bps[:0]

	for _, bp := range s.bps {
		if id == 0 || bp.id == id {
			n++

			bp.deleted = true
			paths[bp.path] = true

			if bp.dapID != 0 && s.bpsByDAPID[bp.dapID] == bp {
				delete(s.bpsByDAPID, bp.dapID)
			}
		} else {
			keep = append(keep, bp)
		}
	}

	s.bps = keep

	for p := range paths {
		if id == 0 {
			delete(s.bpsByPath, p)

			continue
		}

		filtered := s.bpsByPath[p][:0]
		for _, bp := range s.bpsByPath[p] {
			if bp.id != id {
				filtered = append(filtered, bp)
			}
		}

		if len(filtered) == 0 {
			delete(s.bpsByPath, p)
		} else {
			s.bpsByPath[p] = filtered
		}
	}

	return n, paths
}

// DeleteBreakpoint removes one breakpoint, or every one when id is 0.
func (s *Session) DeleteBreakpoint(id int) int {
	s.mu.Lock()
	n, paths := s.removeBreakpointLocked(id)
	s.mu.Unlock()

	for p := range paths {
		_ = s.sendBreakpoints(p)
	}

	return n
}

// release forgets a thread's stop and frames before it is told to run, and
// returns a way to put them back should the adapter refuse. Dropping them
// afterwards instead could erase the next stop, which the adapter may report
// before it has finished answering.
func (s *Session) release(t cfdebug.ThreadID) (undo func()) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var stops []*cfdebug.Stop

	for _, st := range s.stops {
		if st.Thread == t {
			stops = append(stops, st)
		}
	}

	frames := s.frames[t]

	s.dropLocked(t, false)

	return func() {
		s.mu.Lock()
		s.stopGen++
		s.stops = append(s.stops, stops...)

		if frames != nil {
			s.frames[t] = frames
		}

		s.mu.Unlock()
	}
}

// Continue resumes a stopped thread (0: the most recent stop).
func (s *Session) Continue(t cfdebug.ThreadID) error {
	t, err := s.thread(t)
	if err != nil {
		return err
	}

	undo := s.release(t)

	if err := s.call(context.Background(), "continue", map[string]any{"threadId": uint64(t)}, nil); err != nil {
		undo()

		return err
	}

	return nil
}

// ContinueAll resumes every stopped thread.
func (s *Session) ContinueAll() int {
	n := 0

	stops := s.Stopped()
	for i := range stops {
		if s.Continue(stops[i].Thread) == nil {
			n++
		}
	}

	return n
}

// Pause asks the adapter to pause a thread.
func (s *Session) Pause(t cfdebug.ThreadID) error {
	if t == 0 {
		return errors.New("name the thread to pause: threads shows them")
	}

	return s.call(context.Background(), "pause", map[string]any{"threadId": uint64(t)}, nil)
}

// Step resumes a stopped thread for one step.
func (s *Session) Step(t cfdebug.ThreadID, kind cfdebug.StepKind) error {
	t, err := s.thread(t)
	if err != nil {
		return err
	}

	cmd := map[cfdebug.StepKind]string{
		cfdebug.StepOver: "next", cfdebug.StepInto: "stepIn", cfdebug.StepOut: "stepOut",
	}[kind]
	if cmd == "" {
		return errors.New("unknown step kind")
	}

	undo := s.release(t)

	if err := s.call(context.Background(), cmd, map[string]any{"threadId": uint64(t)}, nil); err != nil {
		undo()

		return err
	}

	return nil
}
