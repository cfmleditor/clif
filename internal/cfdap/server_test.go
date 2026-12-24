package cfdap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

type fakeDbg struct {
	onEvent   func(cfdebug.Event)
	opts      *cfdebug.Options
	done      chan struct{}
	ended     sync.Once
	bps       []cfdebug.BreakpointInfo
	deleted   []int
	catches   []string
	steps     []cfdebug.StepKind
	sets      []string
	paused    []cfdebug.ThreadID
	detached  atomic.Bool
	idle      bool // no request is running or stopped
	broken    bool // Threads panics
	watched   []string
	unwatched []int
	mu        sync.Mutex
}

func (f *fakeDbg) SetBreakpointWith(file string, line int, o cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if o.Condition == "bad" {
		return cfdebug.BreakpointInfo{}, errors.New("bad condition")
	}

	bi := cfdebug.BreakpointInfo{
		ID: len(f.bps) + 1, File: file, Line: line, ActualLine: line, Condition: o.Condition,
		HitCondition: o.HitCondition, LogMessage: o.LogMessage,
	}
	if strings.HasSuffix(file, "index.cfm") {
		bi.Sources = []string{"/app/index.cfm"}
	}

	f.bps = append(f.bps, bi)

	return bi, nil
}

func (f *fakeDbg) Breakpoints() []cfdebug.BreakpointInfo { return f.bps }

func (f *fakeDbg) DeleteBreakpoint(id int) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.deleted = append(f.deleted, id)

	return 1
}

func (f *fakeDbg) Threads() ([]cfdebug.ThreadInfo, error) {
	if f.broken {
		panic("boom")
	}

	if f.idle {
		return []cfdebug.ThreadInfo{{ID: 8, Name: "idle"}}, nil
	}

	return []cfdebug.ThreadInfo{
		{ID: 7, Name: "req", Stopped: true}, {ID: 8, Name: "idle"}, {ID: 9, Name: "busy", Running: true},
	}, nil
}

func (f *fakeDbg) Frames(cfdebug.ThreadID) ([]cfdebug.Frame, error) {
	return []cfdebug.Frame{
		{Index: 0, Location: cfdebug.Location{Source: "/app/index.cfm", Method: "runPage", Line: 3, CFML: true}},
		{Index: 1, Location: cfdebug.Location{Class: "x.Y", Method: "z"}},
	}, nil
}

func (f *fakeDbg) Scope(_ cfdebug.ThreadID, _ int, name string) (cfdebug.Variable, error) {
	if name == "SESSION" {
		return cfdebug.Variable{}, errors.New("not available")
	}

	return cfdebug.Variable{Name: name, Ref: 100, Len: 2}, nil
}

func (f *fakeDbg) Children(_ cfdebug.ThreadID, ref uint64, _ int) ([]cfdebug.Variable, error) {
	if ref == 100 {
		return []cfdebug.Variable{
			{Name: "x", Value: "1", Type: "number", Len: -1},
			{Name: "s", Value: "struct", Type: "struct", Ref: 200, Len: 1},
		}, nil
	}

	return []cfdebug.Variable{{Name: "k", Value: `"v"`, Type: "string", Len: -1}}, nil
}

func (f *fakeDbg) Evaluate(_ cfdebug.ThreadID, _ int, expr string) (cfdebug.Variable, error) {
	return cfdebug.Variable{Name: expr, Value: "42", Type: "number", Len: -1}, nil
}

func (f *fakeDbg) SetValue(_ cfdebug.ThreadID, _ int, expr, value string) error {
	f.sets = append(f.sets, expr+"="+value)

	return nil
}

func (f *fakeDbg) Continue(cfdebug.ThreadID) error { return nil }

func (f *fakeDbg) ContinueAll() int { return 1 }

func (f *fakeDbg) Pause(t cfdebug.ThreadID) error {
	f.paused = append(f.paused, t)

	return nil
}

func (f *fakeDbg) Step(_ cfdebug.ThreadID, k cfdebug.StepKind) error {
	f.steps = append(f.steps, k)

	return nil
}

func (f *fakeDbg) CatchException(c string) error {
	f.catches = append(f.catches, c)

	return nil
}

func (f *fakeDbg) ClearCatches() int {
	f.catches = nil

	return 0
}

func (f *fakeDbg) Stopped() []cfdebug.Stop {
	return []cfdebug.Stop{{Thread: 7, Location: cfdebug.Location{Source: "/app/index.cfm", Line: 3}}}
}

func (f *fakeDbg) LocalPath(src string) string {
	if src == "/app/index.cfm" {
		return "/home/me/proj/index.cfm"
	}

	return ""
}

func (f *fakeDbg) Done() <-chan struct{} { return f.done }

// Detach ends the session, as the real debugger's does: Done is closed.
func (f *fakeDbg) Detach() {
	f.detached.Store(true)
	f.end()
}

// end closes done once, whether the server or the test ends the session.
func (f *fakeDbg) end() { f.ended.Do(func() { close(f.done) }) }

// client drives a Server over pipes.
type client struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Reader
	seq  int
	evts []map[string]any
	// wait is how long to wait for the adapter; the live tests set it longer.
	wait time.Duration
}

func (c *client) send(cmd string, args any) map[string]any {
	c.t.Helper()
	c.seq++

	data, err := json.Marshal(map[string]any{"seq": c.seq, "type": "request", "command": cmd, "arguments": args})
	if err != nil {
		c.t.Fatal(err)
	}

	if _, err := fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
		c.t.Fatal(err)
	}

	for {
		m := c.read()
		if m["type"] == "response" {
			return m
		}

		c.evts = append(c.evts, m)
	}
}

func (c *client) read() map[string]any {
	c.t.Helper()

	type res struct {
		m   map[string]any
		err error
	}

	ch := make(chan res, 1)

	go func() {
		b, err := readMessage(c.out)
		if err != nil {
			ch <- res{err: err}

			return
		}

		var m map[string]any

		ch <- res{m: m, err: json.Unmarshal(b, &m)}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			c.t.Fatal(r.err)
		}

		return r.m
	case <-time.After(cmpWait(c.wait)):
		c.t.Fatal("timed out waiting for the adapter")
	}

	return nil
}

// event waits for an event of a name.
func (c *client) event(name string) map[string]any {
	c.t.Helper()

	for i, e := range c.evts {
		if e["event"] == name {
			c.evts = append(c.evts[:i], c.evts[i+1:]...)

			b, _ := e["body"].(map[string]any)

			return b
		}
	}

	for {
		m := c.read()
		if m["event"] == name {
			b, _ := m["body"].(map[string]any)

			return b
		}

		c.evts = append(c.evts, m)
	}
}

func start(t *testing.T) (*client, *fakeDbg) {
	t.Helper()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	fake := &fakeDbg{done: make(chan struct{})}
	srv := New(outW)
	srv.attach = func(_ context.Context, _ string, o *cfdebug.Options) (debugger, error) {
		fake.onEvent, fake.opts = o.OnEvent, o

		return fake, nil
	}

	ran := make(chan struct{})

	go func() {
		defer close(ran)

		_ = srv.Run(inR)
		_ = outW.Close()
	}()

	// Run ends once its input closes, and closes what it opened then (a
	// CLIF_DAP_TRACE file): waited for, so the test's temporary directory is
	// removed after, which Windows refuses while the file is open.
	t.Cleanup(func() {
		_ = inW.Close()

		// What it writes as it ends (a terminated event) has to be read,
		// or a pipe nobody reads holds it there.
		go func() { _, _ = io.Copy(io.Discard, outR) }()

		select {
		case <-ran:
		case <-time.After(5 * time.Second):
			t.Error("the server did not end when its input closed")
		}
	})

	return &client{t: t, in: inW, out: bufio.NewReader(outR)}, fake
}

// arr and obj are checked type assertions for decoded JSON.
func arr(t *testing.T, v any) []any {
	t.Helper()

	a, isArr := v.([]any)
	if !isArr {
		t.Fatalf("not an array: %v", v)
	}

	return a
}

func obj(t *testing.T, v any) map[string]any {
	t.Helper()

	m, isObj := v.(map[string]any)
	if !isObj {
		t.Fatalf("not an object: %v", v)
	}

	return m
}

func failed(m map[string]any) bool { return m["success"] == nil || m["success"] == any(false) }

func body(m map[string]any) map[string]any {
	b, _ := m["body"].(map[string]any)

	return b
}

func ok(t *testing.T, m map[string]any) {
	t.Helper()

	if failed(m) {
		t.Fatalf("request failed: %v", m["message"])
	}
}

func TestSessionFlow(t *testing.T) {
	c, fake := start(t)

	caps := body(c.send("initialize", map[string]any{"adapterID": "clif"}))
	if caps["supportsConditionalBreakpoints"] != any(true) || caps["supportsSetVariable"] != any(true) {
		t.Fatalf("capabilities: %v", caps)
	}

	if m := c.send("setBreakpoints", map[string]any{}); !failed(m) {
		t.Fatal("setBreakpoints before attach should fail")
	}

	ok(t, c.send("attach", map[string]any{
		"port": 5005, "pathMappings": []map[string]string{{"remoteRoot": "/app", "localRoot": "/home/me/proj"}},
	}))
	c.event("initialized")

	// Local paths reach the session as the server's.
	r := c.send("setBreakpoints", map[string]any{
		"source":      map[string]any{"path": "/home/me/proj/index.cfm"},
		"breakpoints": []map[string]any{{"line": 3}, {"line": 9, "condition": "bad"}},
	})
	ok(t, r)

	bps := arr(t, body(r)["breakpoints"])
	if len(bps) != 2 || obj(t, bps[0])["verified"] != any(true) || obj(t, bps[1])["verified"] != any(false) {
		t.Fatalf("breakpoints: %v", bps)
	}

	if fake.bps[0].File != "/app/index.cfm" {
		t.Fatalf("remote path = %q", fake.bps[0].File)
	}

	// Setting the file's breakpoints again replaces the old ones.
	ok(t, c.send("setBreakpoints", map[string]any{
		"source": map[string]any{"path": "/home/me/proj/index.cfm"}, "breakpoints": []map[string]any{{"line": 4}},
	}))

	if len(fake.deleted) != 1 || fake.deleted[0] != 1 {
		t.Fatalf("deleted = %v", fake.deleted)
	}

	ok(t, c.send("setExceptionBreakpoints", map[string]any{
		"filters": []string{"custom"}, "filterOptions": []map[string]any{{"filterId": "class", "condition": "java.lang.Foo"}},
	}))

	if len(fake.catches) != 2 || fake.catches[1] != "java.lang.Foo" {
		t.Fatalf("catches = %v", fake.catches)
	}

	ok(t, c.send("configurationDone", nil))

	go fake.onEvent(cfdebug.Event{Kind: cfdebug.EventStopped, Stop: &cfdebug.Stop{
		Thread: 7, ThreadName: "req", Reason: "breakpoint", Breakpoint: 2,
	}})

	st := c.event("stopped")
	if st["reason"] != "breakpoint" || st["threadId"] != any(float64(7)) {
		t.Fatalf("stopped: %v", st)
	}

	th := arr(t, body(c.send("threads", nil))["threads"])
	if len(th) != 2 {
		t.Fatalf("the stopped and the running threads are listed, not the idle: %v", th)
	}

	ok(t, c.send("pause", map[string]any{"threadId": 9}))

	if len(fake.paused) != 1 || fake.paused[0] != 9 {
		t.Fatalf("paused = %v", fake.paused)
	}

	frames := arr(t, body(c.send("stackTrace", map[string]any{"threadId": 7}))["stackFrames"])
	f0 := obj(t, frames[0])

	if f0["line"] != any(float64(3)) || obj(t, f0["source"])["path"] != "/home/me/proj/index.cfm" {
		t.Fatalf("frame 0: %v", f0)
	}

	if len(frames) != 1 {
		t.Fatalf("Java frames are hidden unless javaFrames is set: %v", frames)
	}

	scopes := arr(t, body(c.send("scopes", map[string]any{"frameId": f0["id"]}))["scopes"])

	var varsRef any

	for _, s := range scopes {
		if obj(t, s)["name"] == "variables" {
			varsRef = obj(t, s)["variablesReference"]
		}
	}

	vars := arr(t, body(c.send("variables", map[string]any{"variablesReference": varsRef}))["variables"])
	if len(vars) != 2 {
		t.Fatalf("variables: %v", vars)
	}

	sv := obj(t, vars[1])
	if sv["evaluateName"] != "VARIABLES.s" || sv["variablesReference"] == any(float64(0)) {
		t.Fatalf("struct variable: %v", sv)
	}

	inner := arr(t, body(c.send("variables", map[string]any{"variablesReference": sv["variablesReference"]}))["variables"])
	if len(inner) != 1 {
		t.Fatalf("inner: %v", inner)
	}

	// A scope the frame lacks is empty, not an error.
	for _, s := range scopes {
		if obj(t, s)["name"] == "session" {
			ok(t, c.send("variables", map[string]any{"variablesReference": obj(t, s)["variablesReference"]}))
		}
	}

	ok(t, c.send("setVariable", map[string]any{"variablesReference": sv["variablesReference"], "name": "k", "value": "w"}))

	if len(fake.sets) != 1 || fake.sets[0] != "VARIABLES.s.k=w" {
		t.Fatalf("sets = %v", fake.sets)
	}

	ev := body(c.send("evaluate", map[string]any{"expression": "x + 1", "frameId": f0["id"], "context": "repl"}))
	if ev["result"] != "42" {
		t.Fatalf("evaluate: %v", ev)
	}

	ok(t, c.send("next", map[string]any{"threadId": 7}))
	ok(t, c.send("stepIn", map[string]any{"threadId": 7}))
	ok(t, c.send("stepOut", map[string]any{"threadId": 7}))

	if len(fake.steps) != 3 || fake.steps[0] != cfdebug.StepOver || fake.steps[1] != cfdebug.StepInto || fake.steps[2] != cfdebug.StepOut {
		t.Fatalf("steps = %v", fake.steps)
	}

	// Resuming made the thread's ids stale.
	if m := c.send("variables", map[string]any{"variablesReference": varsRef}); !failed(m) {
		t.Fatal("a stale reference should fail")
	}

	ok(t, c.send("disconnect", nil))

	if !fake.detached.Load() {
		// Run detaches as it returns; give it a moment.
		time.Sleep(100 * time.Millisecond)
	}

	if !fake.detached.Load() {
		t.Fatal("disconnect should detach")
	}
}

func TestPendingBreakpointResolves(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{}))
	c.event("initialized")

	r := c.send("setBreakpoints", map[string]any{
		"source": map[string]any{"path": "/x/later.cfm"}, "breakpoints": []map[string]any{{"line": 2}},
	})
	if obj(t, arr(t, body(r)["breakpoints"])[0])["verified"] != any(false) {
		t.Fatal("a template not yet compiled is unverified")
	}

	go fake.onEvent(cfdebug.Event{
		Kind: cfdebug.EventBreakpointResolved, Message: "Breakpoint 1 resolved",
		Breakpoint: &cfdebug.BreakpointInfo{ID: 1, Line: 2, ActualLine: 2, Sources: []string{"/x/later.cfm"}},
	})

	ev := c.event("breakpoint")
	if obj(t, ev["breakpoint"])["verified"] != any(true) {
		t.Fatalf("breakpoint event: %v", ev)
	}
}

func TestTerminatedWhenTheServerGoes(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{}))
	c.event("initialized")
	fake.end()
	c.event("terminated")
}

func TestLaunchIsRefused(t *testing.T) {
	c, _ := start(t)

	if m := c.send("launch", map[string]any{}); !failed(m) {
		t.Fatal("launch should fail: there is nothing to launch")
	}
}

func TestToRemote(t *testing.T) {
	s := New(io.Discard)
	s.maps = []cfdebug.PathMap{{Remote: "/app", Local: "/home/me/proj"}}
	s.roots = []string{"/home/me/other"}

	for in, want := range map[string]string{
		"/home/me/proj/a/b.cfm": "/app/a/b.cfm",
		"/home/me/Proj/a.cfm":   "/app/a.cfm",
		"/home/me/other/c.cfm":  "c.cfm",
		"/elsewhere/d.cfm":      "/elsewhere/d.cfm",
	} {
		if got := s.toRemote(in); got != want {
			t.Errorf("toRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEngineReachesTheSession(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{"cfmlEngine": "lucee"}))

	if fake.opts.Engine != cfdebug.EngineLucee {
		t.Fatalf("attach engine = %q: the request's cfmlEngine should reach cfdebug.Attach, which refuses it", fake.opts.Engine)
	}
}

func TestDeclaredEngineIsTheDefault(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	var got cfdebug.Engine

	srv := New(outW)
	srv.engine = cfdebug.EngineAdobe
	srv.attach = func(_ context.Context, _ string, o *cfdebug.Options) (debugger, error) {
		got = o.Engine

		return &fakeDbg{done: make(chan struct{})}, nil
	}

	go func() { _ = srv.Run(inR) }()

	t.Cleanup(func() { _ = inW.Close() })

	c := &client{t: t, in: inW, out: bufio.NewReader(outR)}
	ok(t, c.send("attach", map[string]any{}))

	if got != cfdebug.EngineAdobe {
		t.Fatalf("engine = %q, want the project's", got)
	}
}

func TestLuceeSpellingsOfAttachAreAccepted(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{
		"hostName": "cf.test", "secret": "x",
		"pathTransforms": []map[string]string{{"idePrefix": "/home/me/proj", "serverPrefix": "/app"}},
	}))

	if len(fake.opts.PathMaps) != 1 || fake.opts.PathMaps[0].Remote != "/app" || fake.opts.PathMaps[0].Local != "/home/me/proj" {
		t.Fatalf("path maps = %+v", fake.opts.PathMaps)
	}
}

// An editor's Pause names the thread it knows; for a request that began after
// the last stop that is none, or a stale one, and the running request is
// paused all the same.
func TestPauseWithoutAKnownThreadPausesTheRunningRequests(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")
	ok(t, c.send("configurationDone", nil))

	ok(t, c.send("pause", map[string]any{}))

	if len(fake.paused) != 1 || fake.paused[0] != 9 {
		t.Fatalf("paused = %v", fake.paused)
	}
}

func TestTraceRecordsBothDirectionsAndHidesSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.log")
	t.Setenv("CLIF_DAP_TRACE", path)

	c, _ := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{"port": 5005, "secret": "hunter2"}))

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	got := string(data)
	if !strings.Contains(got, " <- ") || !strings.Contains(got, " -> ") || !strings.Contains(got, `"command":"attach"`) {
		t.Fatalf("trace = %s", got)
	}

	if strings.Contains(got, "hunter2") || !strings.Contains(got, `"secret":"***"`) {
		t.Fatalf("secret not hidden: %s", got)
	}
}

func cmpWait(d time.Duration) time.Duration {
	if d == 0 {
		return 5 * time.Second
	}

	return d
}

func TestProjectPathMapsFollowTheAttachRequestsOwn(t *testing.T) {
	DefaultPathMaps = []cfdebug.PathMap{{Remote: "/app", Local: "/home/me/proj"}}

	t.Cleanup(func() { DefaultPathMaps = nil })

	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{
		"pathMappings": []map[string]any{{"remoteRoot": "/x", "localRoot": "/y"}},
	}))

	maps := fake.opts.PathMaps
	if len(maps) != 2 || maps[0].Remote != "/x" || maps[1].Remote != "/app" {
		t.Fatalf("maps = %+v", maps)
	}
}

func TestHitConditionsAndLogpointsReachTheDebugger(t *testing.T) {
	c, fake := start(t)

	caps := body(c.send("initialize", map[string]any{"adapterID": "clif"}))
	if caps["supportsHitConditionalBreakpoints"] != any(true) || caps["supportsLogPoints"] != any(true) {
		t.Fatalf("capabilities: %v", caps)
	}

	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")

	ok(t, c.send("setBreakpoints", map[string]any{
		"source": map[string]any{"path": "/app/index.cfm"},
		"breakpoints": []map[string]any{
			{"line": 3, "hitCondition": ">= 5"},
			{"line": 4, "logMessage": "total is {total}", "condition": "total gt 1"},
		},
	}))

	if len(fake.bps) != 2 || fake.bps[0].HitCondition != ">= 5" ||
		fake.bps[1].LogMessage != "total is {total}" || fake.bps[1].Condition != "total gt 1" {
		t.Fatalf("breakpoints = %+v", fake.bps)
	}
}

func (f *fakeDbg) ExceptionInfo(t cfdebug.ThreadID) (cfdebug.ExceptionDetails, error) {
	if t != 7 {
		return cfdebug.ExceptionDetails{}, errors.New("the thread is not stopped on an exception")
	}

	return cfdebug.ExceptionDetails{
		Type: "java.lang.IllegalStateException", Message: "boom", Stack: "at x.y(z:1)\n",
		Causes: []cfdebug.ExceptionDetails{{Type: "java.io.IOException", Message: "disk"}},
	}, nil
}

// VS Code asks for the threads now and then, and pauses the ones it knows. With
// no request running there are none, so a stand-in is listed to pause.
func TestIdleServerListsAThreadVSCodeCanPause(t *testing.T) {
	c, fake := start(t)

	c.send("initialize", nil)
	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")
	ok(t, c.send("configurationDone", nil))

	fake.idle = true

	th := arr(t, body(c.send("threads", nil))["threads"])
	if len(th) != 1 || obj(t, th[0])["id"] != any(float64(anyRequest)) {
		t.Fatalf("threads = %v, want the stand-in", th)
	}

	// A request begins; Pause names the stand-in, and the real thread is paused,
	// not the stand-in.
	fake.idle = false

	ok(t, c.send("pause", map[string]any{"threadId": anyRequest}))

	if len(fake.paused) != 1 || fake.paused[0] != 9 {
		t.Fatalf("paused = %v, want only the running request 9", fake.paused)
	}

	// The stand-in is never offered beside real threads.
	for _, x := range arr(t, body(c.send("threads", nil))["threads"]) {
		if obj(t, x)["id"] == any(float64(anyRequest)) {
			t.Errorf("the stand-in was listed with real threads")
		}
	}
}

func TestExceptionInfoRequest(t *testing.T) {
	c, _ := start(t)

	caps := body(c.send("initialize", nil))
	if caps["supportsExceptionInfoRequest"] != any(true) {
		t.Fatalf("capabilities: %v", caps)
	}

	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")
	ok(t, c.send("configurationDone", nil))

	b := body(c.send("exceptionInfo", map[string]any{"threadId": 7}))

	d := obj(t, b["details"])
	if b["exceptionId"] != "java.lang.IllegalStateException" || b["description"] != "boom" ||
		d["typeName"] != "IllegalStateException" || d["stackTrace"] != "at x.y(z:1)\n" {
		t.Fatalf("exceptionInfo = %v", b)
	}

	inner := arr(t, d["innerException"])
	if len(inner) != 1 || obj(t, inner[0])["fullTypeName"] != "java.io.IOException" {
		t.Errorf("inner = %v", inner)
	}

	if m := c.send("exceptionInfo", map[string]any{"threadId": 3}); !failed(m) {
		t.Error("exceptionInfo for a thread that is not on an exception succeeded")
	}
}

func (f *fakeDbg) SetFunctionBreakpoint(name string, o cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if name == "bad name" {
		return cfdebug.BreakpointInfo{}, errors.New("bad function")
	}

	bi := cfdebug.BreakpointInfo{
		ID: len(f.bps) + 1, File: "/app/User.cfc", Line: 12, ActualLine: 12, Condition: o.Condition,
		HitCondition: o.HitCondition, Function: name, Sources: []string{"/app/User.cfc"},
	}
	f.bps = append(f.bps, bi)

	return bi, nil
}

func TestFunctionBreakpointsReplaceEachOther(t *testing.T) {
	c, fake := start(t)

	caps := body(c.send("initialize", nil))
	if caps["supportsFunctionBreakpoints"] != any(true) {
		t.Fatalf("capabilities: %v", caps)
	}

	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")

	r := c.send("setFunctionBreakpoints", map[string]any{"breakpoints": []map[string]any{
		{"name": "User.getName", "hitCondition": "2"}, {"name": "bad name"},
	}})
	ok(t, r)

	bps := arr(t, body(r)["breakpoints"])
	if len(bps) != 2 || obj(t, bps[0])["verified"] != any(true) || obj(t, bps[0])["line"] != any(float64(12)) ||
		obj(t, bps[1])["verified"] != any(false) {
		t.Fatalf("breakpoints: %v", bps)
	}

	if len(fake.bps) != 1 || fake.bps[0].Function != "User.getName" || fake.bps[0].HitCondition != "2" {
		t.Fatalf("fake breakpoints = %+v", fake.bps)
	}

	ok(t, c.send("setFunctionBreakpoints", map[string]any{"breakpoints": []map[string]any{}}))

	if len(fake.deleted) != 1 || fake.deleted[0] != 1 {
		t.Fatalf("deleted = %v, want the earlier function breakpoint", fake.deleted)
	}
}

func (f *fakeDbg) SetWatch(t cfdebug.ThreadID, frame int, expr string, o cfdebug.BreakpointOptions) (cfdebug.WatchInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if expr == "variables" {
		return cfdebug.WatchInfo{}, errors.New("not a key")
	}

	f.watched = append(f.watched, fmt.Sprintf("%d/%d/%s/%s", t, frame, expr, o.Condition))

	return cfdebug.WatchInfo{ID: 40 + len(f.watched), Expr: expr}, nil
}

func (f *fakeDbg) DeleteWatch(id int) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.unwatched = append(f.unwatched, id)

	return 1
}

func TestDataBreakpoints(t *testing.T) {
	c, fake := start(t)

	caps := body(c.send("initialize", nil))
	if caps["supportsDataBreakpoints"] != any(true) {
		t.Fatalf("capabilities: %v", caps)
	}

	ok(t, c.send("attach", map[string]any{"port": 5005}))
	c.event("initialized")
	ok(t, c.send("configurationDone", nil))

	go fake.onEvent(cfdebug.Event{Kind: cfdebug.EventStopped, Stop: &cfdebug.Stop{Thread: 7, ThreadName: "req", Reason: "breakpoint"}})

	c.event("stopped")

	frames := arr(t, body(c.send("stackTrace", map[string]any{"threadId": 7}))["stackFrames"])
	scopes := arr(t, body(c.send("scopes", map[string]any{"frameId": obj(t, frames[0])["id"]}))["scopes"])

	var ref any

	for _, sc := range scopes {
		if obj(t, sc)["name"] == "variables" {
			ref = obj(t, sc)["variablesReference"]
		}
	}

	info := body(c.send("dataBreakpointInfo", map[string]any{"variablesReference": ref, "name": "total"}))
	if info["dataId"] != "7:0:VARIABLES.total" || info["description"] != "VARIABLES.total" {
		t.Fatalf("dataBreakpointInfo = %v", info)
	}

	if len(arr(t, info["accessTypes"])) != 1 {
		t.Errorf("access types = %v", info["accessTypes"])
	}

	if no := body(c.send("dataBreakpointInfo", map[string]any{"name": "x"})); no["dataId"] != nil {
		t.Errorf("a variable with no container was watchable: %v", no)
	}

	r := c.send("setDataBreakpoints", map[string]any{"breakpoints": []map[string]any{
		{"dataId": info["dataId"], "condition": "total gt 1"}, {"dataId": "7:0:variables"}, {"dataId": "junk"},
	}})
	ok(t, r)

	bps := arr(t, body(r)["breakpoints"])
	if len(bps) != 3 || obj(t, bps[0])["verified"] != any(true) || obj(t, bps[1])["verified"] != any(false) || obj(t, bps[2])["verified"] != any(false) {
		t.Fatalf("breakpoints = %v", bps)
	}

	if len(fake.watched) != 1 || fake.watched[0] != "7/0/VARIABLES.total/total gt 1" {
		t.Fatalf("watched = %v", fake.watched)
	}

	// Sending the same list again keeps the watch as it is, without setting it
	// again (its stop may be gone).
	ok(t, c.send("setDataBreakpoints", map[string]any{"breakpoints": []map[string]any{
		{"dataId": info["dataId"], "condition": "total gt 1"},
	}}))

	if len(fake.watched) != 1 || len(fake.unwatched) != 0 {
		t.Fatalf("watched = %v, unwatched = %v", fake.watched, fake.unwatched)
	}

	// An empty list removes it.
	ok(t, c.send("setDataBreakpoints", map[string]any{"breakpoints": []map[string]any{}}))

	if len(fake.unwatched) != 1 || fake.unwatched[0] != 41 {
		t.Fatalf("unwatched = %v", fake.unwatched)
	}

	go fake.onEvent(cfdebug.Event{Kind: cfdebug.EventStopped, Stop: &cfdebug.Stop{
		Thread: 7, ThreadName: "req", Reason: "data breakpoint", Breakpoint: 41, Detail: "total changed from 0 to 1",
	}})

	st := c.event("stopped")
	if st["reason"] != "data breakpoint" || st["text"] != "total changed from 0 to 1" {
		t.Fatalf("stopped = %v", st)
	}
}

// A panic in one request is that request's error: it ended the adapter, and
// the editor's debug session with it.
func TestAPanickingRequestIsAnsweredWithAnError(t *testing.T) {
	c, fake := start(t)
	fake.broken = true

	ok(t, c.send("attach", map[string]any{}))
	c.event("initialized")

	if m := c.send("threads", nil); !failed(m) || !strings.Contains(fmt.Sprint(m["message"]), "boom") {
		t.Errorf("threads answered %v, want an error naming the panic", m)
	}

	ok(t, c.send("configurationDone", nil))
}
