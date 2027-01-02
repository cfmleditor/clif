// Package cfdap serves the Debug Adapter Protocol over a cfdebug.Session, so
// an editor can debug CFML on a running Adobe ColdFusion server.
//
// The adapter speaks DAP on a reader and a writer (stdio, for `clif debug
// --dap`). The editor sends `attach`; there is no `launch`, since the server
// is already running.
package cfdap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/cfdebug"
	cflog "github.com/cfmleditor/clif/internal/log"
)

// debugger is the part of cfdebug.Session the adapter uses.
type debugger interface {
	SetBreakpointWith(file string, line int, o cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error)
	SetFunctionBreakpoint(name string, o cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error)
	Breakpoints() []cfdebug.BreakpointInfo
	DeleteBreakpoint(id int) int
	Threads() ([]cfdebug.ThreadInfo, error)
	Frames(t cfdebug.ThreadID) ([]cfdebug.Frame, error)
	Scope(t cfdebug.ThreadID, frame int, name string) (cfdebug.Variable, error)
	Children(t cfdebug.ThreadID, ref uint64, limit int) ([]cfdebug.Variable, error)
	Evaluate(t cfdebug.ThreadID, frame int, expr string) (cfdebug.Variable, error)
	SetValue(t cfdebug.ThreadID, frame int, expr, value string) error
	Continue(t cfdebug.ThreadID) error
	Pause(t cfdebug.ThreadID) error
	ContinueAll() int
	Step(t cfdebug.ThreadID, kind cfdebug.StepKind) error
	CatchException(class string) error
	ClearCatches() int
	ExceptionInfo(t cfdebug.ThreadID) (cfdebug.ExceptionDetails, error)
	SetWatch(t cfdebug.ThreadID, frame int, expr string, o cfdebug.BreakpointOptions) (cfdebug.WatchInfo, error)
	DeleteWatch(id int) int
	Stopped() []cfdebug.Stop
	LocalPath(src string) string
	Done() <-chan struct{}
	Detach()
}

// attachFunc connects to the server; tests replace it.
type attachFunc func(ctx context.Context, addr string, o *cfdebug.Options) (debugger, error)

func realAttach(ctx context.Context, addr string, o *cfdebug.Options) (debugger, error) {
	s, err := cfdebug.Attach(ctx, addr, o)
	if err != nil {
		return nil, err
	}

	return s, nil
}

// Server is one DAP session.
type Server struct {
	attach attachFunc
	out    io.Writer
	dbg    debugger
	// handles maps DAP's integer ids (frames, scopes, variable containers)
	// to what they stand for. A thread's entries die when it resumes.
	handles      map[int]*handle
	frameHandles map[frameKey]int
	// remote-to-local mapping for breakpoints, from the attach arguments.
	maps     []cfdebug.PathMap
	roots    []string
	bpFiles  map[string][]setBP // DAP source path -> its breakpoints
	fnBPs    []int              // the function breakpoints
	watchIDs map[string]int     // the data breakpoints, by dataId and options
	seq      int
	next     int
	mu       sync.Mutex // guards seq, handles, frameHandles, next, bpFiles, dbg
	wmu      sync.Mutex // serialises writes
	wg       sync.WaitGroup
	// allThreads lists every JVM thread; by default only stopped ones.
	// jdwp, when set, is the JDWP address every attach uses, whatever the
	// request says: the adapter is then serving one server, over TCP.
	trace      *tracer
	jdwp       string
	allThreads bool
	suspendAll bool
	javaFrames bool
	engine     cfdebug.Engine
	exiting    bool
}

type handleKind int

const (
	hFrame handleKind = iota + 1
	hScope
	hObject
)

type handle struct {
	scope  string // hScope
	path   string // evaluate/set path of the container
	thread cfdebug.ThreadID
	ref    uint64 // hObject
	size   int    // hObject: how many it holds, -1 when unknown
	frame  int
	kind   handleKind
}

type frameKey struct {
	thread cfdebug.ThreadID
	frame  int
}

// New returns a server writing to out.
func New(out io.Writer) *Server {
	return &Server{
		attach:       realAttach,
		out:          out,
		handles:      map[int]*handle{},
		frameHandles: map[frameKey]int{},
		bpFiles:      map[string][]setBP{},
		next:         1,
		trace:        newTracer(),
	}
}

// ServeConn runs one DAP session over a connection (a client that dialled in),
// attaching every request to the JDWP address jdwp.
func ServeConn(conn io.ReadWriter, jdwp, engine string) error {
	srv := New(conn)
	srv.jdwp = jdwp
	srv.engine = cfdebug.DeclaredEngine(engine)

	return srv.Run(conn)
}

// Serve runs a DAP session until the client disconnects or in ends.
//
// engine is the CFML engine the project declares (cfmlEngine in .clif.json),
// or "" when it does not; an attach request's own "cfmlEngine" overrides it.
func Serve(in io.Reader, out io.Writer, engine string) error {
	srv := New(out)
	srv.engine = cfdebug.DeclaredEngine(engine)

	return srv.Run(in)
}

// DefaultPathMaps are the path mappings every attach gets after the ones it
// names: the project's .clif.json "debugger" block, supplied by the caller.
var DefaultPathMaps []cfdebug.PathMap

type request struct {
	Command   string          `json:"command"`
	Arguments json.RawMessage `json:"arguments"`
	Seq       int             `json:"seq"`
}

type message struct {
	Type    string `json:"type"`
	Event   string `json:"event,omitempty"`
	Command string `json:"command,omitempty"`
	Message string `json:"message,omitempty"`
	Body    any    `json:"body,omitempty"`
	Seq     int    `json:"seq"`
	ReqSeq  int    `json:"request_seq,omitempty"`
	Success *bool  `json:"success,omitempty"`
}

func (s *Server) send(m *message) {
	s.wmu.Lock()
	defer s.wmu.Unlock()

	s.seq++
	m.Seq = s.seq

	data, err := json.Marshal(m)
	if err != nil {
		return
	}

	s.trace.line("->", string(data))

	_, _ = fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(data))
	_, _ = s.out.Write(data)
}

func (s *Server) event(name string, body any) {
	s.send(&message{Type: "event", Event: name, Body: body})
}

func (s *Server) reply(r *request, body any, err error) {
	ok := err == nil
	m := &message{Type: "response", ReqSeq: r.Seq, Command: r.Command, Success: &ok, Body: body}

	if err != nil {
		m.Message = err.Error()
		m.Body = map[string]any{"error": map[string]any{"id": 1, "format": err.Error()}}
	}

	s.send(m)
}

const (
	maxDAPHeaderLine = 8192
	maxDAPHeaders    = 64
	maxDAPBody       = 64 << 20
)

func readBoundedHeaderLine(br *bufio.Reader) (string, error) {
	var buf []byte

	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > maxDAPHeaderLine {
			return "", errors.New("DAP header line too long")
		}

		buf = append(buf, frag...)

		if !errors.Is(err, bufio.ErrBufferFull) {
			if err != nil {
				return "", err
			}

			return strings.TrimRight(string(buf), "\r\n"), nil
		}
	}
}

func readMessage(br *bufio.Reader) ([]byte, error) {
	n := -1
	seenLength := false

	for count := 0; ; count++ {
		if count >= maxDAPHeaders {
			return nil, errors.New("too many DAP headers")
		}

		line, err := readBoundedHeaderLine(br)
		if err != nil {
			return nil, err
		}

		if line == "" {
			break
		}

		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, "Content-Length") {
			if seenLength {
				return nil, errors.New("duplicate Content-Length")
			}

			seenLength = true

			n, err = strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, err
			}

			if n < 0 {
				return nil, errors.New("bad Content-Length")
			}
		}
	}

	if n <= 0 || n > maxDAPBody {
		return nil, errors.New("bad Content-Length")
	}

	buf, err := io.ReadAll(io.LimitReader(br, int64(n)))
	if err != nil {
		return nil, err
	}

	if len(buf) != n {
		return nil, io.ErrUnexpectedEOF
	}

	return buf, nil
}

// Run handles requests until the client disconnects or in ends. It detaches
// from the server on the way out.
func (s *Server) Run(in io.Reader) error {
	br := bufio.NewReader(in)

	defer func() {
		s.mu.Lock()
		d := s.dbg
		s.dbg = nil
		s.mu.Unlock()

		if d != nil {
			d.Detach()
		}

		s.wg.Wait()
		s.trace.Close()
	}()

	for {
		data, err := readMessage(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return err
		}

		s.trace.line("<-", string(data))

		var r request
		if err := json.Unmarshal(data, &r); err != nil {
			continue
		}

		if v := cflog.Guard(nil, "debug adapter panic", func() { s.handle(&r) }, cflog.String("command", r.Command)); v != nil {
			s.reply(&r, nil, fmt.Errorf("internal error: %v", v))
		}

		s.mu.Lock()
		done := s.exiting
		s.mu.Unlock()

		if done {
			return nil
		}
	}
}

// ---- requests ---------------------------------------------------------------

type attachArgs struct {
	Host         string `json:"host"`
	Address      string `json:"address"`
	PathMappings []struct {
		RemoteRoot string `json:"remoteRoot"`
		LocalRoot  string `json:"localRoot"`
	} `json:"pathMappings"`
	// PathTransforms and HostName are Lucee's spellings of PathMappings and
	// Host, accepted so one launch configuration serves either engine.
	PathTransforms []struct {
		IDEPrefix    string `json:"idePrefix"`
		ServerPrefix string `json:"serverPrefix"`
	} `json:"pathTransforms"`
	HostName    string   `json:"hostName"`
	SourceRoots []string `json:"sourceRoots"`
	Port        int      `json:"port"`
	SuspendAll  bool     `json:"suspendAll"`
	JavaFrames  bool     `json:"javaFrames"`
	AllThreads  bool     `json:"allThreads"`
	// CFMLEngine overrides the project's declared engine.
	CFMLEngine string `json:"cfmlEngine"`
}

func (s *Server) handle(r *request) {
	switch r.Command {
	case "initialize":
		s.reply(r, map[string]any{
			"supportsConfigurationDoneRequest":  true,
			"supportsConditionalBreakpoints":    true,
			"supportsHitConditionalBreakpoints": true,
			"supportsFunctionBreakpoints":       true,
			"supportsLogPoints":                 true,
			"supportsSetVariable":               true,
			"supportsExceptionInfoRequest":      true,
			"supportsDataBreakpoints":           true,
			"supportsEvaluateForHovers":         true,
			"supportsExceptionFilterOptions":    true,
			"supportsTerminateRequest":          false,
			"exceptionBreakpointFilters": []map[string]any{
				{"filter": "custom", "label": "ColdFusion custom exceptions (cfthrow)", "default": false},
				{"filter": "throwable", "label": "Every Java Throwable (noisy)", "default": false},
				{
					"filter": "class", "label": "Exception class", "default": false,
					"supportsCondition": true, "conditionDescription": "Java class, e.g. java.lang.NullPointerException",
				},
			},
		}, nil)
	case "attach":
		err := s.doAttach(r)
		s.reply(r, nil, err)

		if err == nil {
			s.event("initialized", nil)
		}
	case "launch":
		s.reply(r, nil, errors.New("clif debug attaches to a running server; use an attach configuration"))
	case "configurationDone", "terminate":
		s.reply(r, nil, nil)
	case "disconnect":
		s.reply(r, nil, nil)
		s.mu.Lock()
		s.exiting = true
		s.mu.Unlock()
	default:
		s.dispatch(r)
	}
}

func (s *Server) session() debugger {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.dbg
}

func (s *Server) doAttach(r *request) error {
	if s.session() != nil {
		return errors.New("already attached")
	}

	var a attachArgs
	if len(r.Arguments) > 0 {
		if err := json.Unmarshal(r.Arguments, &a); err != nil {
			return err
		}
	}

	host := cmpOr(a.Host, a.HostName, a.Address, "localhost")
	port := a.Port

	if port == 0 {
		port = 5005
	}

	opts := &cfdebug.Options{
		OnEvent:     s.onEvent,
		SourceRoots: a.SourceRoots,
		SuspendAll:  a.SuspendAll,
		JavaFrames:  a.JavaFrames,
		Engine:      s.engine,
	}

	if a.CFMLEngine != "" {
		opts.Engine = cfdebug.DeclaredEngine(a.CFMLEngine)
	}

	for _, m := range a.PathMappings {
		opts.PathMaps = append(opts.PathMaps, cfdebug.PathMap{Remote: m.RemoteRoot, Local: m.LocalRoot})
	}

	for _, m := range a.PathTransforms {
		opts.PathMaps = append(opts.PathMaps, cfdebug.PathMap{Remote: m.ServerPrefix, Local: m.IDEPrefix})
	}

	opts.PathMaps = append(opts.PathMaps, DefaultPathMaps...)

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	if s.jdwp != "" {
		addr = s.jdwp
	}

	d, err := s.attach(context.Background(), addr, opts)
	if err != nil {
		return fmt.Errorf("cannot attach to %s: %w", addr, err)
	}

	s.mu.Lock()
	s.dbg, s.maps, s.roots, s.allThreads, s.suspendAll, s.javaFrames = d, opts.PathMaps, a.SourceRoots, a.AllThreads, a.SuspendAll, a.JavaFrames
	s.mu.Unlock()

	s.wg.Go(func() {
		<-d.Done()
		s.mu.Lock()
		gone := s.dbg != nil
		s.mu.Unlock()

		if gone {
			s.event("terminated", nil)
		}
	})

	return nil
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}

	return ""
}

var errDetached = errors.New("not attached to a ColdFusion server; send an attach request first")

func (s *Server) dispatch(r *request) {
	d := s.session()
	if d == nil {
		s.reply(r, nil, errDetached)

		return
	}

	var body any

	var err error

	switch r.Command {
	case "setBreakpoints":
		body, err = s.setBreakpoints(d, r)
	case "setFunctionBreakpoints":
		body, err = s.setFunctionBreakpoints(d, r)
	case "setExceptionBreakpoints":
		err = s.setExceptionBreakpoints(d, r)
	case "threads":
		body, err = s.threads(d)
	case "stackTrace":
		body, err = s.stackTrace(d, r)
	case "scopes":
		body, err = s.scopes(r)
	case "variables":
		body, err = s.variables(d, r)
	case "evaluate":
		body, err = s.evaluate(d, r)
	case "setVariable":
		body, err = s.setVariable(d, r)
	case "exceptionInfo":
		body, err = s.exceptionInfo(d, r)
	case "dataBreakpointInfo":
		body, err = s.dataBreakpointInfo(r)
	case "setDataBreakpoints":
		body, err = s.setDataBreakpoints(d, r)
	case "continue", "next", "stepIn", "stepOut":
		body, err = s.resume(d, r)
	case "pause":
		err = s.pause(d, r)
	case "source":
		err = errors.New("source is read from disk by the editor; add a pathMappings entry for the server's paths")
	default:
		err = fmt.Errorf("unsupported request %q", r.Command)
	}

	s.reply(r, body, err)
}

func decode(r *request, v any) error {
	if len(r.Arguments) == 0 {
		return nil
	}

	return json.Unmarshal(r.Arguments, v)
}

// toRemote turns an editor path into one that SourceMatches the server's:
// through a path mapping, else relative to a source root.
func (s *Server) toRemote(p string) string {
	s.mu.Lock()
	maps, roots := s.maps, s.roots
	s.mu.Unlock()

	slash := path.Clean(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
	pSegs := splitCleanSegs(slash)

	for _, m := range cfdebug.SpecificFirst(maps, func(m cfdebug.PathMap) string { return m.Local }) {
		localClean := path.Clean(strings.ReplaceAll(strings.TrimSpace(m.Local), "\\", "/"))
		if localClean == "." || localClean == "" {
			continue
		}

		if strings.HasPrefix(slash, "/") != strings.HasPrefix(localClean, "/") {
			continue
		}

		lSegs := splitCleanSegs(localClean)

		if matchSegPrefixFold(pSegs, lSegs) {
			remote := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(m.Remote), "\\", "/"), "/")
			rest := strings.Join(pSegs[len(lSegs):], "/")

			if rest == "" {
				if remote == "" {
					return "/"
				}

				return remote
			}

			return remote + "/" + rest
		}
	}

	for _, root := range roots {
		rtClean := path.Clean(strings.ReplaceAll(strings.TrimSpace(root), "\\", "/"))
		if rtClean == "." || rtClean == "" {
			continue
		}

		if strings.HasPrefix(slash, "/") != strings.HasPrefix(rtClean, "/") {
			continue
		}

		rSegs := splitCleanSegs(rtClean)

		if matchSegPrefixFold(pSegs, rSegs) {
			return strings.Join(pSegs[len(rSegs):], "/")
		}
	}

	return slash
}

func splitCleanSegs(clean string) []string {
	trimmed := strings.Trim(clean, "/")
	if trimmed == "" || trimmed == "." {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func matchSegPrefixFold(segs, prefix []string) bool {
	if len(prefix) > len(segs) {
		return false
	}

	for i := range prefix {
		if !strings.EqualFold(segs[i], prefix[i]) {
			return false
		}
	}

	return true
}

func bpFileKey(file string) string {
	return strings.ToLower(path.Clean(strings.ReplaceAll(strings.TrimSpace(file), "\\", "/")))
}

type bpJSON struct {
	Line    int    `json:"line"`
	Message string `json:"message,omitempty"`
	ID      int    `json:"id,omitempty"`
	Verify  bool   `json:"verified"`
}

func (s *Server) setBreakpoints(d debugger, r *request) (any, error) {
	var a struct {
		Source      struct{ Path, Name string }
		Breakpoints []struct {
			Condition    string `json:"condition"`
			HitCondition string `json:"hitCondition"`
			LogMessage   string `json:"logMessage"`
			Line         int    `json:"line"`
		} `json:"breakpoints"`
		Lines []int `json:"lines"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	file := cmpOr(a.Source.Path, a.Source.Name)
	if file == "" {
		return nil, errors.New("setBreakpoints needs source.path")
	}

	key := bpFileKey(file)

	s.mu.Lock()
	old := s.bpFiles[key]
	delete(s.bpFiles, key)
	s.mu.Unlock()

	var wants []want
	for _, b := range a.Breakpoints {
		wants = append(wants, want{line: b.Line, opts: cfdebug.BreakpointOptions{Condition: b.Condition, HitCondition: b.HitCondition, LogMessage: b.LogMessage}})
	}

	if len(a.Breakpoints) == 0 {
		for _, l := range a.Lines {
			wants = append(wants, want{line: l})
		}
	}

	// The request names every breakpoint of the file, so adding one sends the
	// others again. Those stay as they are: set afresh they would lose the hits
	// they have counted.
	kept, gone := keepBreakpoints(old, wants)
	for _, b := range gone {
		d.DeleteBreakpoint(b.id)
	}

	infos := map[int]cfdebug.BreakpointInfo{}

	if len(kept) > 0 {
		bps := d.Breakpoints()
		for i := range bps {
			infos[bps[i].ID] = bps[i]
		}
	}

	remote := s.toRemote(file)
	out := make([]bpJSON, 0, len(wants))

	var set []setBP

	for i, w := range wants {
		if bi, ok := infos[kept[i]]; ok {
			set = append(set, setBP{want: w, id: bi.ID})
			out = append(out, bpJSON{ID: bi.ID, Line: bi.ActualLine, Verify: len(bi.Sources) > 0, Message: pendingNote(&bi)})

			continue
		}

		bi, err := d.SetBreakpointWith(remote, w.line, w.opts)
		if err != nil {
			out = append(out, bpJSON{Line: w.line, Message: err.Error()})

			continue
		}

		set = append(set, setBP{want: w, id: bi.ID})
		out = append(out, bpJSON{ID: bi.ID, Line: bi.ActualLine, Verify: len(bi.Sources) > 0, Message: pendingNote(&bi)})
	}

	s.mu.Lock()
	s.bpFiles[key] = set
	s.mu.Unlock()

	return map[string]any{"breakpoints": out}, nil
}

// setFunctionBreakpoints replaces every function breakpoint, as the request
// demands, each by name: getName, User.getName or models/User.cfc:getName.
func (s *Server) setFunctionBreakpoints(d debugger, r *request) (any, error) {
	var a struct {
		Breakpoints []struct {
			Name         string `json:"name"`
			Condition    string `json:"condition"`
			HitCondition string `json:"hitCondition"`
		} `json:"breakpoints"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	s.mu.Lock()
	old := s.fnBPs
	s.fnBPs = nil
	s.mu.Unlock()

	for _, id := range old {
		d.DeleteBreakpoint(id)
	}

	out := make([]bpJSON, 0, len(a.Breakpoints))

	var ids []int

	for _, b := range a.Breakpoints {
		bi, err := d.SetFunctionBreakpoint(b.Name, cfdebug.BreakpointOptions{Condition: b.Condition, HitCondition: b.HitCondition})
		if err != nil {
			out = append(out, bpJSON{Message: err.Error()})

			continue
		}

		ids = append(ids, bi.ID)
		out = append(out, bpJSON{ID: bi.ID, Line: bi.ActualLine, Verify: len(bi.Sources) > 0, Message: pendingNote(&bi)})
	}

	s.mu.Lock()
	s.fnBPs = ids
	s.mu.Unlock()

	return map[string]any{"breakpoints": out}, nil
}

func pendingNote(bi *cfdebug.BreakpointInfo) string {
	if len(bi.Sources) == 0 {
		return "pending: the template has not been compiled by the server yet"
	}

	return ""
}

type want struct {
	opts cfdebug.BreakpointOptions
	line int
}

// setBP is a breakpoint as the editor asked for it, and its id.
type setBP struct {
	want
	id int
}

// keepBreakpoints matches the breakpoints a file has with those wanted now:
// kept maps a wanted one's index to the id of the same breakpoint already set,
// and gone lists the ones no longer wanted.
func keepBreakpoints(old []setBP, wants []want) (kept map[int]int, gone []setBP) {
	kept = map[int]int{}

	for _, b := range old {
		same := -1

		for i, w := range wants {
			if _, taken := kept[i]; !taken && w == b.want {
				same = i

				break
			}
		}

		if same < 0 {
			gone = append(gone, b)
		} else {
			kept[same] = b.id
		}
	}

	return kept, gone
}
