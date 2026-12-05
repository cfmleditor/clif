package cfdap

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These tests drive the adapter against a real Adobe ColdFusion server, so what
// the fakes cannot show (the class scan, line tables, a thread's real state, a
// request that is blocked) is checked. They run only when told where the
// server is, so CI, which has none, skips them:
//
//	CLIF_TEST_JDWP    the server's JDWP address, e.g. localhost:5005
//	CLIF_TEST_URL     a URL under which the server serves testdata/livedebug,
//	                  e.g. http://localhost:8500/clifdbg
//	CLIF_TEST_REMOTE  where the server sees that directory, e.g. /app/clifdbg
//
// testdata/livedebug must be served by the server at that URL (mount or copy
// it). One debugger can attach to a JVM at a time, so detach other tools first.
// Run: go test ./internal/cfdap -run Live -v

type liveEnv struct {
	jdwp, url, remote, local string
}

func live(t *testing.T) liveEnv {
	t.Helper()

	e := liveEnv{
		jdwp:   os.Getenv("CLIF_TEST_JDWP"),
		url:    strings.TrimRight(os.Getenv("CLIF_TEST_URL"), "/"),
		remote: strings.TrimRight(os.Getenv("CLIF_TEST_REMOTE"), "/"),
	}

	if e.jdwp == "" || e.url == "" || e.remote == "" {
		t.Skip("set CLIF_TEST_JDWP, CLIF_TEST_URL and CLIF_TEST_REMOTE to run against a live ColdFusion")
	}

	local, err := filepath.Abs(filepath.Join("..", "..", "testdata", "livedebug"))
	if err != nil {
		t.Fatal(err)
	}

	e.local = local

	return e
}

// liveClient attaches a DAP client, through the real adapter, to the server.
func liveClient(t *testing.T, e liveEnv) *client {
	t.Helper()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := New(outW)

	ended := make(chan struct{})

	go func() {
		_ = srv.Run(inR)
		_ = outW.Close()

		close(ended)
	}()

	c := &client{t: t, in: inW, out: bufio.NewReader(outR), wait: 60 * time.Second}

	// A test that fails part-way must not leave a request stopped: closing the
	// client's input ends the session, and Run detaches on the way out. The
	// adapter's output is drained meanwhile, so it cannot block on a write.
	t.Cleanup(func() {
		_ = inW.Close()

		go func() { _, _ = io.Copy(io.Discard, c.out) }()

		// The JVM takes one debugger at a time: the next test attaches only
		// once this one has let go.
		select {
		case <-ended:
		case <-time.After(30 * time.Second):
			t.Error("the adapter did not detach")
		}
	})

	ok(t, c.send("initialize", map[string]any{"adapterID": "clif"}))

	host, port, err := net.SplitHostPort(e.jdwp)
	if err != nil {
		t.Fatalf("CLIF_TEST_JDWP must be host:port: %v", err)
	}

	portNum, _ := strconv.Atoi(port)

	attach := map[string]any{
		"host": host, "port": portNum,
		"pathMappings": []map[string]any{{"remoteRoot": e.remote, "localRoot": e.local}},
	}

	// The JVM lets go of the last debugger a moment after it closes (more, behind
	// a container's port forward), so a refusal right after a test is retried.
	var res map[string]any

	for range 20 {
		if res = c.send("attach", attach); !failed(res) {
			break
		}

		time.Sleep(500 * time.Millisecond)
	}

	ok(t, res)
	c.event("initialized")

	return c
}

// get starts a request in the background and returns what it answers.
func get(t *testing.T, url string) <-chan string {
	t.Helper()

	out := make(chan string, 1)

	go func() {
		client := http.Client{Timeout: 90 * time.Second}

		resp, err := client.Get(url) //nolint:noctx // a test's own request to the server under test
		if err != nil {
			out <- "ERROR " + err.Error()

			return
		}

		defer func() { _ = resp.Body.Close() }()

		b, _ := io.ReadAll(resp.Body)
		out <- strings.TrimSpace(string(b))
	}()

	return out
}

func answer(t *testing.T, ch <-chan string) string {
	t.Helper()

	select {
	case s := <-ch:
		return s
	case <-time.After(60 * time.Second):
		t.Fatal("the request never finished: a thread is still stopped")
	}

	return ""
}

func (c *client) breakAt(e liveEnv, file string, lines ...int) {
	c.t.Helper()

	bps := []map[string]any{}
	for _, l := range lines {
		bps = append(bps, map[string]any{"line": l})
	}

	ok(c.t, c.send("setBreakpoints", map[string]any{
		"source": map[string]any{"path": filepath.Join(e.local, file)}, "breakpoints": bps,
	}))
}

func (c *client) topFrame(thread float64) (frameID float64, line float64, name string) {
	c.t.Helper()

	frames := arr(c.t, body(c.send("stackTrace", map[string]any{"threadId": thread}))["stackFrames"])
	if len(frames) == 0 {
		c.t.Fatal("no frames")
	}

	f := obj(c.t, frames[0])

	id, _ := f["id"].(float64)
	ln, _ := f["line"].(float64)
	n, _ := f["name"].(string)

	return id, ln, n
}

func (c *client) variableNamed(frame float64, scope, name string) (string, float64) {
	c.t.Helper()

	scopes := arr(c.t, body(c.send("scopes", map[string]any{"frameId": frame}))["scopes"])
	for _, s := range scopes {
		so := obj(c.t, s)
		if so["name"] != scope {
			continue
		}

		ref := so["variablesReference"]
		vars := arr(c.t, body(c.send("variables", map[string]any{"variablesReference": ref}))["variables"])

		for _, v := range vars {
			vo := obj(c.t, v)
			if n, _ := vo["name"].(string); strings.EqualFold(n, name) {
				val, _ := vo["value"].(string)
				r, _ := ref.(float64)

				return val, r
			}
		}
	}

	c.t.Fatalf("no %s in scope %s", name, scope)

	return "", 0
}

func threadOf(t *testing.T, ev map[string]any) float64 {
	t.Helper()

	id, isNum := ev["threadId"].(float64)
	if !isNum {
		t.Fatalf("stopped without a thread: %v", ev)
	}

	return id
}

func TestLiveBreakpointInspectSetStepContinue(t *testing.T) {
	e := live(t)
	c := liveClient(t, e)

	c.breakAt(e, "index.cfm", 5)
	ok(t, c.send("configurationDone", nil))

	resp := get(t, e.url+"/index.cfm?id=5")

	st := c.event("stopped")
	if st["reason"] != "breakpoint" {
		t.Fatalf("stopped: %v", st)
	}

	th := threadOf(t, st)

	frame, line, name := c.topFrame(th)
	if line != 5 || name != "index.cfm" {
		t.Fatalf("top frame = %s:%v, want index.cfm:5", name, line)
	}

	// Values are read from the live request, not just the stack.
	if v, _ := c.variableNamed(frame, "variables", "greeting"); v != `"hello"` {
		t.Fatalf("greeting = %s", v)
	}

	ev := body(c.send("evaluate", map[string]any{"expression": "url.id", "frameId": frame, "context": "hover"}))
	if ev["result"] != `"5"` {
		t.Fatalf("url.id = %v", ev["result"])
	}

	// Set a value, and see it change the page.
	_, ref := c.variableNamed(frame, "variables", "greeting")
	_ = ref

	scopes := arr(t, body(c.send("scopes", map[string]any{"frameId": frame}))["scopes"])
	varsRef := obj(t, scopes[0])["variablesReference"]

	ok(t, c.send("setVariable", map[string]any{"variablesReference": varsRef, "name": "GREETING", "value": "changed"}))

	// Step over: the loop's next line is 4.
	ok(t, c.send("next", map[string]any{"threadId": th}))

	step := c.event("stopped")
	if step["reason"] != "step" {
		t.Fatalf("after next: %v", step)
	}

	if _, line, _ = c.topFrame(th); line != 4 {
		t.Fatalf("after next at line %v, want 4", line)
	}

	// Clear the breakpoint so the loop can finish, then continue.
	c.breakAt(e, "index.cfm")
	ok(t, c.send("continue", map[string]any{"threadId": th}))

	if got := answer(t, resp); got != "changed 5 6" {
		t.Fatalf("page = %q, want %q", got, "changed 5 6")
	}
}

func TestLivePauseNeedsNoThreadId(t *testing.T) {
	e := live(t)
	c := liveClient(t, e)

	ok(t, c.send("configurationDone", nil))

	resp := get(t, e.url+"/slow.cfm")

	time.Sleep(2 * time.Second)

	// An editor that began no request before its last stop knows no thread.
	ok(t, c.send("pause", map[string]any{}))

	st := c.event("stopped")
	if st["reason"] != "pause" {
		t.Fatalf("stopped: %v", st)
	}

	th := threadOf(t, st)

	frame, _, name := c.topFrame(th)
	if name != "slow.cfm" {
		t.Fatalf("paused in %s, want slow.cfm", name)
	}

	// The point of pausing as an event: the values can be read.
	if v, _ := c.variableNamed(frame, "variables", "a"); v == "" {
		t.Fatal("a has no value")
	}

	ok(t, c.send("continue", map[string]any{"threadId": th}))

	if got := answer(t, resp); !strings.HasPrefix(got, "done ") {
		t.Fatalf("page = %q", got)
	}
}

func TestLiveDisconnectReleasesAStoppedRequest(t *testing.T) {
	e := live(t)
	c := liveClient(t, e)

	c.breakAt(e, "index.cfm", 5)
	ok(t, c.send("configurationDone", nil))

	resp := get(t, e.url+"/index.cfm?id=1")

	c.event("stopped")

	// Leaving while stopped must not leave the visitor's request hanging.
	ok(t, c.send("disconnect", nil))

	if got := answer(t, resp); !strings.HasSuffix(got, " 1 6") {
		t.Fatalf("page = %q", got)
	}
}
