package cfdebug

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
	cflog "github.com/cfmleditor/clif/internal/log"
)

func (s *Session) eventLoop() {
	defer func() { _ = s.conn.Close() }()

	prepCh := startEventWorker(func(es *jdwp.EventSet) { s.handled(es, s.handleClassPrepare) })
	stopCh := startEventWorker(func(es *jdwp.EventSet) { s.handled(es, s.handleStop) })

	defer close(prepCh)
	defer close(stopCh)

	for es := range s.conn.Events() {
		if len(es.Events) == 0 {
			continue
		}

		if vmGone(es) {
			s.emit(Event{Kind: EventExited, Message: "The server's JVM exited."})
			s.finish()

			return
		}

		th := es.Events[0].Thread

		if allClassPrepare(es) {
			prepCh <- es

			continue
		}

		if inv := s.invoking.Load(); inv != 0 && uint64(th) == inv {
			// A breakpoint or step hit inside code being evaluated.
			go s.resume(es.SuspendPolicy, th)

			continue
		}

		stopCh <- es
	}

	if !s.detaching.Load() && s.attached.Load() {
		s.emit(Event{Kind: EventExited, Message: "The connection to the server closed."})
	}

	s.finish()
}

// handled runs handle on es. A panic in it is recorded and the thread let go:
// the server suspended it for this event, and with nobody left to resume it the
// request it is serving would hang. The connection and the session stay.
func (s *Session) handled(es *jdwp.EventSet, handle func(*jdwp.EventSet)) {
	if cflog.Guard(nil, "debugger event panic", func() { handle(es) }) == nil {
		return
	}

	th := es.Events[0].Thread

	s.mu.Lock()
	defer s.mu.Unlock()

	// Not listed as stopped either: it is about to run.
	s.dropStopped(th)
	s.resume(es.SuspendPolicy, th)
	s.emit(Event{Kind: EventMessage, Message: "clif failed on an event from the server and let the request go on (an internal error, recorded on stderr or in the crash log)."})
}

// startEventWorker runs fn sequentially on queued EventSets using an unbounded
// intermediate queue so eventLoop never blocks (and therefore can always
// dispatch invoking-thread resumes without deadlocking) while bounding
// concurrency to one worker goroutine per category.
func startEventWorker(fn func(*jdwp.EventSet)) chan<- *jdwp.EventSet {
	in := make(chan *jdwp.EventSet, 16)
	out := make(chan *jdwp.EventSet)

	go func() {
		defer close(out)

		var q []*jdwp.EventSet

		for {
			if len(q) == 0 {
				es, ok := <-in
				if !ok {
					return
				}

				q = append(q, es)

				continue
			}

			select {
			case es, ok := <-in:
				if !ok {
					for _, item := range q {
						out <- item
					}

					return
				}

				q = append(q, es)
			case out <- q[0]:
				q[0] = nil
				q = q[1:]

				if len(q) == 0 {
					q = nil
				}
			}
		}
	}()

	go func() {
		for es := range out {
			fn(es)
		}
	}()

	return in
}

func vmGone(es *jdwp.EventSet) bool {
	return slices.ContainsFunc(es.Events, func(e jdwp.Event) bool {
		return e.Kind == jdwp.EventVMDeath || e.Kind == jdwp.EventVMDisconnected
	})
}

func allClassPrepare(es *jdwp.EventSet) bool {
	return !slices.ContainsFunc(es.Events, func(e jdwp.Event) bool {
		return e.Kind != jdwp.EventClassPrepare
	})
}

func (s *Session) resume(policy byte, th jdwp.ThreadID) {
	switch policy {
	case jdwp.SuspendEventThread:
		_ = s.conn.ResumeThread(th)
	case jdwp.SuspendAll:
		_ = s.conn.ResumeVM()
	}
}

// classPrepared handles a class the server has just loaded: a compiled
// template gets its breakpoints, an exception class its pending catchpoint.
// It takes no lock but bpMu and catchMu, so it can run while mu is held by an
// evaluation whose thread the load suspended.
func (s *Session) classPrepared(e *jdwp.Event) {
	s.class(e.TypeID, e.Signature)

	if strings.HasPrefix(e.Signature, "Lcf") {
		s.registerCFClass(e.TypeID)
	}

	s.catchLoaded(e.Signature, e.TypeID)
}

func (s *Session) handleClassPrepare(es *jdwp.EventSet) {
	for i := range es.Events {
		s.classPrepared(&es.Events[i])
	}

	s.resume(es.SuspendPolicy, es.Events[0].Thread)
}

// hit is what one event set says about a possible stop.
type hit struct {
	bp     *breakpoint
	reason string
	loc    jdwp.Location
	thread jdwp.ThreadID
	exc    jdwp.ObjectID
	// mutation is a watched container's method being entered; see watch.go.
	mutation bool
	watch    *watch
	detail   string
}

func (s *Session) collectHit(es *jdwp.EventSet) hit {
	var h hit

	for i := range es.Events {
		e := &es.Events[i]

		switch e.Kind {
		case jdwp.EventClassPrepare:
			s.classPrepared(e)
		case jdwp.EventBreakpoint:
			if _, ok := s.watchReqs[e.RequestID]; ok {
				h.thread, h.loc, h.mutation = e.Thread, e.Location, true

				break
			}

			if bp := s.hitBreakpoint(e.RequestID); bp != nil {
				h.thread, h.loc, h.bp = e.Thread, e.Location, bp
			}
		case jdwp.EventSingleStep:
			h.thread, h.loc, h.reason = e.Thread, e.Location, "step"
		case jdwp.EventException:
			h.thread, h.loc, h.exc, h.reason = e.Thread, e.Location, e.Exception, "exception"
		}
	}

	if h.reason == "" && h.bp != nil {
		h.reason = "breakpoint"
	}

	return h
}

func (s *Session) handleStop(es *jdwp.EventSet) {
	s.mu.Lock()
	defer s.mu.Unlock()

	h := s.collectHit(es)

	// A step event on a thread being paused is the pause itself arriving.
	if _, pausing := s.pausing[h.thread]; pausing && h.reason == "step" {
		s.clearPausing(h.thread)

		h.reason = "pause"
	}

	if h.mutation && h.reason == "" {
		s.watchMutation(es, h.thread)

		return
	}

	if h.reason == "step" {
		if _, ok := s.watchOut[h.thread]; ok {
			if h.watch, h.detail = s.watchStep(es, &h); h.watch == nil {
				return
			}

			h.reason = "data breakpoint"
		}
	}

	if h.reason == "" {
		s.resume(es.SuspendPolicy, es.Events[0].Thread)

		return
	}

	var condErr string

	if h.reason == "breakpoint" && h.bp.cond != nil {
		ok, err := s.evalCondition(h.thread, h.bp.cond)

		switch {
		case err != nil:
			condErr = err.Error()
		case !ok:
			s.releasePins(h.thread)
			s.resume(es.SuspendPolicy, h.thread)

			return
		}
	}

	// A hit condition counts the times the condition held; a logpoint writes
	// its message and lets the request go on. A condition that failed to
	// evaluate stops regardless, so the error is seen.
	if h.reason == "breakpoint" && condErr == "" {
		if stop, msg := s.passHit(h.bp); !stop || msg != "" {
			if stop && msg != "" {
				s.emit(Event{Kind: EventMessage, Message: s.interpolate(h.thread, 0, msg)})
			}

			s.releasePins(h.thread)
			s.resume(es.SuspendPolicy, h.thread)

			return
		}
	}

	// A step can reach a breakpoint: both come in one event set. The breakpoint
	// counts its hit and writes its message all the same, and stops a step that
	// would have gone on.
	atBreakpoint := h.reason == "step" && h.bp != nil && s.breakpointStops(&h)

	if h.reason == "step" && s.stepAgain(h.thread, h.loc) {
		if !atBreakpoint {
			if h.bp != nil {
				s.releasePins(h.thread)
			}

			s.resume(es.SuspendPolicy, h.thread)

			return
		}

		h.reason = "breakpoint"
	}

	// Any stop ends a pause still waiting for its step.
	s.clearPausing(h.thread)
	s.clearStep(h.thread)
	delete(s.stepFrom, h.thread)

	// The user's own step has landed (a watch's step-out became a stop above):
	// a watched write inside it was let go by watchMutation, so look for it.
	if h.reason == "step" && len(s.watches) > 0 {
		if w, detail := s.watchChanged(h.thread); w != nil {
			h.watch, h.detail, h.reason = w, detail, "data breakpoint"
		}
	}

	name, _ := s.conn.ThreadName(h.thread)
	st := Stop{
		Thread: ThreadID(h.thread), ThreadName: name, Reason: h.reason,
		Location: s.location(h.loc), ConditionError: condErr,
		AllThreads: es.SuspendPolicy == jdwp.SuspendAll,
	}

	if h.bp != nil && h.reason == "breakpoint" {
		st.Breakpoint = h.bp.id
	}

	if h.watch != nil {
		st.Breakpoint, st.Detail = h.watch.id, h.detail
	}

	if h.exc != 0 {
		st.Exception = s.describeException(h.thread, h.exc)
		s.pin(h.thread, h.exc)
	}

	if !st.Location.CFML {
		st.Frame = s.firstCFMLFrame(h.thread)
	}

	// If this thread was already held (e.g. pauseTimedOut suspended it while
	// this step event was queued), release the earlier suspension so the JVM
	// suspend count stays 1 and Continue fully resumes the thread.
	for _, prev := range s.stopped {
		if prev.thread == h.thread {
			s.resume(prev.policy, prev.thread)
		}
	}

	s.dropStopped(h.thread)
	s.stopped = append(s.stopped, &stopped{stop: st, thread: h.thread, policy: es.SuspendPolicy, exc: h.exc})
	s.emit(Event{Kind: EventStopped, Stop: &st})
}

// breakpointStops judges a breakpoint a step landed on: its condition, its hit
// condition and, for a logpoint, its message, which is written. It reports
// whether the breakpoint would have stopped the thread. The caller holds mu.
func (s *Session) breakpointStops(h *hit) bool {
	if h.bp.cond != nil {
		if ok, err := s.evalCondition(h.thread, h.bp.cond); err != nil || !ok {
			return err != nil
		}
	}

	stop, msg := s.passHit(h.bp)
	if stop && msg != "" {
		s.emit(Event{Kind: EventMessage, Message: s.interpolate(h.thread, 0, msg)})

		return false
	}

	return stop
}

func (s *Session) firstCFMLFrame(th jdwp.ThreadID) int {
	frames, err := s.conn.Frames(th, 0, -1)
	if err != nil {
		return 0
	}

	for i := range frames {
		if IsCFMLPath(s.classSource(s.class(frames[i].Location.Class, ""))) {
			return i
		}
	}

	return 0
}

func (s *Session) describeException(th, exc jdwp.ObjectID) string {
	name := "exception"

	if rt, err := s.conn.ObjectType(exc); err == nil {
		name = className(s.classSig(s.class(rt, "")))
	}

	msg, err := s.invoke(th, exc, "getMessage", "()Ljava/lang/String;")
	if err == nil && !msg.IsNull() {
		if text, err := s.conn.StringValue(msg.Obj); err == nil && text != "" {
			return name + ": " + text
		}
	}

	return name
}

func (s *Session) dropStopped(th jdwp.ThreadID) {
	s.stopped = slices.DeleteFunc(s.stopped, func(st *stopped) bool { return st.thread == th })
}

func (s *Session) clearStep(th jdwp.ThreadID) {
	if req, ok := s.stepReqs[th]; ok {
		_ = s.conn.ClearEventRequest(jdwp.EventSingleStep, req)
		delete(s.stepReqs, th)
	}

	// A step that is gone (a stop, a user step, a resume) is no step out of a
	// mutation either; armWatchOut puts the mark back when it re-arms.
	delete(s.watchOut, th)
}

func (s *Session) acquirePin(obj jdwp.ObjectID) error {
	if s.pinCount == nil {
		s.pinCount = map[jdwp.ObjectID]int{}
	}

	if s.pinCount[obj] == 0 {
		if err := s.conn.DisableCollection(obj); err != nil {
			return err
		}
	}

	s.pinCount[obj]++

	return nil
}

func (s *Session) releasePin(obj jdwp.ObjectID) {
	if s.pinCount[obj] == 0 {
		return
	}

	s.pinCount[obj]--

	if s.pinCount[obj] == 0 {
		delete(s.pinCount, obj)
		_ = s.conn.EnableCollection(obj)
	}
}

func (s *Session) pin(th, obj jdwp.ObjectID) {
	if obj == 0 {
		return
	}

	set := s.pinned[th]
	if _, ok := set[obj]; ok {
		return
	}

	if err := s.acquirePin(obj); err == nil {
		if set == nil {
			set = map[jdwp.ObjectID]struct{}{}
			s.pinned[th] = set
		}

		set[obj] = struct{}{}
	}
}

func (s *Session) releasePins(th jdwp.ThreadID) {
	for o := range s.pinned[th] {
		s.releasePin(o)
	}

	delete(s.pinned, th)
}

// held returns the stopped thread, or the most recent stop for thread 0.
// The caller holds mu.
func (s *Session) held(t ThreadID) (*stopped, error) {
	if len(s.stopped) == 0 {
		return nil, errNoThread
	}

	if t == 0 {
		return s.stopped[len(s.stopped)-1], nil
	}

	for _, st := range s.stopped {
		if st.thread == jdwp.ThreadID(t) {
			return st, nil
		}
	}

	return nil, errNotStopped
}

// heldLive is held, for what must run code in the thread: not a thread
// that was paused without an event (errLimited).
func (s *Session) heldLive(t ThreadID) (*stopped, error) {
	st, err := s.held(t)
	if err != nil {
		return nil, err
	}

	if st.limited {
		return nil, errLimited
	}

	return st, nil
}

// resumeHeld lets a held thread run again. The caller holds mu.
func (s *Session) resumeHeld(st *stopped) {
	if st.policy == jdwp.SuspendAll {
		stopped := s.stopped
		s.stopped = nil

		for _, other := range stopped {
			s.releasePins(other.thread)
			s.resume(other.policy, other.thread)
		}

		return
	}

	s.releasePins(st.thread)
	s.dropStopped(st.thread)
	s.resume(st.policy, st.thread)
}

// Stopped lists the threads the session holds, oldest first.
func (s *Session) Stopped() []Stop {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Stop, 0, len(s.stopped))
	for _, st := range s.stopped {
		out = append(out, st.stop)
	}

	return out
}

// Continue resumes a stopped thread (0: the most recent stop).
func (s *Session) Continue(t ThreadID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.held(t)
	if err != nil {
		return err
	}

	s.resumeHeld(st)

	return nil
}

// ContinueAll resumes every stopped thread and reports how many.
func (s *Session) ContinueAll() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	stopped := s.stopped
	s.stopped = nil

	for _, st := range stopped {
		s.releasePins(st.thread)
		s.resume(st.policy, st.thread)
	}

	return len(stopped)
}

// StepKind is how far a step goes.
type StepKind int32

// Step kinds.
const (
	StepInto StepKind = jdwp.StepInto
	StepOver StepKind = jdwp.StepOver
	StepOut  StepKind = jdwp.StepOut
)

// Step resumes a stopped thread until it reaches another line. Unless
// Options.JavaFrames is set it stops only in compiled CFML, so stepping into
// a call goes to the called template or function, never into the runtime.
func (s *Session) Step(t ThreadID, kind StepKind) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.held(t)
	if err != nil {
		return err
	}

	if err := s.armStep(st.thread, kind); err != nil {
		return err
	}

	s.stepFrom[st.thread] = stepOrigin{kind: kind, loc: st.stop.Location}
	s.resumeHeld(st)

	return nil
}

// stepOrigin is where a step began.
type stepOrigin struct {
	kind StepKind
	loc  Location
}

// armStep installs the single-step request for a thread, replacing any.
//
// Into and over steps go an instruction at a time and stepAgain finds where
// the line changes. The VM's own line step cannot be used: ColdFusion's line
// tables are not in pc order (each template's ends with a "line 1" entry for
// its first instructions), the VM takes the range of a line from the entry
// after it in the table, and a step begun on such a line runs to the end of
// the method, skipping the rest of an include or function.
func (s *Session) armStep(th jdwp.ThreadID, kind StepKind) error {
	s.clearStep(th)

	size := int32(jdwp.StepMin)
	if kind == StepOut {
		size = jdwp.StepLine
	}

	mods := []jdwp.Modifier{jdwp.ModStep{Thread: th, Size: size, Depth: int32(kind)}}
	if !s.opts.JavaFrames {
		mods = append(mods, jdwp.ModClassMatch{Pattern: "cf*"})
	}

	req, err := s.conn.SetEventRequest(jdwp.EventSingleStep, s.policy(), mods...)
	if err != nil {
		return err
	}

	s.stepReqs[th] = req

	return nil
}

// stepAgain reports whether a step has not yet reached a new line, and if so
// arms the next instruction. A location with no line (a method's first
// instructions) and one on the line the step began on both count as not yet.
func (s *Session) stepAgain(th jdwp.ThreadID, at jdwp.Location) bool {
	o, ok := s.stepFrom[th]
	loc := s.location(at)

	if !ok || o.kind == StepOut || !loc.CFML {
		return false
	}

	same := loc.Line == 0 || (loc.Line == o.loc.Line && loc.Source == o.loc.Source &&
		loc.Class == o.loc.Class && loc.Method == o.loc.Method)

	// Stepping into a function lands on its declaration line, where its
	// arguments are bound: go on to the first statement.
	if !same && o.kind == StepInto && loc.Method == "runFunction" &&
		(loc.Class != o.loc.Class || loc.Method != o.loc.Method) && s.isFirstLine(at, loc.Line) {
		o.loc = loc
		s.stepFrom[th] = o
		same = true
	}

	if !same {
		return false
	}

	return s.armStep(th, o.kind) == nil
}

// isFirstLine reports whether line is the lowest line of the method at loc
// and the method has others.
func (s *Session) isFirstLine(at jdwp.Location, line int) bool {
	ci := s.class(at.Class, "")

	m := s.method(ci, at.Method)
	if m == nil {
		return false
	}

	lo, other := 0, false

	for _, e := range s.lines(ci, m) {
		l := toCFLine(ci, e.Line)

		switch {
		case lo == 0 || l < lo:
			if lo != 0 {
				other = true
			}

			lo = l
		case l != lo:
			other = true
		}
	}

	return line == lo && other
}

// catchpoint is an exception catchpoint on one class: its exception
// requests, one per loaded class of that name, and, when it was set before
// the class loaded, the class-prepare request that waits for it.
type catchpoint struct {
	exReqs     []int32
	prepareReq int32
}

// CatchException stops whenever a throwable of the named class, or of a
// subclass, is thrown. A class the server has not loaded yet is caught from
// when it loads.
func (s *Session) CatchException(class string) error {
	sig := "L" + strings.ReplaceAll(class, ".", "/") + ";"

	cls, err := s.conn.ClassesBySignature(sig)
	if err != nil {
		return err
	}

	s.catchMu.Lock()
	defer s.catchMu.Unlock()

	if _, ok := s.catches[sig]; ok {
		return fmt.Errorf("already stopping on %s", class)
	}

	cp := &catchpoint{}

	for i := range cls {
		if err := s.catchClass(cp, cls[i].ID); err != nil {
			for _, req := range cp.exReqs {
				_ = s.conn.ClearEventRequest(jdwp.EventException, req)
			}

			return err
		}
	}

	if len(cls) == 0 {
		cp.prepareReq, err = s.conn.SetEventRequest(jdwp.EventClassPrepare, jdwp.SuspendEventThread,
			jdwp.ModClassMatch{Pattern: class})
		if err != nil {
			return err
		}

		// It may have loaded since it was looked for, before anything waited.
		if cls, err = s.conn.ClassesBySignature(sig); err == nil {
			for i := range cls {
				_ = s.catchClass(cp, cls[i].ID)
			}
		}
	}

	s.catches[sig] = cp

	return nil
}

// catchClass adds the exception request for one loaded class. The caller
// holds catchMu.
func (s *Session) catchClass(cp *catchpoint, id jdwp.ReferenceTypeID) error {
	req, err := s.conn.SetEventRequest(jdwp.EventException, s.policy(),
		jdwp.ModExceptionOnly{Class: id, Caught: true, Uncaught: true})
	if err != nil {
		return err
	}

	cp.exReqs = append(cp.exReqs, req)

	return nil
}

// catchLoaded applies a waiting catchpoint to a class that has just loaded.
func (s *Session) catchLoaded(sig string, id jdwp.ReferenceTypeID) {
	s.catchMu.Lock()
	defer s.catchMu.Unlock()

	if cp := s.catches[sig]; cp != nil && cp.prepareReq != 0 {
		_ = s.catchClass(cp, id)
	}
}

// ClearCatches removes every exception catchpoint and reports how many.
func (s *Session) ClearCatches() int {
	s.catchMu.Lock()
	defer s.catchMu.Unlock()

	n := len(s.catches)

	for sig, cp := range s.catches {
		for _, req := range cp.exReqs {
			_ = s.conn.ClearEventRequest(jdwp.EventException, req)
		}

		if cp.prepareReq != 0 {
			_ = s.conn.ClearEventRequest(jdwp.EventClassPrepare, cp.prepareReq)
		}

		delete(s.catches, sig)
	}

	return n
}

// ThreadInfo is a live server thread.
type ThreadInfo struct {
	Name    string
	ID      ThreadID
	Stopped bool
	// Running is set for a thread that is doing something (running, sleeping
	// or waiting for a monitor), not parked idle: for a server's thread pool,
	// the requests being served. Those are the threads Pause can stop.
	Running bool
}

// Threads lists every live thread in the server.
func (s *Session) Threads() ([]ThreadInfo, error) {
	ids, err := s.conn.AllThreads()
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	held := map[jdwp.ThreadID]bool{}

	for _, st := range s.stopped {
		held[st.thread] = true
	}
	s.mu.Unlock()

	out := make([]ThreadInfo, 0, len(ids))

	for _, id := range ids {
		name, _ := s.conn.ThreadName(id)
		st, _, _ := s.conn.ThreadStatus(id)
		out = append(out, ThreadInfo{
			ID: ThreadID(id), Name: name, Stopped: held[id],
			// JDWP: 1 running, 2 sleeping, 3 monitor; 4 is waiting or parked, which
			// is what an idle pool thread is doing.
			Running: !held[id] && (st == 1 || st == 2 || st == 3) && isWorker(name),
		})
	}

	return out, nil
}

// isWorker reports whether a thread's name is a pool worker's: a Tomcat
// request thread (http-nio-8500-exec-3), a scheduler's (DefaultQuartzScheduler_
// Worker-2) or an executor's (pool-4-thread-1). The server's own threads (the
// poller, the acceptor, signal and reference handlers) are not CFML, and a
// client can still reach any thread by name when it lists them all.
func isWorker(name string) bool {
	return strings.Contains(name, "-exec-") || strings.Contains(name, "Worker-") ||
		(strings.HasPrefix(name, "pool-") && strings.Contains(name, "-thread-"))
}

// pauseGrace is how long a paused thread gets to reach a debugger event
// before it is suspended where it stands.
var pauseGrace = 3 * time.Second

var errLimited = errors.New("this thread was paused inside a blocking call, so values cannot be read yet; " +
	"step (next, step, out) or continue, and it stops where they can")

// Pause stops a running thread, reported as stopped at the nearest CFML frame
// (a request caught in ColdFusion's runtime, say waiting on a database, shows
// the template line that called in). A thread running no CFML at all is let
// go again with an error.
//
// The thread is stopped by a debugger event, the way a breakpoint does it,
// because only an event-stopped thread can have methods run in it, which
// reading a value needs: a single-step is armed and the thread runs to its
// next bytecode, which is at once for code that is running and when the call
// returns for a thread blocked in one. If it has not got there after
// pauseGrace it is suspended where it is instead: its stack can be read but
// not its values, until a step lets it reach an event (errLimited). The line
// shown may be a statement or two past where the thread was when Pause was
// called.
func (s *Session) Pause(t ThreadID) error {
	if t == 0 {
		return errors.New("name the thread to pause: threads shows the running requests")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	th := jdwp.ThreadID(t)

	for _, st := range s.stopped {
		if st.thread == th {
			return errors.New("that thread is already stopped")
		}
	}

	if _, pausing := s.pausing[th]; pausing {
		return errors.New("that thread is already pausing")
	}

	// A step in progress ends here.
	s.clearStep(th)
	delete(s.stepFrom, th)

	if err := s.conn.SuspendThread(th); err != nil {
		return fmt.Errorf("cannot suspend the thread: %w", err)
	}

	frames, err := s.conn.Frames(th, 0, -1)
	if err != nil || len(frames) == 0 {
		_ = s.conn.ResumeThread(th)

		return errors.New("the thread has no frames to stop in")
	}

	if _, ok := s.nearestCFML(frames); !ok {
		_ = s.conn.ResumeThread(th)

		return errors.New("that thread is not running CFML")
	}

	if err := s.armStep(th, StepInto); err != nil {
		// No event to wait for: stop it where it is.
		s.holdPaused(th, frames)

		return nil
	}

	s.pauseGen++
	gen := s.pauseGen

	timer := time.AfterFunc(pauseGrace, func() {
		cflog.Guard(nil, "debugger pause panic", func() { s.pauseTimedOut(th, gen) })
	})

	s.pausing[th] = pauseState{gen: gen, timer: timer}

	_ = s.conn.ResumeThread(th)

	return nil
}

// clearPausing cancels and forgets an in-flight pause on th; the caller holds mu.
func (s *Session) clearPausing(th jdwp.ThreadID) {
	if ps, ok := s.pausing[th]; ok {
		if ps.timer != nil {
			ps.timer.Stop()
		}

		delete(s.pausing, th)
	}
}

// nearestCFML finds the innermost frame in a CFML template.
func (s *Session) nearestCFML(frames []jdwp.Frame) (int, bool) {
	for i := range frames {
		if IsCFMLPath(s.classSource(s.class(frames[i].Location.Class, ""))) {
			return i, true
		}
	}

	return 0, false
}

// pauseTimedOut suspends a thread that never reached its step event.
func (s *Session) pauseTimedOut(th jdwp.ThreadID, gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ps, ok := s.pausing[th]
	if !ok || ps.gen != gen {
		return // it stopped, was let go, or a newer Pause superseded this one
	}

	delete(s.pausing, th)
	s.clearStep(th)
	delete(s.stepFrom, th)

	if s.conn.SuspendThread(th) != nil {
		return
	}

	frames, err := s.conn.Frames(th, 0, -1)
	if err != nil || len(frames) == 0 {
		_ = s.conn.ResumeThread(th)

		return
	}

	if _, ok := s.nearestCFML(frames); !ok {
		_ = s.conn.ResumeThread(th)

		return
	}

	s.holdPaused(th, frames)
}

// holdPaused records a thread suspended with ThreadReference.Suspend as
// stopped. The caller holds mu and has suspended it once.
func (s *Session) holdPaused(th jdwp.ThreadID, frames []jdwp.Frame) {
	idx, _ := s.nearestCFML(frames)
	name, _ := s.conn.ThreadName(th)
	st := Stop{
		Thread: ThreadID(th), ThreadName: name, Reason: "pause",
		Location: s.location(frames[0].Location), Frame: idx,
	}

	s.stopped = append(s.stopped, &stopped{stop: st, thread: th, policy: jdwp.SuspendEventThread, limited: true})
	s.emit(Event{Kind: EventStopped, Stop: &st})
}

// Frame is one stack frame of a stopped thread.
type Frame struct {
	Location Location
	Index    int
}

// Frames returns a stopped thread's stack, innermost first.
func (s *Session) Frames(t ThreadID) ([]Frame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.held(t)
	if err != nil {
		return nil, err
	}

	frames, err := s.conn.Frames(st.thread, 0, -1)
	if err != nil {
		return nil, err
	}

	out := make([]Frame, 0, len(frames))
	for i := range frames {
		out = append(out, Frame{Index: i, Location: s.location(frames[i].Location)})
	}

	return out, nil
}
