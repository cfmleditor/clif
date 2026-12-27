package cfdap

import (
	"fmt"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

// The stand-in thread's id was more than JavaScript holds exactly: VS Code sent
// back another number, which named no thread.
func TestTheStandInThreadsIDSurvivesJavaScript(t *testing.T) {
	const maxSafeInteger = 1<<53 - 1
	if anyRequest > maxSafeInteger {
		t.Errorf("%d is not a number JavaScript holds exactly", uint64(anyRequest))
	}
}

func TestChildPathsReadBack(t *testing.T) {
	for name, want := range map[string]string{
		"[2]":      "A[2]",
		"[x]":      `A["[x]"]`,
		"[]":       `A["[]"]`,
		`C:\temp`:  `A["C:\temp"]`,
		`say "hi"`: `A["say ""hi"""]`,
	} {
		if got := childPath("A", name); got != want {
			t.Errorf("childPath(%s) = %s, want %s", name, got, want)
		}
	}
}

// stoppingDbg stops the thread again before Step returns, as a fast one can.
type stoppingDbg struct {
	*fakeDbg
	onStep func() error
}

func (d *stoppingDbg) Step(cfdebug.ThreadID, cfdebug.StepKind) error { return d.onStep() }

func TestAStopBeforeTheStepReturnsKeepsItsFrames(t *testing.T) {
	srv := New(discard{})
	id := 0
	d := &stoppingDbg{fakeDbg: &fakeDbg{}, onStep: func() error {
		srv.onEvent(cfdebug.Event{Kind: cfdebug.EventStopped, Stop: &cfdebug.Stop{Thread: 7, Reason: "step"}})
		id = srv.frameHandle(7, 0)

		return nil
	}}
	old := srv.frameHandle(7, 0)

	if _, err := srv.resume(d, &request{Command: "next", Arguments: []byte(`{"threadId":7}`)}); err != nil {
		t.Fatal(err)
	}

	if _, err := srv.lookup(id); err != nil {
		t.Errorf("the new stop's frame: %v", err)
	}

	if _, err := srv.lookup(old); err == nil {
		t.Error("the frame of the stop before is still there")
	}

	// A step that is refused leaves the thread, and what was read of it, alone.
	d.onStep = func() error { return errDetached }

	if _, err := srv.resume(d, &request{Command: "next", Arguments: []byte(`{"threadId":7}`)}); err == nil {
		t.Fatal("no error")
	}

	if _, err := srv.lookup(id); err != nil || srv.frameHandle(7, 0) != id {
		t.Errorf("after a refused step: %v", err)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Adding a breakpoint sends the file's others again. They were set afresh, and
// lost the hits they had counted.
func TestOtherBreakpointsAreKeptWhenOneIsAdded(t *testing.T) {
	c, fake := start(t)
	c.send("attach", map[string]any{})
	c.event("initialized")

	set := func(bps ...map[string]any) []any {
		r := c.send("setBreakpoints", map[string]any{"source": map[string]any{"path": "/w/index.cfm"}, "breakpoints": bps})

		return arr(t, obj(t, r["body"])["breakpoints"])
	}

	ten := map[string]any{"line": 10, "hitCondition": "5"}
	first := obj(t, set(ten)[0])["id"]

	got := set(map[string]any{"line": 3}, ten)
	kept := obj(t, got[1])

	verified, isBool := kept["verified"].(bool)
	if kept["id"] != first || kept["line"] != 10.0 || !isBool || !verified {
		t.Errorf("breakpoints = %v, want %v kept", got, first)
	}

	if len(fake.deleted) != 0 {
		t.Errorf("deleted %v", fake.deleted)
	}

	// Changed or gone, it is removed.
	set(map[string]any{"line": 3}, map[string]any{"line": 10})

	if len(fake.deleted) != 1 || float64(fake.deleted[0]) != first {
		t.Errorf("deleted %v, want %v", fake.deleted, first)
	}
}

func TestToRemoteUsesTheMostSpecificMapping(t *testing.T) {
	s := &Server{maps: []cfdebug.PathMap{{Remote: "/app", Local: "/w"}, {Remote: "/srv/lib", Local: "/w/shared"}}}

	for local, want := range map[string]string{"/w/shared/a.cfc": "/srv/lib/a.cfc", "/w/a.cfm": "/app/a.cfm"} {
		if got := s.toRemote(local); got != want {
			t.Errorf("toRemote(%s) = %s, want %s", local, got, want)
		}
	}
}

// bigDbg has a scope of 700 keys, of which the debugger reads 500 at most.
type bigDbg struct{ *fakeDbg }

func (bigDbg) Scope(cfdebug.ThreadID, int, string) (cfdebug.Variable, error) {
	return cfdebug.Variable{Ref: 1, Len: 700}, nil
}

func (bigDbg) Children(cfdebug.ThreadID, uint64, int) ([]cfdebug.Variable, error) {
	return make([]cfdebug.Variable, 500), nil
}

func TestAScopeReadInPartSaysSo(t *testing.T) {
	srv := New(discard{})
	ref := srv.alloc(&handle{kind: hScope, thread: 7, scope: "URL", path: "URL"})

	body, err := srv.variables(bigDbg{&fakeDbg{}}, &request{Arguments: fmt.Appendf(nil, `{"variablesReference":%d}`, ref)})
	if err != nil {
		t.Fatal(err)
	}

	vars, isList := obj(t, body)["variables"].([]map[string]any)
	if !isList || len(vars) != 501 || vars[500]["value"] != "200 more not shown" {
		t.Errorf("%d variables, the last %v", len(vars), vars[len(vars)-1])
	}
}
