//go:build !wasip1

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

// stubDebugger answers only what a test gives it.
type stubDebugger struct {
	cfdebug.Debugger
	stops   []cfdebug.Stop
	deleted []int
	set     []string
	engine  cfdebug.Engine
}

func (d *stubDebugger) Stopped() []cfdebug.Stop { return d.stops }

func (d *stubDebugger) Engine() cfdebug.Engine { return d.engine }

func (d *stubDebugger) DeleteBreakpoint(id int) int {
	d.deleted = append(d.deleted, id)

	return 1
}

func (d *stubDebugger) SetValue(_ cfdebug.ThreadID, _ int, expr, value string) error {
	d.set = []string{expr, value}

	return nil
}

func (d *stubDebugger) Evaluate(cfdebug.ThreadID, int, string) (cfdebug.Variable, error) {
	return cfdebug.Variable{Name: "x", Value: "\"a\x1b[2Jb\nc\""}, nil
}

func (d *stubDebugger) SetBreakpointWith(file string, line int, _ cfdebug.BreakpointOptions) (cfdebug.BreakpointInfo, error) {
	return cfdebug.BreakpointInfo{ID: 1, File: file, Line: line, ActualLine: line, Sources: []string{file}}, nil
}

func TestTheDebugPrompt(t *testing.T) {
	var out strings.Builder

	d := &stubDebugger{engine: cfdebug.EngineLucee}
	r := &debugREPL{out: &out, s: d}

	// Lucee's debugger answers and sends no event: nothing was printed.
	r.exec("break a.cfm:3")

	if got := out.String(); got != "Breakpoint 1 at a.cfm:3\n" {
		t.Errorf("break printed %q", got)
	}

	// 0 means every one to the session, and is no breakpoint's number.
	r.exec("delete 0")

	if len(d.deleted) != 0 {
		t.Errorf("delete 0 removed %v", d.deleted)
	}

	r.exec(`set x["a=b"] = "c=d"`)

	if want := []string{`x["a=b"]`, `"c=d"`}; !slices.Equal(d.set, want) {
		t.Errorf("set %q, want %q", d.set, want)
	}

	// A value cannot send the terminal its own commands.
	out.Reset()
	r.exec("print x")

	if got, want := out.String(), "x = \"a\\x1b[2Jb\nc\"\n"; got != want {
		t.Errorf("print wrote %q, want %q", got, want)
	}
}

func TestTheDebugToolKeepsTheLatestEvents(t *testing.T) {
	d := &mcpDebug{stopSig: make(chan struct{}, 1)}

	for range maxNotes + 5 {
		d.onEvent(cfdebug.Event{Kind: cfdebug.EventMessage, Message: "log"})
	}

	d.onEvent(cfdebug.Event{Kind: cfdebug.EventExited, Message: "gone"})

	n := d.drainNotes()
	if len(n) != maxNotes+1 || n[0] != "(6 earlier events dropped)" || n[len(n)-1] != "gone" {
		t.Errorf("%d notes, %q … %q", len(n), n[0], n[len(n)-1])
	}

	if n = d.drainNotes(); len(n) != 0 {
		t.Errorf("read again: %q", n)
	}
}

// The thread last reported can go on while another waits: actions that name no
// thread then failed, as that one is not stopped.
func TestTheDebugToolMovesToAThreadThatIsStopped(t *testing.T) {
	s := &stubDebugger{stops: []cfdebug.Stop{{Thread: 4, Frame: 2}}}
	d := &mcpDebug{s: s, thread: 9}

	if th, _ := d.cur(&debugArgs{Action: "pause"}); th != 9 {
		t.Errorf("pause means thread %d, want 9: it is the one running", th)
	}

	if th, f := d.cur(&debugArgs{Action: "eval"}); th != 4 || f != 2 {
		t.Errorf("thread %d frame %d, want 4 and 2", th, f)
	}

	s.stops = append(s.stops, cfdebug.Stop{Thread: 5})

	if th, _ := d.cur(&debugArgs{Action: "eval"}); th != 4 {
		t.Errorf("thread %d, want 4 still", th)
	}
}
