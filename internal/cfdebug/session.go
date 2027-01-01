// Package cfdebug debugs Adobe ColdFusion at the level of CFML: breakpoints
// on template lines, stepping that stays in compiled CFML, CFML stack traces,
// and the CF scopes (VARIABLES, URL, FORM, LOCAL, ARGUMENTS, ...).
//
// ColdFusion compiles each template to a JVM class named after the file
// (index.cfm becomes cfindex2ecfm<hash>), records the template's path in the
// class's SourceFile attribute and keeps CFML line numbers in its line table.
// So a template line is a JVM location, and the package works over JDWP
// (internal/jdwp) against a server started with
// -agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=...
//
// A Session is frontend-neutral: methods return data, never print, and what
// happens in the server (a stop, a breakpoint resolving, the VM exiting) is
// reported to Options.OnEvent from one goroutine, in order. clif debug is one
// frontend; a Debug Adapter Protocol server is meant to be another.
package cfdebug

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
	cflog "github.com/cfmleditor/clif/internal/log"
)

// ThreadID identifies a server thread (a ColdFusion request thread, usually).
type ThreadID uint64

// PathMap translates a path prefix as the server knows it to a local one.
type PathMap struct {
	Remote string
	Local  string
}

// Options configure a session.
type Options struct {
	// OnEvent receives stops, breakpoint resolutions and the VM's exit. It is
	// called from one goroutine, never while the session holds a lock, so it
	// may call back into the session.
	OnEvent func(Event)
	// PathMaps and SourceRoots find a template's source on this machine.
	PathMaps    []PathMap
	SourceRoots []string
	// DialTimeout bounds the connection and handshake (default 10s).
	DialTimeout time.Duration
	// SuspendAll suspends the whole server on a stop rather than only the
	// thread that stopped. Off by default so other requests keep being served.
	SuspendAll bool
	// JavaFrames lets steps stop in non-CFML code too.
	JavaFrames bool
	// Engine is the engine the project declares (cfmlEngine in .clif.json),
	// or EngineUnknown. Attach refuses an engine the debugger does not
	// support, and a server whose engine differs from the declared one.
	Engine Engine
}

// EventKind says what an Event reports.
type EventKind int

// Event kinds.
const (
	EventStopped EventKind = iota + 1
	EventBreakpointResolved
	EventExited
	// EventMessage is text from the debugger or the server for the user.
	EventMessage
)

// Event is something that happened in the server.
type Event struct {
	Stop       *Stop
	Breakpoint *BreakpointInfo
	Message    string
	Kind       EventKind
}

// Location is a code position, in CFML terms when it is in a template.
type Location struct {
	Source string // the template path the server compiled, or a Java source file
	Class  string // the JVM class
	Method string
	Line   int
	CFML   bool
}

// String gives "template:line", or Class.method for a Java frame with no
// source file.
func (l Location) String() string {
	if l.Source == "" {
		return l.Class + "." + l.Method
	}

	return fmt.Sprintf("%s:%d", l.Source, l.Line)
}

// Stop describes a thread the session has suspended.
type Stop struct {
	ThreadName     string
	Reason         string // "breakpoint", "step", "exception", "pause" or "data breakpoint"
	Exception      string
	ConditionError string
	Location       Location
	Thread         ThreadID
	Breakpoint     int
	// Detail says more about the stop: what a data breakpoint saw change.
	Detail string
	// Frame is the frame to show first: 0, or the nearest CFML frame when
	// the thread stopped in Java code (an exception thrown in the runtime).
	Frame int
	// AllThreads is set when the JVM suspended all threads for this stop.
	AllThreads bool
}

var (
	errNotStopped = errors.New("that thread is not stopped by the debugger")
	errNoThread   = errors.New("no thread is stopped")
)

// Session is one attachment to a ColdFusion server.
type Session struct {
	conn *jdwp.Conn
	opts Options

	// mu guards the stopped threads and everything that runs code in the
	// server (method invocation). Lock order: mu, then bpMu or catchMu, then
	// cmu. Class loads take only bpMu and catchMu, never mu: a load can
	// suspend the very thread an evaluation holding mu is waiting on.
	mu       sync.Mutex
	stopped  []*stopped
	stepReqs map[jdwp.ThreadID]int32
	// stepFrom is where each thread's step began; see stepAgain.
	stepFrom map[jdwp.ThreadID]stepOrigin
	// pausing holds the threads Pause has set running to a step event.
	pausing  map[jdwp.ThreadID]pauseState
	pauseGen uint64
	pinned   map[jdwp.ThreadID]map[jdwp.ObjectID]struct{}
	// pinCount tracks total active pins across all threads and watches so
	// EnableCollection is called only when the last pin on an object drops.
	pinCount map[jdwp.ObjectID]int
	// watches are the data breakpoints; watchReqs maps each JDWP request one
	// installed to it, and watchOut holds the threads stepping out of a
	// mutation of a watched container. See watch.go.
	watches   []*watch
	watchReqs map[int32]*watch
	watchPins map[jdwp.ObjectID]int
	watchOut  map[jdwp.ThreadID]watchOutState

	// catchMu guards the exception catchpoints, by class signature.
	catchMu sync.Mutex
	catches map[string]*catchpoint

	// bpMu guards breakpoints and the set of compiled CFML classes.
	bpMu      sync.Mutex
	bps       []*breakpoint
	nextBP    int
	reqToBP   map[int32]*breakpoint
	cfClasses map[jdwp.ReferenceTypeID]*classInfo

	cmu     sync.Mutex
	classes map[jdwp.ReferenceTypeID]*classInfo

	srcMu    sync.Mutex
	srcCache map[string]srcCopy

	// invoking is the thread a method is being invoked on, if any: events
	// that thread raises meanwhile are resumed, not reported.
	invoking atomic.Uint64

	emitMu   sync.Mutex
	emitQ    []Event
	emitWake chan struct{}

	done      chan struct{}
	doneOnce  sync.Once
	vm        string
	engine    Engine
	attached  atomic.Bool
	detaching atomic.Bool
}

type pauseState struct {
	gen   uint64
	timer *time.Timer
}

type watchOutState struct {
	since time.Time
	steps int
}

type stopped struct {
	stop Stop
	// limited marks a thread suspended without an event (a Pause that timed
	// out): no method can be run in it, so no value can be read.
	thread  jdwp.ThreadID
	policy  byte
	limited bool
	// exc is the exception object a catchpoint stopped on, pinned while held.
	exc jdwp.ObjectID
}

// Attach connects to a ColdFusion server's JDWP port, such as
// "localhost:5005".
func Attach(ctx context.Context, addr string, opts *Options) (*Session, error) {
	var o Options
	if opts != nil {
		o = *opts
	}

	// A project that declares another engine needs no connection to be told no.
	if err := CheckEngine(o.Engine, EngineUnknown); err != nil {
		return nil, err
	}

	if o.DialTimeout <= 0 {
		o.DialTimeout = 10 * time.Second
	}

	conn, err := jdwp.Dial(ctx, addr, o.DialTimeout)
	if err != nil {
		return nil, err
	}

	s := &Session{
		conn: conn, opts: o,
		stepReqs: map[jdwp.ThreadID]int32{}, stepFrom: map[jdwp.ThreadID]stepOrigin{}, pausing: map[jdwp.ThreadID]pauseState{}, watchReqs: map[int32]*watch{}, watchOut: map[jdwp.ThreadID]watchOutState{}, catches: map[string]*catchpoint{},
		pinned:  map[jdwp.ThreadID]map[jdwp.ObjectID]struct{}{},
		reqToBP: map[int32]*breakpoint{}, cfClasses: map[jdwp.ReferenceTypeID]*classInfo{},
		classes: map[jdwp.ReferenceTypeID]*classInfo{}, srcCache: map[string]srcCopy{},
		emitWake: make(chan struct{}, 1), done: make(chan struct{}),
	}

	// If ctx is canceled during the initial attach handshake (Version,
	// AllClasses, worker pool), close conn so in-flight JDWP calls abort.
	// Using context.AfterFunc avoids racing with the caller's defer cancel().
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if v, err := conn.Version(); err == nil {
		s.vm = strings.TrimSpace(v.VMName + " " + v.VMVersion)
	}

	go s.emitLoop()

	if err := s.watchClasses(ctx); err != nil {
		// Nobody is told of the connection closing: Attach reports the error.
		s.detaching.Store(true)

		_ = conn.Close()

		s.finish()

		return nil, err
	}

	if !stop() {
		s.detaching.Store(true)

		_ = conn.Close()

		s.finish()

		return nil, ctx.Err()
	}

	s.attached.Store(true)

	return s, nil
}

// watchClasses asks to hear of every class ColdFusion compiles from here on,
// then registers those already loaded. The request comes first so no class
// can load unseen between the two; registering one twice is harmless.
func (s *Session) watchClasses(ctx context.Context) error {
	_, err := s.conn.SetEventRequest(jdwp.EventClassPrepare, jdwp.SuspendEventThread,
		jdwp.ModClassMatch{Pattern: "cf*"})
	if err != nil {
		return fmt.Errorf("watching for compiled templates: %w", err)
	}

	go s.eventLoop()

	classes, err := s.conn.AllClasses()
	if err != nil {
		return err
	}

	// The class list says which engine this is. Only Adobe ColdFusion's
	// classes can be debugged, so another engine ends the attach here.
	for i := range classes {
		if e := engineOf(classes[i].Signature); e != EngineUnknown {
			s.engine = e

			break
		}
	}

	if err := CheckEngine(s.opts.Engine, s.engine); err != nil {
		return err
	}

	// Each class costs a round trip or two to the server, and a server that
	// has compiled thousands of templates holds thousands of classes: ask for
	// them in parallel, which the connection allows.
	var wg sync.WaitGroup

	work := make(chan *jdwp.ClassEntry)

	for range attachWorkers {
		wg.Go(func() {
			for c := range work {
				cflog.Guard(nil, "debugger class panic", func() {
					s.class(c.ID, c.Signature)
					s.registerCFClass(c.ID)
				}, cflog.String("class", c.Signature))
			}
		})
	}

	for i := range classes {
		if ctx.Err() != nil {
			break
		}

		c := &classes[i]
		if strings.HasPrefix(c.Signature, "Lcf") && c.Status&jdwp.ClassStatusPrepared != 0 {
			work <- c
		}
	}

	close(work)
	wg.Wait()

	return ctx.Err()
}

// attachWorkers is how many classes are read at once on attaching.
const attachWorkers = 16

// Engine is the CFML engine detected on the server, or EngineUnknown.
func (s *Session) Engine() Engine { return s.engine }

// VM names the server's JVM.
func (s *Session) VM() string { return s.vm }

// Done is closed when the session ends: detached, or the server went away.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) finish() { s.doneOnce.Do(func() { close(s.done) }) }

// Detach clears every request, resumes every thread the session suspended
// and closes the connection. The server carries on as if never debugged.
func (s *Session) Detach() {
	if !s.detaching.CompareAndSwap(false, true) {
		return
	}

	// Dispose releases all debugger-held pins and resumes what the session
	// suspended. It gets a few seconds: a server too stuck to answer is let
	// go by closing the connection, which ends the debug session on its side
	// all the same.
	disposed := make(chan struct{})

	go func() {
		_ = s.conn.Dispose()

		close(disposed)
	}()

	select {
	case <-disposed:
	case <-time.After(5 * time.Second):
	}

	_ = s.conn.Close()
	s.finish()
}

// CompiledTemplates counts the CFML classes the session knows of.
func (s *Session) CompiledTemplates() int {
	s.bpMu.Lock()
	defer s.bpMu.Unlock()

	return len(s.cfClasses)
}

// emit queues an event for OnEvent. Safe to call with any lock held.
func (s *Session) emit(e Event) {
	if s.opts.OnEvent == nil {
		return
	}

	s.emitMu.Lock()
	s.emitQ = append(s.emitQ, e)
	s.emitMu.Unlock()

	select {
	case s.emitWake <- struct{}{}:
	default:
	}
}

func (s *Session) emitLoop() {
	for {
		select {
		case <-s.emitWake:
		case <-s.done:
			s.drainEvents()

			return
		}

		s.drainEvents()
	}
}

func (s *Session) drainEvents() {
	for {
		s.emitMu.Lock()
		q := s.emitQ
		s.emitQ = nil
		s.emitMu.Unlock()

		if len(q) == 0 {
			return
		}

		for i := range q {
			cflog.Guard(nil, "debugger event callback panic", func() { s.opts.OnEvent(q[i]) })
		}
	}
}

// policy is the suspend policy for breakpoints, steps and catchpoints.
func (s *Session) policy() byte {
	if s.opts.SuspendAll {
		return jdwp.SuspendAll
	}

	return jdwp.SuspendEventThread
}
