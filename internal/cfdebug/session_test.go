package cfdebug

import (
	"bufio"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests here run a real JVM: the classes in testdata/java play the
// classes ColdFusion would compile testdata/www's templates to. They are
// compiled with line numbers and no local variable table, as ColdFusion's
// are, and their SourceFile is rewritten to the template's path on the
// "server", as ColdFusion records it. They skip where no JDK is installed.

const serverRoot = "/srv/www"

func fixtureDir(sub ...string) string {
	return filepath.Join(append([]string{"testdata"}, sub...)...)
}

// compileFixture builds the fake compiled templates into a temporary directory.
func compileFixture(t *testing.T) string {
	t.Helper()

	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("no javac on PATH")
	}

	if _, err := exec.LookPath("java"); err != nil {
		t.Skip("no java on PATH")
	}

	out := t.TempDir()
	srcs, _ := filepath.Glob(fixtureDir("java", "*.java"))

	cmd := exec.CommandContext(t.Context(), javac, append([]string{"-g:source,lines", "-d", out}, srcs...)...)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, msg)
	}

	for class, src := range map[string]string{
		"cfindex2ecfm1234567":              serverRoot + "/index.cfm",
		"cfutils2ecfm7654321":              serverRoot + "/lib/utils.cfm",
		"cfwidget2ecfc1111111$funcGETNAME": serverRoot + "/models/Widget.cfc",
	} {
		path := filepath.Join(out, class+".class")

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		data, err = rewriteUTF8(data, class+".java", src)
		if err != nil {
			t.Fatalf("%s: %v", class, err)
		}

		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return out
}

// rewriteUTF8 replaces one CONSTANT_Utf8 entry in a class file's constant
// pool, which is where its SourceFile attribute's text lives.
func rewriteUTF8(class []byte, from, to string) ([]byte, error) {
	if len(class) < 10 || binary.BigEndian.Uint32(class) != 0xCAFEBABE {
		return nil, errors.New("not a class file")
	}

	count := int(binary.BigEndian.Uint16(class[8:]))
	p := 10

	for i := 1; i < count; i++ {
		if p >= len(class) {
			return nil, errors.New("truncated constant pool")
		}

		tag := class[p]

		switch tag {
		case 1: // Utf8
			n := int(binary.BigEndian.Uint16(class[p+1:]))
			if string(class[p+3:p+3+n]) == from {
				out := append([]byte{}, class[:p+1]...)
				out = binary.BigEndian.AppendUint16(out, uint16(len(to)))
				out = append(out, to...)

				return append(out, class[p+3+n:]...), nil
			}

			p += 3 + n
		case 5, 6: // Long, Double take two slots
			p += 9
			i++
		case 7, 8, 16, 19, 20:
			p += 3
		case 15:
			p += 4
		case 3, 4, 9, 10, 11, 12, 17, 18:
			p += 5
		default:
			return nil, errors.New("unknown constant pool tag")
		}
	}

	return nil, errors.New(from + " not in the constant pool")
}

// startServer runs the fixture under JDWP, suspended until a debugger
// attaches, and returns the addresses it listens on: one now, and another
// each time a debugger detaches, since the agent then listens afresh (on a
// new port, as the test asks for any free one).
func startServer(t *testing.T, classes string) <-chan string {
	t.Helper()

	addrs, serve := startHeldServer(t, classes)
	serve()

	return addrs
}

// startHeldServer is startServer, but the fixture serves no request until serve
// is called. It resumes as soon as a debugger attaches, so on a slow machine
// requests went by before a test had set its breakpoint, and one that names the
// request it stops on failed.
func startHeldServer(t *testing.T, classes string) (addresses <-chan string, serve func()) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "java",
		"-agentlib:jdwp=transport=dt_socket,server=y,suspend=y,address=127.0.0.1:0",
		"-cp", classes, "cfindex2ecfm1234567")
	cmd.Stderr = os.Stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	// The fixture waits for its input to end.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	addrs := make(chan string, 8)

	go func() {
		re := regexp.MustCompile(`address: (?:[\d.]+:)?(\d+)`)

		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := re.FindStringSubmatch(sc.Text()); m != nil {
				addrs <- "127.0.0.1:" + m[1]
			}
		}
	}()

	return addrs, sync.OnceFunc(func() { _ = stdin.Close() })
}

func nextAddr(t *testing.T, addrs <-chan string) string {
	t.Helper()

	select {
	case a := <-addrs:
		return a
	case <-time.After(30 * time.Second):
		t.Fatal("the JVM never reported a JDWP address")
	}

	return ""
}

type harness struct {
	t      *testing.T
	s      *Session
	events chan Event
	// serve lets the fixture start on its requests. Waiting for an event calls
	// it, so the breakpoints a test sets first see every request.
	serve func()
}

func attach(t *testing.T) *harness {
	t.Helper()

	addrs, serve := startHeldServer(t, compileFixture(t))
	addr := nextAddr(t, addrs)
	h := &harness{t: t, events: make(chan Event, 256), serve: serve}

	s, err := Attach(t.Context(), addr, &Options{
		OnEvent:  func(e Event) { h.events <- e },
		PathMaps: []PathMap{{Remote: serverRoot, Local: fixtureDir("www")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Detach)
	h.s = s

	return h
}

func (h *harness) waitStop() *Stop {
	h.t.Helper()
	h.serve()

	deadline := time.After(30 * time.Second)

	for {
		select {
		case e := <-h.events:
			if e.Kind == EventExited {
				h.t.Fatalf("session ended: %s", e.Message)
			}

			if e.Kind == EventStopped {
				return e.Stop
			}
		case <-deadline:
			h.t.Fatal("no stop within 30s")
		}
	}
}

func (h *harness) eval(expr string) string {
	h.t.Helper()

	v, err := h.s.Evaluate(0, 0, expr)
	if err != nil {
		h.t.Fatalf("evaluate %s: %v", expr, err)
	}

	return v.Value
}

func (h *harness) breakAt(file string, line int, cond string) {
	h.t.Helper()

	if _, err := h.s.SetBreakpoint(file, line, cond); err != nil {
		h.t.Fatal(err)
	}
}

func wantAt(t *testing.T, st *Stop, file string, line int) {
	t.Helper()

	if !SourceMatches(st.Location.Source, file) || st.Location.Line != line || !st.Location.CFML {
		t.Fatalf("stopped at %+v, want %s:%d", st.Location, file, line)
	}
}

// TestBreakpointsResolveAndScopesRead sets a breakpoint before its template
// is loaded, then reads scopes and struct and array members at the stop.
func TestBreakpointsResolveAndScopesRead(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 19, "")

	st := h.waitStop()
	wantAt(t, st, "index.cfm", 19)

	if st.Reason != "breakpoint" || st.Breakpoint != 1 {
		t.Errorf("stop = %+v, want breakpoint 1", st)
	}

	for expr, want := range map[string]string{
		"greeting":            `"hello"`,
		"VARIABLES.Greeting":  `"hello"`,
		"user.name":           `"Ada"`,
		"user.roles[2]":       `"dev"`,
		`user["roles"]`:       "array [2]",
		"url.id":              `"1"`,
		"cgi.script_name":     `"/index.cfm"`,
		"variables":           "struct [2 keys]",
		"variables.user.name": `"Ada"`,
	} {
		if got := h.eval(expr); got != want {
			t.Errorf("%s = %s, want %s", expr, got, want)
		}
	}

	if _, err := h.s.Evaluate(0, 0, "nosuchvar"); err == nil {
		t.Error("an undefined variable evaluated")
	}

	if _, err := h.s.Scope(0, 0, "SESSION"); err == nil {
		t.Error("a scope the page context lacks was read")
	}

	v, err := h.s.Evaluate(0, 0, "user")
	if err != nil {
		t.Fatal(err)
	}

	dump, err := h.s.Dump(0, &v, 3)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`NAME = "Ada"`, "ROLES = array [2]", `[1] = "admin"`} {
		if !strings.Contains(dump, want) {
			t.Errorf("dump lacks %q:\n%s", want, dump)
		}
	}
}

// TestSteppingStaysInCFML steps over lines, into an included template and
// out again, and reads the include's scopes from a static frame.
func TestSteppingStaysInCFML(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 18, "")
	wantAt(t, h.waitStop(), "index.cfm", 18)

	if err := h.s.Step(0, StepOver); err != nil {
		t.Fatal(err)
	}

	wantAt(t, h.waitStop(), "index.cfm", 19)

	h.s.DeleteBreakpoint(0)
	h.breakAt("/srv/www/index.cfm", 23, "")

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	wantAt(t, h.waitStop(), "index.cfm", 23)

	if err := h.s.Step(0, StepInto); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "lib/utils.cfm", 7)

	frames, err := h.s.Frames(st.Thread)
	if err != nil {
		t.Fatal(err)
	}

	if len(frames) < 2 || !SourceMatches(frames[1].Location.Source, "index.cfm") || frames[1].Location.Line != 23 {
		t.Fatalf("frames = %+v, want utils.cfm called from index.cfm:23", frames)
	}

	if err := h.s.Step(0, StepOver); err != nil {
		t.Fatal(err)
	}

	wantAt(t, h.waitStop(), "lib/utils.cfm", 8)

	if err := h.s.Step(0, StepOver); err != nil {
		t.Fatal(err)
	}

	wantAt(t, h.waitStop(), "lib/utils.cfm", 9)

	if got := h.eval("shout"); got != `"HELLO"` {
		t.Errorf("shout = %s in the include", got)
	}

	if err := h.s.Step(0, StepOut); err != nil {
		t.Fatal(err)
	}

	if st := h.waitStop(); !SourceMatches(st.Location.Source, "index.cfm") || st.Location.Line < 23 {
		t.Fatalf("step out stopped at %+v, want back in index.cfm", st.Location)
	}
}

// TestConditionsAndAssignment holds a breakpoint until its condition is
// true, then changes a variable the page goes on to use.
func TestConditionsAndAssignment(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 17, "url.id gte 3")

	st := h.waitStop()
	wantAt(t, st, "index.cfm", 17)

	if got := h.eval("url.id"); got != `"3"` {
		t.Fatalf("stopped with url.id = %s, want the first request the condition holds for, 3", got)
	}

	if st.ConditionError != "" {
		t.Errorf("condition error: %s", st.ConditionError)
	}

	h.s.DeleteBreakpoint(0)
	h.breakAt("index.cfm", 24, "")

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	wantAt(t, h.waitStop(), "index.cfm", 24)

	if err := h.s.SetValue(0, 0, "greeting", "bye"); err != nil {
		t.Fatal(err)
	}

	if err := h.s.SetValue(0, 0, "user.roles[1]", "root"); err != nil {
		t.Fatal(err)
	}

	if got := h.eval("variables.greeting") + " " + h.eval("user.roles[1]"); got != `"bye" "root"` {
		t.Errorf("after set: %s", got)
	}

	if bps := h.s.Breakpoints(); len(bps) != 1 || bps[0].Hits != 1 || len(bps[0].Sources) != 1 {
		t.Errorf("breakpoints = %+v", bps)
	}
}

// TestExceptionCatchpoint stops where a Java exception is thrown, in the
// template that threw it.
func TestExceptionCatchpoint(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 16, "")
	h.waitStop()

	if err := h.s.CatchException("java.lang.IllegalStateException"); err != nil {
		t.Fatal(err)
	}

	h.s.DeleteBreakpoint(0)

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "lib/utils.cfm", 10)

	if st.Reason != "exception" || !strings.Contains(st.Exception, "IllegalStateException: boom 5") {
		t.Errorf("stop = %+v", st)
	}

	if n := h.s.ClearCatches(); n != 1 {
		t.Errorf("cleared %d catchpoints", n)
	}
}

// TestDetachResumesTheServer leaves a thread stopped and detaches: the
// server must run on, and a new session must find it running.
func TestDetachResumesTheServer(t *testing.T) {
	addrs := startServer(t, compileFixture(t))
	events := make(chan Event, 64)

	s, err := Attach(t.Context(), nextAddr(t, addrs), &Options{OnEvent: func(e Event) { events <- e }})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.SetBreakpoint("index.cfm", 17, ""); err != nil {
		t.Fatal(err)
	}

	h := &harness{t: t, s: s, events: events, serve: func() {}}
	h.waitStop()
	s.Detach()

	again := &harness{t: t, events: make(chan Event, 64), serve: func() {}}

	s2, err := Attach(t.Context(), nextAddr(t, addrs), &Options{OnEvent: func(e Event) { again.events <- e }})
	if err != nil {
		t.Fatal(err)
	}

	defer s2.Detach()

	// The fixture serves its requests on one thread, so this stop comes only
	// if detaching let the first session's stop go.
	again.s = s2
	again.breakAt("index.cfm", 18, "")
	wantAt(t, again.waitStop(), "index.cfm", 18)
}

// TestSetValueKeepsTypes sets values the way a CFML literal would hold them:
// a number is a Double, true a Boolean, and a quoted number stays a string.
func TestSetValueKeepsTypes(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 24, "")
	h.waitStop()

	for _, c := range []struct{ value, typ, shown string }{
		{"42", "java.lang.Double", "42"},
		{"-1.5", "java.lang.Double", "-1.5"},
		{"true", "java.lang.Boolean", "true"},
		{"FALSE", "java.lang.Boolean", "false"},
		{`"42"`, "string", `"42"`},
		{"'it''s'", "string", `"it's"`},
		{"hello", "string", `"hello"`},
		{"0x10", "string", `"0x10"`},
		{"1_000", "string", `"1_000"`},
		{"NaN", "string", `"NaN"`},
	} {
		if err := h.s.SetValue(0, 0, "probe", c.value); err != nil {
			t.Fatalf("set %s: %v", c.value, err)
		}

		v, err := h.s.Evaluate(0, 0, "variables.probe")
		if err != nil {
			t.Fatalf("evaluate after set %s: %v", c.value, err)
		}

		if v.Type != c.typ || v.Value != c.shown {
			t.Errorf("set %s: %s %s, want %s %s", c.value, v.Type, v.Value, c.typ, c.shown)
		}
	}

	// The same rule applies to an array element.
	if err := h.s.SetValue(0, 0, "user.roles[2]", "7"); err != nil {
		t.Fatal(err)
	}

	if v, err := h.s.Evaluate(0, 0, "user.roles[2]"); err != nil || v.Type != "java.lang.Double" || v.Value != "7" {
		t.Errorf("array element = %+v, %v", v, err)
	}
}
