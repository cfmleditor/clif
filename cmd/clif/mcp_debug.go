//go:build !wasip1

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
	"github.com/cfmleditor/clif/internal/cfdebug/dapsession"
	"github.com/cfmleditor/clif/internal/confine"
)

// mcpDebug is the MCP debug tool's state: one debugger session, held between
// calls, over either engine's backend (cfdebug.Debugger). It is offered only
// with --allow-debug.
type mcpDebug struct {
	s       cfdebug.Debugger
	stopSig chan struct{}
	root    string
	notes   []string
	missed  int // the notes dropped since they were last read
	mu      sync.Mutex
	thread  cfdebug.ThreadID
	frame   int
}

type debugArgs struct {
	Frame        *int   `json:"frame"`
	Engine       string `json:"engine"`
	Action       string `json:"action"`
	Host         string `json:"host"`
	Secret       string `json:"secret"`
	File         string `json:"file"`
	Condition    string `json:"condition"`
	Function     string `json:"function"`
	HitCondition string `json:"hit_condition"`
	LogMessage   string `json:"log_message"`
	Expr         string `json:"expr"`
	Value        string `json:"value"`
	Class        string `json:"class"`
	PathMaps     []struct {
		Remote string `json:"remote"`
		Local  string `json:"local"`
	} `json:"path_maps"`
	SourceRoots    []string `json:"source_roots"`
	Port           int      `json:"port"`
	Line           int      `json:"line"`
	ID             int      `json:"id"`
	Thread         uint64   `json:"thread"`
	Depth          int      `json:"depth"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

// newMCPDebug returns the hook that runs the debug tool and a cleanup function
// that detaches any active debug session when the MCP server exits.
func newMCPDebug(root string) (func(json.RawMessage) (any, error), func()) {
	d := &mcpDebug{root: root, stopSig: make(chan struct{}, 1)}

	return d.call, d.close
}

func (d *mcpDebug) close() {
	d.mu.Lock()
	s := d.s
	d.s = nil
	d.mu.Unlock()

	if s != nil {
		s.Detach()
	}
}

func (d *mcpDebug) call(raw json.RawMessage) (any, error) {
	var a debugArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("bad arguments for debug: %w", err)
	}

	if a.Action == "attach" {
		return d.attach(&a)
	}

	d.mu.Lock()
	s := d.s
	d.mu.Unlock()

	if s == nil {
		return nil, errors.New("not attached: call debug with action attach first")
	}

	select {
	case <-s.Done():
		d.mu.Lock()
		if d.s == s {
			d.s = nil
		}
		d.mu.Unlock()

		return nil, errors.New("the debug session has ended; attach again")
	default:
	}

	return d.act(s, &a)
}

// maxNotes is how many events are kept for the next status or wait.
const maxNotes = 100

func (d *mcpDebug) onEvent(e cfdebug.Event) {
	switch e.Kind {
	case cfdebug.EventStopped:
		d.mu.Lock()
		d.thread, d.frame = e.Stop.Thread, e.Stop.Frame
		d.mu.Unlock()

		select {
		case d.stopSig <- struct{}{}:
		default:
		}
	case cfdebug.EventBreakpointResolved, cfdebug.EventExited, cfdebug.EventMessage:
		d.mu.Lock()
		// The latest are kept: the last lines a logpoint wrote, or the server
		// going away, say more than the first.
		if len(d.notes) >= maxNotes {
			d.notes = append(d.notes[:0], d.notes[1:]...)
			d.missed++
		}

		d.notes = append(d.notes, e.Message)
		d.mu.Unlock()
	}
}

func (d *mcpDebug) attach(a *debugArgs) (any, error) {
	d.mu.Lock()
	if d.s != nil {
		select {
		case <-d.s.Done():
			d.s = nil
		default:
			d.mu.Unlock()

			return nil, errors.New("already attached: detach first")
		}
	}
	d.mu.Unlock()

	engine := cfdebug.DeclaredEngine(a.Engine)
	if a.Engine != "" && engine == cfdebug.EngineUnknown {
		return nil, fmt.Errorf("unknown engine %q (want adobe or lucee)", a.Engine)
	}

	if engine == cfdebug.EngineUnknown {
		engine = cfdebug.DeclaredEngine(projectEngineAt(d.root))
	}

	if a.Port < 0 || a.Port > 65535 {
		return nil, fmt.Errorf("port %d is out of range (1..65535)", a.Port)
	}

	var maps []cfdebug.PathMap
	for _, m := range a.PathMaps {
		maps = append(maps, cfdebug.PathMap{Remote: m.Remote, Local: m.Local})
	}

	maps = append(maps, projectPathMaps(d.root)...)

	host := normalizeHost(a.Host)
	if host == "" {
		host = "localhost"
	}

	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("refusing to attach to non-loopback host %q over MCP: use an SSH tunnel to localhost", host)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var (
		s    cfdebug.Debugger
		addr string
		err  error
	)

	if engine == cfdebug.EngineLucee {
		port := a.Port
		if port == 0 {
			port = 10000
		}

		addr = net.JoinHostPort(host, strconv.Itoa(port))

		secret := a.Secret
		if secret == "" {
			secret = os.Getenv("LUCEE_DAP_SECRET")
		}

		s, err = dapsession.Attach(ctx, &dapsession.Options{
			Addr: addr, Secret: secret, PathMaps: maps, SourceRoots: a.SourceRoots,
			OnEvent: d.onEvent, Engine: cfdebug.EngineLucee,
		})
	} else {
		port := a.Port
		if port == 0 {
			port = 5005
		}

		addr = net.JoinHostPort(host, strconv.Itoa(port))
		s, err = cfdebug.Attach(ctx, addr, &cfdebug.Options{
			OnEvent: d.onEvent, PathMaps: maps, SourceRoots: a.SourceRoots, Engine: engine,
		})
	}

	if err != nil {
		hint := debugAttachHint
		if engine == cfdebug.EngineLucee {
			hint = debugLuceeHint
		}

		return nil, fmt.Errorf("cannot attach to %s: %w\n%s", addr, err, hint)
	}

	d.mu.Lock()
	if d.s != nil {
		d.mu.Unlock()
		s.Detach()

		return nil, errors.New("already attached: detach first")
	}

	d.s, d.thread, d.frame, d.notes, d.missed = s, 0, 0, nil, 0
	d.mu.Unlock()

	return map[string]any{"attached": true, "server": s.VM(), "address": addr, "engine": engineName(engine)}, nil
}

func normalizeHost(host string) string {
	h := strings.TrimSpace(host)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}

	return strings.TrimSpace(h)
}

// isLoopbackHost reports whether host names the local machine (localhost or a
// loopback IP literal). MCP debug attach restricts targets to loopback so an
// untrusted prompt cannot pivot the debugger to remote hosts on the network.
func isLoopbackHost(host string) bool {
	h := normalizeHost(host)
	if strings.EqualFold(h, "localhost") {
		return true
	}

	ip := net.ParseIP(h)

	return ip != nil && ip.IsLoopback()
}

func engineName(e cfdebug.Engine) string {
	if e == cfdebug.EngineLucee {
		return "lucee"
	}

	return "adobe"
}

func (d *mcpDebug) act(s cfdebug.Debugger, a *debugArgs) (any, error) {
	switch a.Action {
	case "detach":
		s.Detach()
		d.mu.Lock()
		d.s = nil
		d.mu.Unlock()

		return map[string]any{"detached": true, "note": "every breakpoint is cleared and every thread resumed"}, nil
	case "status":
		return d.status(s), nil
	case "wait":
		return d.wait(s, a.TimeoutSeconds), nil
	case "break":
		return d.setBreak(s, a)
	case "clear":
		return map[string]any{"removed": s.DeleteBreakpoint(a.ID)}, nil
	case "breakpoints":
		return map[string]any{"breakpoints": breakpointList(s.Breakpoints())}, nil
	case "threads":
		return d.threads(s)
	case "catch":
		return catchAction(s, a.Class)
	case "watch", "unwatch":
		return d.watch(s, a)
	case "next", "step", "out", "continue", "pause":
		return d.run(s, a)
	case "stack", "source", "scopes", "variables", "eval", "set":
		return d.inspect(s, a)
	}

	return nil, fmt.Errorf("unknown debug action %q", a.Action)
}

// watch sets, lists or (unwatch) removes data breakpoints.
func (d *mcpDebug) watch(s cfdebug.Debugger, a *debugArgs) (any, error) {
	w, ok := s.(cfdebug.Watcher)
	if !ok {
		return nil, errors.New("data breakpoints are not supported by this engine's debugger")
	}

	if a.Action == "unwatch" {
		return map[string]any{"removed": w.DeleteWatch(a.ID)}, nil
	}

	if strings.TrimSpace(a.Expr) == "" {
		list := []map[string]any{}

		for _, x := range w.Watches() {
			list = append(list, map[string]any{"id": x.ID, "expr": x.Expr, "value": x.Value, "changes": x.Changes})
		}

		return map[string]any{"watches": list}, nil
	}

	t, frame := d.cur(a)

	info, err := w.SetWatch(t, frame, a.Expr, cfdebug.BreakpointOptions{Condition: a.Condition, HitCondition: a.HitCondition})
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"id": info.ID, "expr": info.Expr, "value": info.Value,
		"note": "stops the request that changes it, with reason \"data breakpoint\"; the watch lasts as long as that variable's struct does",
	}, nil
}

func catchAction(s cfdebug.Debugger, class string) (any, error) {
	if class == "" {
		return nil, errors.New("catch needs a class, or \"off\"")
	}

	if class == "off" {
		return map[string]any{"cleared": s.ClearCatches()}, nil
	}

	if err := s.CatchException(class); err != nil {
		return nil, err
	}

	return map[string]any{"catching": class}, nil
}

func (d *mcpDebug) drainNotes() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	n := d.notes
	if d.missed > 0 {
		n = append([]string{fmt.Sprintf("(%d earlier events dropped)", d.missed)}, n...)
	}

	d.notes, d.missed = nil, 0

	return n
}

func (d *mcpDebug) status(s cfdebug.Debugger) map[string]any {
	stops := s.Stopped()
	out := make([]map[string]any, 0, len(stops))

	for i := range stops {
		out = append(out, d.stopInfo(s, &stops[i]))
	}

	res := map[string]any{"stopped": out, "breakpoints": breakpointList(s.Breakpoints())}
	if n := d.drainNotes(); len(n) > 0 {
		res["notes"] = n
	}

	return res
}

// wait blocks until some request is stopped, or the timeout.
func (d *mcpDebug) wait(s cfdebug.Debugger, secs int) map[string]any {
	if secs <= 0 {
		secs = 30
	}

	secs = min(secs, 120)
	timer := time.NewTimer(time.Duration(secs) * time.Second)

	defer timer.Stop()

	for len(s.Stopped()) == 0 {
		select {
		case <-d.stopSig:
		case <-s.Done():
			res := d.status(s)
			res["session_ended"] = true

			return res
		case <-timer.C:
			res := d.status(s)
			res["timed_out"] = true

			return res
		}
	}

	return d.status(s)
}

func (d *mcpDebug) stopInfo(s cfdebug.Debugger, st *cfdebug.Stop) map[string]any {
	info := map[string]any{
		"thread": st.Thread, "thread_name": st.ThreadName, "reason": st.Reason,
		"location": d.where(s, &st.Location),
	}

	if st.Frame != 0 {
		if fs, err := s.Frames(st.Thread); err == nil && st.Frame < len(fs) {
			info["location"] = d.where(s, &fs[st.Frame].Location)
			info["frame"] = st.Frame
		}
	}

	if st.Breakpoint != 0 {
		info["breakpoint"] = st.Breakpoint
	}

	if st.Exception != "" {
		info["exception"] = st.Exception
	}

	if st.Detail != "" {
		info["detail"] = st.Detail
	}

	if st.ConditionError != "" {
		info["condition_error"] = st.ConditionError
	}

	return info
}

func (d *mcpDebug) where(s cfdebug.Debugger, l *cfdebug.Location) map[string]any {
	loc := map[string]any{"source": l.Source, "line": l.Line}
	if l.Method != "" {
		loc["method"] = l.Method
	}

	if local := d.localInRoot(s, l.Source); local != "" {
		loc["local_path"] = local
	}

	return loc
}

// localInRoot finds a template's source on this machine, only when it lies in
// the workspace root: the server names the paths, and nothing it names may make
// a tool read a file outside the workspace.
func (d *mcpDebug) localInRoot(s cfdebug.Debugger, src string) string {
	local := s.LocalPath(src)
	if local == "" {
		return ""
	}

	resolved, err := confine.Resolve(local)
	if err != nil || !confine.Within(resolved, confine.Roots(d.root)) {
		return ""
	}

	return local
}

func breakpointList(bps []cfdebug.BreakpointInfo) []map[string]any {
	out := make([]map[string]any, 0, len(bps))

	for i := range bps {
		b := &bps[i]
		m := map[string]any{"id": b.ID, "file": b.File, "line": b.Line, "resolved": len(b.Sources) > 0}

		if b.ActualLine != b.Line {
			m["actual_line"] = b.ActualLine
		}

		if b.Condition != "" {
			m["condition"] = b.Condition
		}

		if b.Function != "" {
			m["function"] = b.Function
		}

		if b.HitCondition != "" {
			m["hit_condition"] = b.HitCondition
		}

		if b.LogMessage != "" {
			m["log_message"] = b.LogMessage
		}

		if b.Hits > 0 {
			m["hits"] = b.Hits
		}

		out = append(out, m)
	}

	return out
}

func (d *mcpDebug) setBreak(s cfdebug.Debugger, a *debugArgs) (any, error) {
	opts := cfdebug.BreakpointOptions{Condition: a.Condition, HitCondition: a.HitCondition, LogMessage: a.LogMessage}

	var (
		bi  cfdebug.BreakpointInfo
		err error
	)

	switch {
	case strings.TrimSpace(a.Function) != "":
		bi, err = s.SetFunctionBreakpoint(a.Function, opts)
	case strings.TrimSpace(a.File) == "" || a.Line < 1:
		return nil, errors.New("break needs file and line, or function")
	default:
		bi, err = s.SetBreakpointWith(a.File, a.Line, opts)
	}

	if err != nil {
		return nil, err
	}

	res := breakpointList([]cfdebug.BreakpointInfo{bi})[0]
	if len(bi.Sources) == 0 {
		res["note"] = "pending: set once the server compiles that template or component (the first request for it)"
	}

	return res, nil
}

func (d *mcpDebug) threads(s cfdebug.Debugger) (any, error) {
	ts, err := s.Threads()
	if err != nil {
		return nil, err
	}

	out := []map[string]any{}

	for _, t := range ts {
		switch {
		case t.Stopped:
			out = append(out, map[string]any{"id": t.ID, "name": t.Name, "state": "stopped"})
		case t.Running:
			out = append(out, map[string]any{"id": t.ID, "name": t.Name, "state": "running"})
		}
	}

	return map[string]any{"threads": out}, nil
}

// followStop moves to the latest stop when the thread last reported has gone on
// while others wait.
func (d *mcpDebug) followStop() {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.s == nil {
		return
	}

	stops := d.s.Stopped()
	if len(stops) == 0 || slices.ContainsFunc(stops, func(st cfdebug.Stop) bool { return st.Thread == d.thread }) {
		return
	}

	last := &stops[len(stops)-1]
	d.thread, d.frame = last.Thread, last.Frame
}

// cur is the thread and frame an action means: those it names, else the stop
// last reported.
func (d *mcpDebug) cur(a *debugArgs) (cfdebug.ThreadID, int) {
	if a.Action != "pause" {
		d.followStop()
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	t, f := d.thread, d.frame
	if a.Thread != 0 {
		t = cfdebug.ThreadID(a.Thread)
		f = 0
	}

	if a.Frame != nil {
		f = *a.Frame
	}

	return t, f
}

func (d *mcpDebug) run(s cfdebug.Debugger, a *debugArgs) (any, error) {
	t, _ := d.cur(a)

	switch a.Action {
	case "pause":
		if err := s.Pause(t); err != nil {
			return nil, err
		}

		return d.afterResume(s, t, 10*time.Second), nil
	case "continue":
		if a.Thread == 0 {
			return map[string]any{"continued": s.ContinueAll()}, nil
		}

		if err := s.Continue(t); err != nil {
			return nil, err
		}

		return map[string]any{"continued": 1}, nil
	}

	kind := map[string]cfdebug.StepKind{"next": cfdebug.StepOver, "step": cfdebug.StepInto, "out": cfdebug.StepOut}[a.Action]
	if err := s.Step(t, kind); err != nil {
		return nil, err
	}

	return d.afterResume(s, t, 10*time.Second), nil
}

// afterResume waits briefly for the thread to stop again, so a step answers
// with where it landed; a thread that does not is running.
func (d *mcpDebug) afterResume(s cfdebug.Debugger, t cfdebug.ThreadID, within time.Duration) map[string]any {
	deadline := time.After(within)

	for {
		stops := s.Stopped()
		for i := range stops {
			if stops[i].Thread == t {
				return map[string]any{"stopped": d.stopInfo(s, &stops[i])}
			}
		}

		select {
		case <-d.stopSig:
		case <-s.Done():
			return map[string]any{"session_ended": true}
		case <-deadline:
			return map[string]any{"running": true, "note": "still running: debug wait stops when it reaches a breakpoint"}
		}
	}
}

func (d *mcpDebug) inspect(s cfdebug.Debugger, a *debugArgs) (any, error) {
	t, frame := d.cur(a)

	switch a.Action {
	case "stack":
		return d.stack(s, t, frame)
	case "source":
		return d.source(s, t, frame, a.Depth)
	case "scopes":
		return scopes(s, t, frame), nil
	case "variables", "eval":
		if strings.TrimSpace(a.Expr) == "" {
			if a.Action == "eval" {
				return nil, errors.New("eval needs expr")
			}

			return scopes(s, t, frame), nil
		}

		return value(s, t, frame, a.Expr, a.Depth)
	case "set":
		if strings.TrimSpace(a.Expr) == "" {
			return nil, errors.New("set needs expr and value")
		}

		if err := s.SetValue(t, frame, strings.TrimSpace(a.Expr), a.Value); err != nil {
			return nil, err
		}

		return value(s, t, frame, a.Expr, 0)
	}

	return nil, fmt.Errorf("unknown debug action %q", a.Action)
}

func (d *mcpDebug) stack(s cfdebug.Debugger, t cfdebug.ThreadID, current int) (any, error) {
	fs, err := s.Frames(t)
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(fs))

	for i := range fs {
		// The runtime's own Java frames are noise for a CFML developer.
		if !fs[i].Location.CFML {
			continue
		}

		m := d.where(s, &fs[i].Location)
		m["frame"] = fs[i].Index

		if fs[i].Index == current {
			m["current"] = true
		}

		out = append(out, m)
	}

	return map[string]any{"frames": out}, nil
}

func (d *mcpDebug) source(s cfdebug.Debugger, t cfdebug.ThreadID, frame, radius int) (any, error) {
	fs, err := s.Frames(t)
	if err != nil {
		return nil, err
	}

	if frame < 0 || frame >= len(fs) {
		return nil, fmt.Errorf("no frame %d", frame)
	}

	loc := fs[frame].Location

	local := d.localInRoot(s, loc.Source)
	if local == "" {
		return nil, fmt.Errorf("the source of %s is not in the workspace: give attach a path_maps entry or source_roots", loc.Source)
	}

	lines, err := s.SourceLines(local)
	if err != nil {
		return nil, err
	}

	if radius <= 0 {
		radius = 5
	}

	var b strings.Builder

	for n := max(1, loc.Line-radius); n <= min(len(lines), loc.Line+radius); n++ {
		mark := "  "
		if n == loc.Line {
			mark = "=>"
		}

		fmt.Fprintf(&b, "%s %4d  %s\n", mark, n, lines[n-1])
	}

	return map[string]any{"file": local, "line": loc.Line, "source": b.String()}, nil
}

func scopes(s cfdebug.Debugger, t cfdebug.ThreadID, frame int) map[string]any {
	out := []map[string]any{}

	for _, name := range cfdebug.Scopes {
		if v, err := s.Scope(t, frame, name); err == nil {
			out = append(out, map[string]any{"scope": name, "value": v.Value})
		}
	}

	return map[string]any{"scopes": out, "note": "read one with variables and expr, e.g. variables or url"}
}

// value reads an expression and, when it holds others, what it holds to depth
// levels (default 1).
func value(s cfdebug.Debugger, t cfdebug.ThreadID, frame int, expr string, depth int) (any, error) {
	v, err := s.Evaluate(t, frame, strings.TrimSpace(expr))
	if err != nil {
		return nil, err
	}

	res := map[string]any{"expr": strings.TrimSpace(expr), "value": v.Value, "type": v.Type}
	if v.Ref == 0 {
		return res, nil
	}

	if depth > 1 {
		text, err := s.Dump(t, &v, depth)
		if err != nil {
			return nil, err
		}

		res["dump"] = text

		return res, nil
	}

	kids, err := s.Children(t, v.Ref, 200)
	if err != nil {
		return nil, err
	}

	items := make([]map[string]any, 0, len(kids))
	for i := range kids {
		items = append(items, map[string]any{"name": kids[i].Name, "value": kids[i].Value, "type": kids[i].Type, "expandable": kids[i].Ref != 0})
	}

	res["children"] = items

	if v.Len > len(kids) {
		res["more"] = v.Len - len(kids)
	}

	return res, nil
}
