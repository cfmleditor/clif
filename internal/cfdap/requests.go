package cfdap

import (
	"errors"
	"fmt"
	"math"
	posixpath "path"
	"strconv"
	"strings"
	"unicode"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func (s *Server) setExceptionBreakpoints(d debugger, r *request) error {
	var a struct {
		Filters       []string `json:"filters"`
		FilterOptions []struct {
			FilterID  string `json:"filterId"`
			Condition string `json:"condition"`
		} `json:"filterOptions"`
	}

	if err := decode(r, &a); err != nil {
		return err
	}

	d.ClearCatches()

	var classes []string

	for _, f := range a.Filters {
		switch f {
		case "custom":
			classes = append(classes, "coldfusion.runtime.CustomException")
		case "throwable":
			classes = append(classes, "java.lang.Throwable")
		}
	}

	for _, o := range a.FilterOptions {
		switch o.FilterID {
		case "custom":
			classes = append(classes, "coldfusion.runtime.CustomException")
		case "throwable":
			classes = append(classes, "java.lang.Throwable")
		case "class":
			if c := strings.TrimSpace(o.Condition); c != "" {
				classes = append(classes, c)
			}
		}
	}

	var errs []string

	seen := map[string]bool{}

	for _, c := range classes {
		if seen[c] {
			continue
		}

		seen[c] = true

		if err := d.CatchException(c); err != nil {
			errs = append(errs, c+": "+err.Error())
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}

	return nil
}

// anyRequest is the id of the thread threads lists when no request is running.
// A JVM's own object ids are small and count up from 1, so this cannot be one.
// It is a number JavaScript holds exactly, which editors written in it need to
// send it back as it was.
const anyRequest = 1 << 52

// dataBreakpointInfo says whether a variable can be watched, and gives the id
// setDataBreakpoints takes back: its thread, frame and path. A scope's
// variable or a struct's key can; a scope as a whole cannot.
func (s *Server) dataBreakpointInfo(r *request) (any, error) {
	var a struct {
		Name string `json:"name"`
		Ref  int    `json:"variablesReference"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	no := func(why string) (any, error) {
		return map[string]any{"dataId": nil, "description": why, "accessTypes": []string{}}, nil
	}

	if a.Ref == 0 {
		return no("select a variable in the Variables view to watch it")
	}

	h, err := s.lookup(a.Ref)
	if err != nil {
		return no(err.Error())
	}

	if h.kind != hScope && h.kind != hObject {
		return no("only a struct's key or an array's element can be watched")
	}

	path := childPath(h.path, a.Name)

	return map[string]any{
		"dataId":      fmt.Sprintf("%d:%d:%s", h.thread, h.frame, path),
		"description": path,
		"accessTypes": []string{"write"},
		"canPersist":  false,
	}, nil
}

// setDataBreakpoints replaces every data breakpoint. The request is made
// while a thread is stopped, which is where a watch is read from.
func (s *Server) setDataBreakpoints(d debugger, r *request) (any, error) {
	var a struct {
		Breakpoints []struct {
			DataID       string `json:"dataId"`
			Condition    string `json:"condition"`
			HitCondition string `json:"hitCondition"`
		} `json:"breakpoints"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	// A watch already set for a dataId is kept as it is: the stop its id names
	// may be gone, and it could not be set again. Only the ones no longer asked
	// for are removed, after the new ones are in.
	s.mu.Lock()
	have := s.watchIDs
	s.mu.Unlock()

	next := map[string]int{}
	out := make([]bpJSON, 0, len(a.Breakpoints))

	for _, b := range a.Breakpoints {
		key := b.DataID + "\x00" + b.Condition + "\x00" + b.HitCondition

		if id, ok := next[key]; ok { // the same variable listed twice
			out = append(out, bpJSON{ID: id, Verify: true})

			continue
		}

		if id, ok := have[key]; ok {
			next[key] = id
			out = append(out, bpJSON{ID: id, Verify: true})

			continue
		}

		thread, frame, path, ok := splitDataID(b.DataID)
		if !ok {
			out = append(out, bpJSON{Message: "not a variable this debugger can watch"})

			continue
		}

		w, err := d.SetWatch(thread, frame, path, cfdebug.BreakpointOptions{Condition: b.Condition, HitCondition: b.HitCondition})
		if err != nil {
			out = append(out, bpJSON{Message: err.Error()})

			continue
		}

		next[key] = w.ID
		out = append(out, bpJSON{ID: w.ID, Verify: true})
	}

	kept := map[int]bool{}
	for _, id := range next {
		kept[id] = true
	}

	for _, id := range have {
		if !kept[id] {
			d.DeleteWatch(id)
		}
	}

	s.mu.Lock()
	s.watchIDs = next
	s.mu.Unlock()

	return map[string]any{"breakpoints": out}, nil
}

// splitDataID reads "<thread>:<frame>:<path>".
func splitDataID(id string) (cfdebug.ThreadID, int, string, bool) {
	t, rest, ok := strings.Cut(id, ":")
	if !ok {
		return 0, 0, "", false
	}

	f, path, ok := strings.Cut(rest, ":")
	if !ok || path == "" {
		return 0, 0, "", false
	}

	thread, err := strconv.ParseUint(t, 10, 64)
	if err != nil {
		return 0, 0, "", false
	}

	frame, err := strconv.Atoi(f)
	if err != nil {
		return 0, 0, "", false
	}

	return cfdebug.ThreadID(thread), frame, path, true
}

// exceptionInfo describes the exception the thread is stopped on.
func (s *Server) exceptionInfo(d debugger, r *request) (any, error) {
	var a struct {
		ThreadID uint64 `json:"threadId"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	det, err := d.ExceptionInfo(cfdebug.ThreadID(a.ThreadID))
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"exceptionId": det.Type, "description": det.Message, "breakMode": "always",
		"details": exceptionJSON(&det),
	}, nil
}

func exceptionJSON(d *cfdebug.ExceptionDetails) map[string]any {
	short := d.Type
	if i := strings.LastIndex(short, "."); i >= 0 {
		short = short[i+1:]
	}

	m := map[string]any{
		"message": d.Message, "typeName": short, "fullTypeName": d.Type, "stackTrace": d.Stack,
	}

	if len(d.Causes) > 0 {
		inner := make([]map[string]any, 0, len(d.Causes))
		for i := range d.Causes {
			inner = append(inner, exceptionJSON(&d.Causes[i]))
		}

		m["innerException"] = inner
	}

	return m
}

func (s *Server) threads(d debugger) (any, error) {
	all, err := d.Threads()
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	every := s.allThreads
	s.mu.Unlock()

	out := []map[string]any{}

	for _, t := range all {
		// The stopped ones, and the running ones a Pause can stop: the
		// requests being served, not the pool's idle threads.
		if every || t.Stopped || t.Running {
			out = append(out, map[string]any{"id": t.ID, "name": t.Name})
		}
	}

	// An editor pauses the threads it knows of, and asks for them only now and
	// then, not while the program runs. With none listed, VS Code's Pause has
	// nothing to send. This stand-in is a thread to pause: pause finds it is
	// no real thread and stops every running request instead.
	if len(out) == 0 {
		out = append(out, map[string]any{"id": anyRequest, "name": "ColdFusion requests (Pause stops a running one)"})
	}

	return map[string]any{"threads": out}, nil
}

func (s *Server) pause(d debugger, r *request) error {
	var a struct {
		ThreadID uint64 `json:"threadId"`
	}

	if err := decode(r, &a); err != nil {
		return err
	}

	// An editor's Pause names the thread it last knew, which for a request that
	// began after the last stop is none, or a stale one. A debugger's Pause
	// means "stop the program", so when the named thread cannot be paused every
	// running request is.
	var first error

	if a.ThreadID != 0 && a.ThreadID != anyRequest {
		if first = d.Pause(cfdebug.ThreadID(a.ThreadID)); first == nil {
			return nil
		}
	}

	all, err := d.Threads()
	if err != nil {
		return err
	}

	paused := 0

	for i := range all {
		if all[i].Running && !all[i].Stopped && d.Pause(all[i].ID) == nil {
			paused++
		}
	}

	switch {
	case paused > 0:
		return nil
	case first != nil:
		return first
	}

	return errors.New("no running request to pause")
}

func (s *Server) alloc(h *handle) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	id := s.next
	s.next++
	s.handles[id] = h

	return id
}

func (s *Server) lookup(id int) (*handle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	h := s.handles[id]
	if h == nil {
		return nil, errors.New("that reference is stale: the thread has resumed since")
	}

	return h, nil
}

// forget drops what a resumed thread's ids stood for, and returns a way to put
// it back should the thread turn out not to have resumed.
func (s *Server) forget(t cfdebug.ThreadID) (undo func()) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dropped := map[int]*handle{}

	for id, h := range s.handles {
		if h.thread == t {
			if h.kind == hFrame {
				delete(s.frameHandles, frameKey{thread: h.thread, frame: h.frame})
			}

			dropped[id] = h
			delete(s.handles, id)
		}
	}

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		for id, h := range dropped {
			s.handles[id] = h

			if h.kind == hFrame {
				s.frameHandles[frameKey{thread: h.thread, frame: h.frame}] = id
			}
		}
	}
}

// forgetAll drops every handle across all threads (used by ContinueAll).
func (s *Server) forgetAll() {
	s.mu.Lock()
	defer s.mu.Unlock()

	clear(s.handles)
	clear(s.frameHandles)
}

func (s *Server) stackTrace(d debugger, r *request) (any, error) {
	var a struct {
		ThreadID uint64 `json:"threadId"`
		Levels   int    `json:"levels"`
		Start    int    `json:"startFrame"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	// The stand-in thread has no stack: nothing it names is stopped.
	if a.ThreadID == anyRequest {
		return map[string]any{"stackFrames": []any{}, "totalFrames": 0}, nil
	}

	t := cfdebug.ThreadID(a.ThreadID)

	frames, err := d.Frames(t)
	if err != nil {
		return nil, err
	}

	// Reuse existing frame IDs while the thread stays stopped so paginated
	// stackTrace requests do not invalidate handles from earlier pages.
	s.mu.Lock()
	java := s.javaFrames
	s.mu.Unlock()

	out := []map[string]any{}
	shown := 0

	for i := range frames {
		// The runtime's own frames are noise unless asked for.
		if !java && !frames[i].Location.CFML {
			continue
		}

		shown++

		if shown <= a.Start || (a.Levels > 0 && len(out) >= a.Levels) {
			continue
		}

		loc := frames[i].Location
		f := map[string]any{
			"id":     s.frameHandle(t, frames[i].Index),
			"name":   frameName(loc),
			"line":   max(loc.Line, 1),
			"column": 1,
		}

		if loc.CFML {
			src := map[string]any{"name": remoteBase(loc.Source)}

			if local := d.LocalPath(loc.Source); local != "" {
				src["path"] = local
			} else {
				src["path"] = loc.Source
				src["presentationHint"] = "deemphasize"
			}

			f["source"] = src
		} else {
			f["presentationHint"] = "subtle"
		}

		out = append(out, f)
	}

	return map[string]any{"stackFrames": out, "totalFrames": shown}, nil
}

func (s *Server) frameHandle(t cfdebug.ThreadID, frame int) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := frameKey{thread: t, frame: frame}
	if id, ok := s.frameHandles[key]; ok {
		return id
	}

	id := s.next
	s.next++
	s.handles[id] = &handle{kind: hFrame, thread: t, frame: frame}
	s.frameHandles[key] = id

	return id
}

func frameName(l cfdebug.Location) string {
	switch {
	case l.CFML && l.Method != "" && !strings.HasPrefix(l.Method, "runPage") && l.Method != "runFunction":
		return l.Method
	case l.CFML:
		return remoteBase(l.Source)
	case l.Class != "":
		return l.Class + "." + l.Method
	}

	return "?"
}

func remoteBase(src string) string {
	return posixpath.Base(strings.ReplaceAll(src, "\\", "/"))
}

func (s *Server) scopes(r *request) (any, error) {
	var a struct {
		FrameID int `json:"frameId"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	f, err := s.lookup(a.FrameID)
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(cfdebug.Scopes))

	for _, name := range cfdebug.Scopes {
		out = append(out, map[string]any{
			"name": strings.ToLower(name), "expensive": false,
			"variablesReference": s.alloc(&handle{kind: hScope, thread: f.thread, frame: f.frame, scope: name, path: name}),
		})
	}

	return map[string]any{"scopes": out}, nil
}

func (s *Server) variables(d debugger, r *request) (any, error) {
	var a struct {
		Ref   int `json:"variablesReference"`
		Start int `json:"start"`
		Count int `json:"count"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	if a.Start < 0 {
		a.Start = 0
	}

	if a.Count < 0 {
		a.Count = 0
	}

	h, err := s.lookup(a.Ref)
	if err != nil {
		return nil, err
	}

	want := a.Count
	if want > 0 {
		if a.Start > math.MaxInt-want {
			want = math.MaxInt
		} else {
			want += a.Start
		}
	}

	var (
		kids  []cfdebug.Variable
		total int
	)

	switch h.kind {
	case hScope:
		v, err := d.Scope(h.thread, h.frame, h.scope)
		if err != nil {
			// A scope the frame does not have is empty, not an error.
			return map[string]any{"variables": []any{}}, nil //nolint:nilerr // a missing scope is empty
		}

		if v.Ref != 0 {
			kids, err = d.Children(h.thread, v.Ref, want)
			if err != nil {
				return nil, err
			}

			total = v.Len
		}
	case hObject:
		kids, err = d.Children(h.thread, h.ref, want)
		if err != nil {
			return nil, err
		}

		total = h.size
	default:
		return nil, errors.New("not a variable container")
	}

	paged := kids
	if a.Start >= len(paged) {
		paged = nil
	} else if a.Start > 0 {
		paged = paged[a.Start:]
	}

	if a.Count > 0 && len(paged) > a.Count {
		paged = paged[:a.Count]
	}

	out := make([]map[string]any, 0, len(paged))
	for i := range paged {
		out = append(out, s.variable(h, &paged[i]))
	}

	// A big container is read in part: say so, rather than look complete.
	if a.Start == 0 && a.Count == 0 && total > len(kids) {
		out = append(out, map[string]any{
			"name": "…", "value": fmt.Sprintf("%d more not shown", total-len(kids)), "variablesReference": 0,
			"presentationHint": map[string]any{"attributes": []string{"readOnly"}},
		})
	}

	return map[string]any{"variables": out}, nil
}

// childPath extends a container's path with a child's name.
func childPath(parent, name string) string {
	if isIndexName(name) {
		return parent + name
	}

	if isPlainIdent(name) {
		return parent + "." + name
	}

	return parent + "[" + cfdebug.QuoteCFML(name) + "]"
}

// isIndexName reports whether a child is an array's element, named [n].
func isIndexName(name string) bool {
	n, ok := strings.CutPrefix(name, "[")
	if !ok {
		return false
	}

	n, ok = strings.CutSuffix(n, "]")

	return ok && n != "" && strings.Trim(n, "0123456789") == ""
}

func isPlainIdent(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}

	return true
}

func (s *Server) variable(parent *handle, v *cfdebug.Variable) map[string]any {
	path := childPath(parent.path, v.Name)
	m := map[string]any{"name": v.Name, "value": v.Value, "type": v.Type, "evaluateName": path}

	if v.Ref != 0 {
		m["variablesReference"] = s.alloc(&handle{kind: hObject, thread: parent.thread, frame: parent.frame, ref: v.Ref, size: v.Len, path: path})
	} else {
		m["variablesReference"] = 0
	}

	// Only advertise indexed/named counts when the debugger can serve the full
	// container; larger containers are fetched unpaged with a truncation entry.
	if v.Len >= 0 && v.Len <= cfdebug.MaxShown && v.Ref != 0 {
		if strings.EqualFold(v.Type, "array") {
			m["indexedVariables"] = v.Len
			m["namedVariables"] = 0
		} else {
			m["indexedVariables"] = 0
			m["namedVariables"] = v.Len
		}
	}

	return m
}

// stoppedFrame finds the frame an evaluate without a frameId means: the
// innermost frame of the most recent stop.
func (s *Server) stoppedFrame(d debugger) (cfdebug.ThreadID, int, error) {
	st := d.Stopped()
	if len(st) == 0 {
		return 0, 0, errors.New("no thread is stopped")
	}

	last := st[len(st)-1]

	return last.Thread, last.Frame, nil
}

func (s *Server) evaluate(d debugger, r *request) (any, error) {
	var a struct {
		Expression string `json:"expression"`
		FrameID    int    `json:"frameId"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	var (
		t     cfdebug.ThreadID
		frame int
	)

	if a.FrameID != 0 {
		f, err := s.lookup(a.FrameID)
		if err != nil {
			return nil, err
		}

		t, frame = f.thread, f.frame
	} else {
		var err error
		if t, frame, err = s.stoppedFrame(d); err != nil {
			return nil, err
		}
	}

	expr := strings.TrimSpace(a.Expression)

	v, err := d.Evaluate(t, frame, expr)
	if err != nil {
		return nil, err
	}

	body := map[string]any{"result": v.Value, "type": v.Type, "variablesReference": 0}
	if v.Ref != 0 {
		body["variablesReference"] = s.alloc(&handle{kind: hObject, thread: t, frame: frame, ref: v.Ref, size: v.Len, path: expr})
	}

	return body, nil
}

func (s *Server) setVariable(d debugger, r *request) (any, error) {
	var a struct {
		Name  string `json:"name"`
		Value string `json:"value"`
		Ref   int    `json:"variablesReference"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	h, err := s.lookup(a.Ref)
	if err != nil {
		return nil, err
	}

	path := childPath(h.path, a.Name)

	if err := d.SetValue(h.thread, h.frame, path, a.Value); err != nil {
		return nil, err
	}

	v, err := d.Evaluate(h.thread, h.frame, path)
	if err != nil {
		return map[string]any{"value": a.Value}, nil //nolint:nilerr // the set worked; only the read-back did not
	}

	body := map[string]any{"value": v.Value, "type": v.Type, "variablesReference": 0}
	if v.Ref != 0 {
		body["variablesReference"] = s.alloc(&handle{kind: hObject, thread: h.thread, frame: h.frame, ref: v.Ref, size: v.Len, path: path})
	}

	return body, nil
}

func (s *Server) resume(d debugger, r *request) (any, error) {
	var a struct {
		ThreadID     uint64 `json:"threadId"`
		SingleThread bool   `json:"singleThread"`
	}

	if err := decode(r, &a); err != nil {
		return nil, err
	}

	t := cfdebug.ThreadID(a.ThreadID)

	// The stand-in thread stands for every request: continuing it continues
	// them all, and there is nothing of it to step.
	if a.ThreadID == anyRequest {
		if r.Command != "continue" {
			return nil, errors.New("no request is stopped to " + r.Command)
		}

		a.ThreadID = 0
	}

	if r.Command == "continue" && a.ThreadID == 0 {
		s.forgetAll()
		d.ContinueAll()

		return map[string]any{"allThreadsContinued": true}, nil
	}

	s.mu.Lock()
	suspendAll := s.suspendAll
	s.mu.Unlock()

	// What the thread's ids stood for goes before it runs: it can stop again,
	// and be asked about, before this returns. Under SuspendAll, stepping or
	// continuing resumes every stopped thread and releases all pins.
	var undo func()
	if suspendAll {
		undo = s.forgetAllUndo()
	} else {
		undo = s.forget(t)
	}

	var (
		body any
		err  error
	)

	switch r.Command {
	case "continue":
		body, err = map[string]any{"allThreadsContinued": suspendAll}, d.Continue(t)
	case "next":
		err = d.Step(t, cfdebug.StepOver)
	case "stepIn":
		err = d.Step(t, cfdebug.StepInto)
	case "stepOut":
		err = d.Step(t, cfdebug.StepOut)
	default:
		err = fmt.Errorf("unsupported request %q", r.Command)
	}

	if err != nil {
		undo()

		return nil, err
	}

	return body, nil
}

// forgetAllUndo clears all handles and returns a function that restores them
// if the resume fails.
func (s *Server) forgetAllUndo() func() {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldHandles := s.handles
	oldFrames := s.frameHandles
	s.handles = map[int]*handle{}
	s.frameHandles = map[frameKey]int{}

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		for id, h := range oldHandles {
			if _, exists := s.handles[id]; !exists {
				s.handles[id] = h
			}
		}

		for k, id := range oldFrames {
			if _, exists := s.frameHandles[k]; !exists {
				s.frameHandles[k] = id
			}
		}
	}
}

// onEvent turns a session event into a DAP event.
func (s *Server) onEvent(e cfdebug.Event) {
	switch e.Kind {
	case cfdebug.EventStopped:
		st := e.Stop
		if st.AllThreads {
			s.forgetAll()
		} else {
			s.forget(st.Thread)
		}

		body := map[string]any{
			"threadId": st.Thread, "allThreadsStopped": st.AllThreads,
			"description": "Paused in " + st.ThreadName,
		}

		switch st.Reason {
		case "breakpoint":
			body["reason"] = "breakpoint"
			body["hitBreakpointIds"] = []int{st.Breakpoint}
		case "step":
			body["reason"] = "step"
		case "pause":
			body["reason"] = "pause"
		case "data breakpoint":
			body["reason"] = "data breakpoint"
			body["hitBreakpointIds"] = []int{st.Breakpoint}
			body["text"] = st.Detail
		default:
			body["reason"] = "exception"
			body["text"] = st.Exception
		}

		if st.ConditionError != "" {
			body["text"] = "condition failed: " + st.ConditionError
		}

		s.event("stopped", body)
	case cfdebug.EventBreakpointResolved:
		if bi := e.Breakpoint; bi != nil {
			s.event("breakpoint", map[string]any{"reason": "changed", "breakpoint": bpJSON{
				ID: bi.ID, Line: bi.ActualLine, Verify: len(bi.Sources) > 0, Message: pendingNote(bi),
			}})
		}

		s.output(e.Message)
	case cfdebug.EventMessage:
		s.output(e.Message)
	case cfdebug.EventExited:
		// "terminated" itself is sent once, when the session's Done closes.
		s.output(e.Message)
	}
}

func (s *Server) output(text string) {
	if text != "" {
		s.event("output", map[string]any{"category": "console", "output": text + "\n"})
	}
}
