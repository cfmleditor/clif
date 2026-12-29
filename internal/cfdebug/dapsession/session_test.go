package dapsession

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

// adapter is a scripted DAP server, like Lucee's debugger in shape.
type adapter struct {
	conn  net.Conn
	mu    sync.Mutex
	calls []string
	args  map[string]json.RawMessage
	// before runs ahead of the reply to a command, to put an event ahead of it.
	before map[string]func()
	// noStack makes stackTrace fail for the thread in it.
	noStack int
}

func (a *adapter) send(v map[string]any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	_, _ = fmt.Fprintf(a.conn, "Content-Length: %d\r\n\r\n%s", len(b), b)
}

func (a *adapter) event(name string, body any) {
	a.send(map[string]any{"type": "event", "event": name, "body": body})
}

func readFrame(br *bufio.Reader) ([]byte, error) {
	n := 0

	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}

		line = strings.TrimSpace(line)
		if line == "" {
			break
		}

		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			_, _ = fmt.Sscan(v, &n)
		}
	}

	buf := make([]byte, n)
	_, err := io.ReadFull(br, buf)

	return buf, err
}

func (a *adapter) called(cmd string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Contains(a.calls, cmd)
}

func (a *adapter) rawArgsOf(cmd string) json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.args[cmd]
}

func (a *adapter) argsOf(cmd string) map[string]any {
	a.mu.Lock()
	raw := a.args[cmd]
	a.mu.Unlock()

	var m map[string]any

	_ = json.Unmarshal(raw, &m)

	return m
}

func (a *adapter) serve() {
	br := bufio.NewReader(a.conn)

	for {
		data, err := readFrame(br)
		if err != nil {
			return
		}

		var r struct {
			Command   string          `json:"command"`
			Arguments json.RawMessage `json:"arguments"`
			Seq       int             `json:"seq"`
		}

		_ = json.Unmarshal(data, &r)

		a.mu.Lock()
		a.calls = append(a.calls, r.Command)
		a.args[r.Command] = r.Arguments
		hook := a.before[r.Command]
		failStack := false

		if r.Command == "stackTrace" {
			var sa struct {
				ThreadID int `json:"threadId"`
			}

			_ = json.Unmarshal(r.Arguments, &sa)
			failStack = a.noStack != 0 && sa.ThreadID == a.noStack
		}

		a.mu.Unlock()

		if hook != nil {
			hook()
		}

		if failStack {
			a.send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": false, "message": "no stack"})

			continue
		}

		ok := func(body any) {
			a.send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": true, "body": body})
		}

		switch r.Command {
		case "attach":
			a.event("initialized", nil)
			ok(nil)
		case "setBreakpoints":
			var args struct {
				Breakpoints []struct {
					Line int `json:"line"`
				} `json:"breakpoints"`
			}

			_ = json.Unmarshal(r.Arguments, &args)

			var bps []map[string]any
			for i, b := range args.Breakpoints {
				bps = append(bps, map[string]any{"id": 100 + i, "line": b.Line + 1, "verified": true})
			}

			ok(map[string]any{"breakpoints": bps})
		case "threads":
			ok(map[string]any{"threads": []map[string]any{{"id": 5, "name": "request-5"}}})
		case "stackTrace":
			ok(map[string]any{"stackFrames": []map[string]any{
				{"id": 11, "name": "onRequest", "line": 3, "source": map[string]any{"path": "/srv/app/index.cfm"}},
				{"id": 12, "name": "caller", "line": 9, "source": map[string]any{"path": "/srv/app/Application.cfc"}},
			}})
		case "scopes":
			ok(map[string]any{"scopes": []map[string]any{
				{"name": "Local", "variablesReference": 23}, {"name": "Variables", "variablesReference": 21}, {"name": "Url", "variablesReference": 22},
			}})
		case "variables":
			var args struct {
				Ref int `json:"variablesReference"`
			}

			_ = json.Unmarshal(r.Arguments, &args)

			switch args.Ref {
			case 21:
				ok(map[string]any{"variables": []map[string]any{
					{"name": "greeting", "value": `"hello"`, "type": "string"},
					{"name": "user", "value": "struct", "type": "struct", "variablesReference": 31, "namedVariables": 1},
				}})
			case 31:
				ok(map[string]any{"variables": []map[string]any{{"name": "name", "value": `"ann"`, "type": "string"}}})
			case 23:
				ok(map[string]any{"variables": []map[string]any{{"name": "count", "value": "1", "type": "number"}}})
			default:
				ok(map[string]any{"variables": []any{}})
			}
		case "evaluate":
			ok(map[string]any{"result": "42", "type": "number"})
		default:
			ok(nil)
		}
	}
}

func startAdapter(t *testing.T) (*adapter, string) {
	t.Helper()

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	a := &adapter{args: map[string]json.RawMessage{}}
	ready := make(chan struct{})

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}

		a.conn = c

		close(ready)
		a.serve()
	}()

	t.Cleanup(func() {
		select {
		case <-ready:
			_ = a.conn.Close()
		default:
		}
	})

	return a, ln.Addr().String()
}

type collector struct {
	mu     sync.Mutex
	events []cfdebug.Event
}

func (c *collector) on(e cfdebug.Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

func (c *collector) wait(t *testing.T, kind cfdebug.EventKind) cfdebug.Event {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i, e := range c.events {
			if e.Kind == kind {
				c.events = append(c.events[:i], c.events[i+1:]...)
				c.mu.Unlock()

				return e
			}
		}
		c.mu.Unlock()

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("no event of kind %d", kind)

	return cfdebug.Event{}
}

func attach(t *testing.T) (*Session, *adapter, *collector) {
	t.Helper()

	a, addr := startAdapter(t)
	col := &collector{}

	s, err := Attach(context.Background(), &Options{
		Addr: addr, Secret: "s3cret", OnEvent: col.on, Engine: cfdebug.EngineLucee,
		PathMaps: []cfdebug.PathMap{{Remote: "/srv/app", Local: "/home/me/app"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Detach)

	return s, a, col
}

func TestAttachHandshake(t *testing.T) {
	_, a, _ := attach(t)

	for _, c := range []string{"initialize", "attach", "configurationDone"} {
		if !a.called(c) {
			t.Errorf("%s was not sent", c)
		}
	}

	args := a.argsOf("attach")
	if args["secret"] != "s3cret" {
		t.Errorf("secret = %v", args["secret"])
	}

	ts, _ := args["pathTransforms"].([]any)
	if len(ts) != 1 {
		t.Fatalf("pathTransforms = %v", args["pathTransforms"])
	}

	first, _ := ts[0].(map[string]any)
	if first["idePrefix"] != "/home/me/app" || first["serverPrefix"] != "/srv/app" {
		t.Errorf("transform = %v", first)
	}
}

func TestBreakpointsAreResentPerFile(t *testing.T) {
	s, a, _ := attach(t)

	b1, err := s.SetBreakpoint("/home/me/app/index.cfm", 3, "")
	if err != nil {
		t.Fatal(err)
	}

	if b1.ActualLine != 4 || len(b1.Sources) != 1 {
		t.Fatalf("the adapter moved it to line 4 and verified it: %+v", b1)
	}

	b2, _ := s.SetBreakpoint("/home/me/app/index.cfm", 8, "x eq 1")

	if n := len(a.argsOf("setBreakpoints")["breakpoints"].([]any)); n != 2 { //nolint:forcetypeassert // the scripted adapter sends a list
		t.Fatalf("the file's whole set is sent each time, got %d", n)
	}

	if s.DeleteBreakpoint(b1.ID) != 1 || len(s.Breakpoints()) != 1 || s.Breakpoints()[0].ID != b2.ID {
		t.Fatalf("breakpoints = %+v", s.Breakpoints())
	}

	if n := len(a.argsOf("setBreakpoints")["breakpoints"].([]any)); n != 1 { //nolint:forcetypeassert // the scripted adapter sends a list
		t.Fatalf("deleting resends the rest, got %d", n)
	}
}

func TestStoppedEventBuildsAStop(t *testing.T) {
	s, a, col := attach(t)

	bp, _ := s.SetBreakpoint("/home/me/app/index.cfm", 3, "")

	a.event("stopped", map[string]any{"reason": "breakpoint", "threadId": 5, "hitBreakpointIds": []int{100}})

	e := col.wait(t, cfdebug.EventStopped)
	st := e.Stop

	if st.Thread != 5 || st.ThreadName != "request-5" || st.Reason != "breakpoint" || st.Breakpoint != bp.ID {
		t.Fatalf("stop = %+v", st)
	}

	if st.Location.Source != "/srv/app/index.cfm" || st.Location.Line != 3 || !st.Location.CFML {
		t.Fatalf("location = %+v", st.Location)
	}

	if len(s.Stopped()) != 1 {
		t.Fatal("the thread should be held")
	}

	fr, err := s.Frames(5)
	if err != nil || len(fr) != 2 || fr[1].Location.Line != 9 {
		t.Fatalf("frames = %+v, %v", fr, err)
	}
}

func TestValuesComeFromTheAdapter(t *testing.T) {
	s, a, col := attach(t)

	a.event("stopped", map[string]any{"reason": "step", "threadId": 5})
	col.wait(t, cfdebug.EventStopped)

	v, err := s.Scope(5, 0, "variables")
	if err != nil || v.Ref != 21 {
		t.Fatalf("scope = %+v, %v", v, err)
	}

	kids, _ := s.Children(5, v.Ref, 0)
	if len(kids) != 2 || kids[0].Name != "greeting" || kids[1].Ref != 31 || kids[1].Len != 1 {
		t.Fatalf("children = %+v", kids)
	}

	if _, err := s.Scope(5, 0, "session"); err == nil {
		t.Error("an absent scope is an error")
	}

	ev, err := s.Evaluate(5, 0, "1+41")
	if err != nil || ev.Value != "42" {
		t.Fatalf("evaluate = %+v, %v", ev, err)
	}

	text, _ := s.Dump(5, &v, 2)
	if !strings.Contains(text, `greeting = "hello"`) || !strings.Contains(text, `name = "ann"`) {
		t.Fatalf("dump:\n%s", text)
	}

	if err := s.SetValue(5, 0, "user.name", `"bob"`); err != nil {
		t.Fatal(err)
	}

	args := a.argsOf("setVariable")
	if args["name"] != "name" || args["variablesReference"] != float64(31) {
		t.Fatalf("setVariable = %v", args)
	}

	// An unscoped name is set where the function has it, else in variables.
	for name, ref := range map[string]float64{"count": 23, "fresh": 21} {
		if err := s.SetValue(5, 0, name, "2"); err != nil {
			t.Fatal(err)
		}

		if args := a.argsOf("setVariable"); args["variablesReference"] != ref {
			t.Errorf("%s was set in %v, want %v", name, args["variablesReference"], ref)
		}
	}
}

func TestSteppingAndContinuingReleaseTheThread(t *testing.T) {
	s, a, col := attach(t)

	a.event("stopped", map[string]any{"reason": "breakpoint", "threadId": 5})
	col.wait(t, cfdebug.EventStopped)

	if err := s.Step(0, cfdebug.StepOver); err != nil || !a.called("next") || len(s.Stopped()) != 0 {
		t.Fatalf("next: err=%v stopped=%d", err, len(s.Stopped()))
	}

	a.event("stopped", map[string]any{"reason": "step", "threadId": 5})
	col.wait(t, cfdebug.EventStopped)

	if s.ContinueAll() != 1 || !a.called("continue") {
		t.Fatal("continue all")
	}

	if err := s.Pause(0); err == nil {
		t.Error("pause needs a thread")
	}

	if err := s.Pause(5); err != nil || !a.called("pause") {
		t.Fatalf("pause: %v", err)
	}
}

func TestUnsupportedThingsSaySo(t *testing.T) {
	s, _, _ := attach(t)

	if _, err := s.Locals(5, 0); err == nil {
		t.Error("locals")
	}

	if err := s.CatchException("java.lang.Foo"); err == nil {
		t.Error("catch")
	}
}

func TestTerminatedEndsTheSession(t *testing.T) {
	s, a, col := attach(t)

	a.event("terminated", nil)
	col.wait(t, cfdebug.EventExited)

	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done should close")
	}
}

func TestSplitPath(t *testing.T) {
	got := strings.Join(splitPath("variables.a[1].b"), "|")
	if got != "variables|a|[1]|b" {
		t.Fatalf("splitPath = %s", got)
	}
}

// A quoted key was taken with its brackets and quotes, and split at a dot in it,
// so it could not be set.
func TestSplitPathReadsQuotedKeys(t *testing.T) {
	for in, want := range map[string]string{
		`form["first-name"]`:   "form|first-name",
		`x[ 'a.b' ].c[2]`:      "x|a.b|c|[2]",
		`x["say ""hi"""]["é"]`: `x|say "hi"|é`,
	} {
		if got := strings.Join(splitPath(in), "|"); got != want {
			t.Errorf("splitPath(%s) = %s, want %s", in, got, want)
		}
	}
}

// A file found from the working directory was sent by its relative path, which
// means nothing to the server.
func TestABreakpointsFileIsSentInFull(t *testing.T) {
	s, a, _ := attach(t)

	t.Chdir(t.TempDir())

	if err := os.WriteFile("page.cfm", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := s.SetBreakpoint("page.cfm", 1, ""); err != nil {
		t.Fatal(err)
	}

	src, isMap := a.argsOf("setBreakpoints")["source"].(map[string]any)
	if path, isText := src["path"].(string); !isMap || !isText || !filepath.IsAbs(path) {
		t.Errorf("source = %v, want a full path", src)
	}
}

func TestAttachFailsWithoutAnAdapter(t *testing.T) {
	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	_ = ln.Close()

	if _, err := Attach(context.Background(), &Options{Addr: addr, Timeout: time.Second}); err == nil || !strings.Contains(err.Error(), "cannot connect") {
		t.Fatalf("err = %v", err)
	}
}

// The adapter may report the next stop before it has finished answering the
// step; that stop must survive the step returning.
func TestAStopReportedBeforeTheStepReturnsSurvives(t *testing.T) {
	s, a, col := attach(t)

	a.event("stopped", map[string]any{"reason": "breakpoint", "threadId": 5})
	col.wait(t, cfdebug.EventStopped)

	a.mu.Lock()
	a.before = map[string]func(){"next": func() {
		a.event("stopped", map[string]any{"reason": "step", "threadId": 5})
		time.Sleep(200 * time.Millisecond) // the client handles it before the reply
	}}
	a.mu.Unlock()

	if err := s.Step(5, cfdebug.StepOver); err != nil {
		t.Fatal(err)
	}

	col.wait(t, cfdebug.EventStopped)

	if got := s.Stopped(); len(got) != 1 || got[0].Reason != "step" {
		t.Fatalf("stopped = %+v: the new stop was erased", got)
	}
}

func TestAStopWithAnUnreadableStackIsStillReported(t *testing.T) {
	s, a, col := attach(t)

	a.mu.Lock()
	a.noStack = 6
	a.mu.Unlock()

	a.event("stopped", map[string]any{"reason": "breakpoint", "threadId": 6})
	col.wait(t, cfdebug.EventStopped)

	if got := s.Stopped(); len(got) != 1 || got[0].Thread != 6 {
		t.Fatalf("stopped = %+v", got)
	}
}

func TestSetValuesAreSentAsCFMLLiterals(t *testing.T) {
	for in, want := range map[string]string{
		"changed": `"changed"`, "42": "42", "-1.5": "-1.5", "true": "true", `"already"`: `"already"`,
		"it's": `"it's"`, `say "hi"`: `"say ""hi"""`, "a #b# c": `"a ##b## c"`,
	} {
		if got := cfmlLiteral(in); got != want {
			t.Errorf("cfmlLiteral(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestClearingTheLastBreakpointSendsAnEmptyList(t *testing.T) {
	s, a, _ := attach(t)

	bp, err := s.SetBreakpoint("/home/me/app/index.cfm", 3, "")
	if err != nil {
		t.Fatal(err)
	}

	s.DeleteBreakpoint(bp.ID)

	raw := string(a.rawArgsOf("setBreakpoints"))
	if !strings.Contains(raw, `"breakpoints":[]`) {
		t.Fatalf("the last setBreakpoints = %s, want an empty list (not null)", raw)
	}
}

func TestAttachNilOptionsReturnsError(t *testing.T) {
	if _, err := Attach(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil options")
	}
}

// The adapter keeps the last list it is sent for a file, so one is sent, and
// answered, before the next is made: two breakpoints set at once could leave it
// with the older, shorter list.
func TestBreakpointsSetAtOnceAreSentInTurn(t *testing.T) {
	const file = "/home/me/app/index.cfm"

	s, a, _ := attach(t)

	var wg sync.WaitGroup

	s.bpSyncMu.Lock() // as while another list is sent

	for line := range 2 {
		wg.Go(func() {
			if _, err := s.SetBreakpoint(file, line+1, ""); err != nil {
				t.Error(err)
			}
		})
	}

	for deadline := time.Now().Add(5 * time.Second); len(s.Breakpoints()) < 2 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(20 * time.Millisecond)

	if a.called("setBreakpoints") {
		t.Error("a list was sent while another was on its way")
	}

	s.bpSyncMu.Unlock()
	wg.Wait()

	if last, _ := a.argsOf("setBreakpoints")["breakpoints"].([]any); len(last) != 2 {
		t.Errorf("the adapter was left with %d breakpoints, want 2", len(last))
	}
}
