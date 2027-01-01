package cfdebug

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// Data breakpoints: stop when a variable's value changes.
//
// JDWP cannot watch the inside of a Map, and ColdFusion keeps every variable
// in one. So a watch is set on the container that holds the variable (the
// struct, or the scope), not on the variable: breakpoints are put on the
// entry of the container's mutating methods (put, remove, add, …), each
// limited to that one object. When one is reached the thread steps out of the
// call, back into CFML, and the watched key is read again; if it changed, the
// thread stops there, on the line that changed it. Nothing runs between
// writes to the container, and writes to any other object are never seen.
//
// A scope holds each variable in a coldfusion.runtime.Variable, and <cfset x>
// calls set() on that wrapper rather than putting into the scope, so once the
// key exists the wrapper gets the same entry breakpoints on its set methods
// (watchVariable). The container's stay, for the key being created or removed.
//
// A watch is therefore for one container instance: a `variables` watch ends
// with the request that owns it, a `session` or `application` one lasts until
// the server drops that scope.

type watch struct {
	cond *Condition
	hit  *hitCondition
	// parent is the container, kept from collection while the watch stands.
	parent jdwp.ObjectID
	seg    segment // the watched key or index in the container
	expr   string
	// last is the value as shown the last time it was read, and has says it
	// existed.
	last string
	// lastObj is the struct, array or object it held: one put in place of
	// another can look the same ("struct [3 keys]").
	lastObj jdwp.ObjectID
	hitSrc  string
	reqs    []int32
	varReqs []int32
	// varObj is the key's coldfusion.runtime.Variable, once it exists and the
	// container has one to give (a scope).
	varObj jdwp.ObjectID
	id     int
	passed int
	has    bool
}

// WatchInfo describes a data breakpoint.
type WatchInfo struct {
	Expr         string
	Value        string // the value when last read; empty while the key does not exist
	HitCondition string
	ID           int
	Changes      int // the times it stopped a request
}

// Watcher is the part of a debugger that can stop on a variable changing.
// The Adobe session has it; another engine's debugger may not.
type Watcher interface {
	SetWatch(t ThreadID, frame int, expr string, o BreakpointOptions) (WatchInfo, error)
	DeleteWatch(id int) int
	Watches() []WatchInfo
}

var _ Watcher = (*Session)(nil)

// isMutator reports whether a method of a Map, a List or a scope changes it. A
// scope writes through bind, bindInternal, createVariable, putInternal and the
// like; matching a stray read (bind on an existing name) only costs a step.
func isMutator(name string) bool {
	if mutators[name] {
		return true
	}

	for _, p := range []string{"put", "bind", "unbind", "create", "replace", "clear", "remove", "add"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}

	return false
}

// isVariableSetter reports whether a method of coldfusion.runtime.Variable
// changes the value it holds.
func isVariableSetter(name string) bool {
	return (strings.HasPrefix(name, "set") && name != "setAccessModifier" && name != "setContainer") || name == "reset"
}

// mutators are the methods of a Map or List that change it.
var mutators = map[string]bool{
	"put": true, "putAll": true, "putIfAbsent": true, "remove": true, "clear": true,
	"compute": true, "computeIfAbsent": true, "computeIfPresent": true, "merge": true,
	"replace": true, "replaceAll": true, "set": true, "add": true, "addAll": true,
	"removeAll": true, "retainAll": true, "removeIf": true, "sort": true,
	"addFirst": true, "addLast": true, "removeFirst": true, "removeLast": true,
}

const (
	modNative = 0x0100
	// maxWatches bounds the data breakpoints held at once; each pins its
	// container (a request's scope) in the server until it is removed.
	maxWatches = 16

	// maxWatchRequests bounds the entry breakpoints one watch installs.
	maxWatchRequests = 40
)

// SetWatch stops the request when a variable's value changes: a struct key,
// an array element or a scope's variable (`variables.total`, `user.roles[2]`;
// an unscoped name is in VARIABLES). t is the stopped thread (0: the latest)
// and frame the frame the path is read in; the container it names is the one
// watched. The key need not exist yet: it stops when it is created.
func (s *Session) SetWatch(t ThreadID, frame int, expr string, o BreakpointOptions) (WatchInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return WatchInfo{}, fmt.Errorf("a data breakpoint is set while a request is stopped: %w", err)
	}

	e, err := parseExpr(expr)
	if err != nil {
		return WatchInfo{}, err
	}

	if e.kind != exPath {
		return WatchInfo{}, errors.New("a data breakpoint watches a variable, such as variables.total or user.roles[2]")
	}

	if len(s.watches) >= maxWatches {
		return WatchInfo{}, fmt.Errorf("at most %d data breakpoints at once: each pins its container in the server until removed", maxWatches)
	}

	w, err := s.newWatch(st.thread, frame, e, o)
	if err != nil {
		return WatchInfo{}, err
	}

	s.bpMu.Lock()
	s.nextBP++ // one counter, so a watch's id is never a breakpoint's
	w.id = s.nextBP
	s.bpMu.Unlock()

	w.expr = expr

	if err := s.installWatch(w); err != nil {
		return WatchInfo{}, err
	}

	s.watchVariable(st.thread, w)

	s.watches = append(s.watches, w)

	return w.info(0), nil
}

// newWatch finds the container and key a path names and reads the value now.
func (s *Session) newWatch(th jdwp.ThreadID, frame int, e *expr, o BreakpointOptions) (*watch, error) {
	if len(e.parts) == 1 && IsScope(e.parts[0].seg.name) {
		return nil, errors.New("watch a variable inside the scope, such as variables.total, not the whole scope")
	}

	parent, seg, err := s.evaluator(th, frame).container(e)
	if err != nil {
		return nil, err
	}

	if parent.IsNull() || !parent.IsObject() || parent.Tag == jdwp.TagString {
		return nil, errors.New("a data breakpoint watches a key of a struct or an element of an array")
	}

	w := &watch{parent: parent.Obj, seg: seg}

	if w.cond, err = conditionFor(o.Condition); err != nil {
		return nil, err
	}

	if w.hit, err = parseHitCondition(o.HitCondition); err != nil {
		return nil, err
	}

	w.hitSrc = o.HitCondition
	w.last, w.lastObj, w.has = s.readWatched(th, w)

	return w, nil
}

func conditionFor(text string) (*Condition, error) {
	if text == "" {
		return nil, nil
	}

	return ParseCondition(text)
}

// dynamicSegment resolves a computed [index] or [key].
func (ev *evaluator) dynamicSegment(dyn *expr) (segment, error) {
	k, err := ev.eval(dyn)
	if err != nil {
		return segment{}, err
	}

	if k.kind == cfNum && k.n == math.Trunc(k.n) && math.Abs(k.n) < 1e9 {
		return segment{index: int(k.n), isIndex: true}, nil
	}

	return segment{name: ev.text(k), quoted: true}, nil
}

// readWatched reads the watched key from its container, as it would be
// shown, the object it is when that is one that can be expanded, and whether
// it exists. It reads the container itself, never a path,
// so which frame the thread stopped in does not matter.
func (s *Session) readWatched(th jdwp.ThreadID, w *watch) (string, jdwp.ObjectID, bool) {
	v, err := s.member(th, jdwp.ObjectValue(jdwp.TagObject, w.parent), w.seg)
	if err != nil {
		return "", 0, false
	}

	d := s.describe(th, "", v)

	return d.Value, jdwp.ObjectID(d.Ref), true
}

// installWatch pins the container and puts the entry breakpoints on it.
func (s *Session) installWatch(w *watch) error {
	rt, err := s.conn.ObjectType(w.parent)
	if err != nil {
		return err
	}

	ci := s.class(rt, "")
	if k := s.kindOf(ci); k != kindMap && k != kindList {
		return errors.New("a data breakpoint watches a struct or an array, not " + className(s.classSig(ci)))
	}

	s.holdWatch(w.parent)

	if s.watchEntries(w, w.parent, isMutator, false) == 0 {
		s.dropWatch(w.parent)

		return errors.New("found no method of " + className(s.classSig(ci)) + " to watch")
	}

	return nil
}

// holdWatch pins obj for a watch. JDWP's pin is not counted, so the session
// counts via pinCount across watches and per-thread pins: EnableCollection runs
// only when the last pin on obj drops.
func (s *Session) holdWatch(obj jdwp.ObjectID) {
	if s.watchPins == nil {
		s.watchPins = map[jdwp.ObjectID]int{}
	}

	if err := s.acquirePin(obj); err != nil {
		return
	}

	s.watchPins[obj]++
}

func (s *Session) dropWatch(obj jdwp.ObjectID) {
	if s.watchPins[obj] == 0 {
		return
	}

	s.watchPins[obj]--
	if s.watchPins[obj] == 0 {
		delete(s.watchPins, obj)
	}

	s.releasePin(obj)
}

func (s *Session) clearWatchVar(w *watch) {
	for _, req := range w.varReqs {
		_ = s.conn.ClearEventRequest(jdwp.EventBreakpoint, req)
		delete(s.watchReqs, req)
	}

	w.varReqs = nil

	if w.varObj != 0 {
		s.dropWatch(w.varObj)
		w.varObj = 0
	}
}

// watchEntries puts an entry breakpoint, limited to obj, on each method of
// obj's class and its superclasses that pick accepts, and returns how many.
func (s *Session) watchEntries(w *watch, obj jdwp.ObjectID, pick func(string) bool, isVar bool) int {
	rt, err := s.conn.ObjectType(obj)
	if err != nil {
		return 0
	}

	added := 0

	for _, c := range s.hierarchy(s.class(rt, "")) {
		if className(s.classSig(c)) == "java.lang.Object" {
			continue
		}

		for _, m := range s.methods(c) {
			if !pick(m.Name) || m.Mod&(jdwp.ModAbstract|modNative) != 0 || added >= maxWatchRequests {
				continue
			}

			lines := s.lines(c, m)
			if len(lines) == 0 {
				continue
			}

			loc := jdwp.Location{TypeTag: jdwp.TypeTagClass, Class: c.id, Method: m.ID, Index: lines[0].Index}

			req, err := s.conn.SetEventRequest(jdwp.EventBreakpoint, s.policy(),
				jdwp.ModLocationOnly{Loc: loc}, jdwp.ModInstanceOnly{Obj: obj})
			if err != nil {
				continue
			}

			if isVar {
				w.varReqs = append(w.varReqs, req)
			} else {
				w.reqs = append(w.reqs, req)
			}

			s.watchReqs[req] = w
			added++
		}
	}

	return added
}

// watchVariable finds the coldfusion.runtime.Variable a scope keeps the key
// in, if it has one yet, and watches its setters. If the key was removed and
// later recreated under a new Variable wrapper, the stale wrapper's requests
// and pin are cleared and the new wrapper is attached. The caller holds mu.
func (s *Session) watchVariable(th jdwp.ThreadID, w *watch) {
	if w.seg.isIndex {
		return
	}

	rt, err := s.conn.ObjectType(w.parent)
	if err != nil {
		return
	}

	if _, m := s.findMethod(s.class(rt, ""), "findVariable", "(Ljava/lang/String;)"); m == nil {
		return
	}

	key, err := s.newString(th, strings.ToUpper(w.seg.name))
	if err != nil {
		return
	}

	v, err := s.invoke(th, w.parent, "findVariable", "(Ljava/lang/String;)", key)
	if err != nil || v.IsNull() {
		s.clearWatchVar(w)

		return
	}

	if v.Obj == w.varObj {
		return
	}

	s.clearWatchVar(w)
	s.holdWatch(v.Obj)

	if s.watchEntries(w, v.Obj, isVariableSetter, true) == 0 {
		s.dropWatch(v.Obj)

		return
	}

	w.varObj = v.Obj
}

func (w *watch) info(changes int) WatchInfo {
	v := w.last
	if !w.has {
		v = ""
	}

	return WatchInfo{ID: w.id, Expr: w.expr, Value: v, HitCondition: w.hitSrc, Changes: changes}
}

// Watches lists the data breakpoints.
func (s *Session) Watches() []WatchInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]WatchInfo, 0, len(s.watches))
	for _, w := range s.watches {
		out = append(out, w.info(w.passed))
	}

	return out
}

// DeleteWatch removes a data breakpoint, or every one when id is 0, and
// reports how many went.
func (s *Session) DeleteWatch(id int) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	n, kept := 0, s.watches[:0]

	for _, w := range s.watches {
		if id != 0 && w.id != id {
			kept = append(kept, w)

			continue
		}

		for _, req := range w.reqs {
			_ = s.conn.ClearEventRequest(jdwp.EventBreakpoint, req)
			delete(s.watchReqs, req)
		}

		s.clearWatchVar(w)
		s.dropWatch(w.parent)

		n++
	}

	s.watches = kept

	return n
}

const (
	watchOutTimeout  = 2 * time.Second
	maxWatchOutSteps = 64
)

// watchMutation is a watched container's method being entered. The thread
// steps out of it, into the CFML that called it, to see what changed.
// The caller holds mu.
func (s *Session) watchMutation(es *jdwp.EventSet, th jdwp.ThreadID) {
	// Already stepping out of one (a put that calls another), or in the middle
	// of a step the user asked for: let it go.
	_, out := s.watchOut[th]
	_, stepping := s.stepReqs[th]

	if out || stepping {
		s.resume(es.SuspendPolicy, th)

		return
	}

	// Only step out if a CFML frame is actually on this thread's stack; a pure
	// Java mutation has no CFML caller to land in and would StepOut endlessly.
	frames, err := s.conn.Frames(th, 0, -1)
	if err != nil {
		s.resume(es.SuspendPolicy, th)

		return
	}

	if _, ok := s.nearestCFML(frames); !ok {
		s.resume(es.SuspendPolicy, th)

		return
	}

	if s.armWatchOut(th) == nil {
		s.watchOut[th] = watchOutState{since: time.Now()}
	}

	s.resume(es.SuspendPolicy, th)
}

// armWatchOut asks for a step out of the method the thread is in. It has no
// class filter: the call came through the runtime, and the step must end in
// whichever frame called it, CFML or not. It is an instruction step, not a
// line step, which would run on to the start of the next line and report the
// wrong one.
func (s *Session) armWatchOut(th jdwp.ThreadID) error {
	state, had := s.watchOut[th]

	s.clearStep(th)

	req, err := s.conn.SetEventRequest(jdwp.EventSingleStep, s.policy(),
		jdwp.ModStep{Thread: th, Size: jdwp.StepMin, Depth: jdwp.StepOut})
	if err != nil {
		return err
	}

	s.stepReqs[th] = req

	if had {
		s.watchOut[th] = state
	}

	return nil
}

// watchStep handles the step out of a mutation landing. It returns the watch
// that triggered and what it saw, or nil to let the thread go on. A landing in
// the runtime steps out again, to CFML. The caller holds mu.
func (s *Session) watchStep(es *jdwp.EventSet, h *hit) (*watch, string) {
	th := h.thread

	if !s.location(h.loc).CFML {
		st := s.watchOut[th]
		st.steps++
		s.watchOut[th] = st

		if st.steps <= maxWatchOutSteps && time.Since(st.since) < watchOutTimeout {
			if s.armWatchOut(th) == nil {
				s.resume(es.SuspendPolicy, th)

				return nil, ""
			}
		}

		// Exceeded depth/time budget without reaching a CFML frame: abandon cleanly.
		delete(s.watchOut, th)
		s.clearStep(th)
		s.releasePins(th)
		s.resume(es.SuspendPolicy, th)

		return nil, ""
	}

	delete(s.watchOut, th)
	s.clearStep(th)

	if w, detail := s.watchChanged(th); w != nil {
		return w, detail
	}

	s.releasePins(th)
	s.resume(es.SuspendPolicy, th)

	return nil, ""
}

// watchChanged re-reads every watch and returns the first whose value changed
// and whose condition holds, with what it saw, and what any other that changed
// with it saw. Every watch is read each time and its new value recorded: one
// left for later would be reported at a line that did not change it. The
// caller holds mu.
func (s *Session) watchChanged(th jdwp.ThreadID) (*watch, string) {
	var (
		first   *watch
		details []string
	)

	for _, w := range s.watches {
		cur, obj, has := s.readWatched(th, w)
		if !has {
			s.clearWatchVar(w)
		} else {
			s.watchVariable(th, w)
		}

		if has == w.has && cur == w.last && obj == w.lastObj {
			continue
		}

		was, hadValue := w.last, w.has
		w.last, w.lastObj, w.has = cur, obj, has

		if s.watchTriggers(th, w) {
			if first == nil {
				first = w
			}

			details = append(details, describeChange(w.expr, was, hadValue, cur, has))
		}
	}

	return first, strings.Join(details, "; ")
}

// watchTriggers applies a watch's condition and hit condition to a change.
func (s *Session) watchTriggers(th jdwp.ThreadID, w *watch) bool {
	if w.cond != nil {
		if ok, err := s.evalCondition(th, w.cond); err == nil && !ok {
			return false
		}
	}

	w.passed++

	return w.hit == nil || w.hit.matches(w.passed)
}

func describeChange(expr, was string, hadValue bool, cur string, has bool) string {
	switch {
	case !hadValue:
		return fmt.Sprintf("%s was set to %s", expr, cur)
	case !has:
		return fmt.Sprintf("%s was removed (it was %s)", expr, was)
	case was == cur:
		return fmt.Sprintf("%s was replaced by another %s", expr, cur)
	}

	return fmt.Sprintf("%s changed from %s to %s", expr, was, cur)
}
