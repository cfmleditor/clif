package cfdebug

import (
	"strings"
	"testing"
	"time"
)

// noStopWithin fails if a thread stops before d passes.
func (h *harness) noStopWithin(d time.Duration) {
	h.t.Helper()
	h.serve()

	deadline := time.After(d)

	for {
		select {
		case e := <-h.events:
			if e.Kind == EventStopped {
				h.t.Fatalf("an unexpected stop: %+v", e.Stop)
			}
		case <-deadline:
			return
		}
	}
}

// TestDataBreakpointStopsWhereTheValueChanges watches total, which the
// fixture's loop (line 21) grows by 1, then 2, then 3.
func TestDataBreakpointStopsWhereTheValueChanges(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 20, "")
	h.waitStop()

	w, err := h.s.SetWatch(0, 0, "total", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if w.Value != "0" || w.Expr != "total" {
		t.Errorf("watch = %+v", w)
	}

	h.s.DeleteBreakpoint(0)

	for _, change := range []string{"total changed from 0 to 1", "total changed from 1 to 3", "total changed from 3 to 6"} {
		if err := h.s.Continue(0); err != nil {
			t.Fatal(err)
		}

		st := h.waitStop()
		if st.Reason != "data breakpoint" || st.Breakpoint != w.ID || st.Detail != change {
			t.Fatalf("stop = %+v, want %q", st, change)
		}

		// It stops on the line that changed it, in CFML, with the new value readable.
		wantAt(t, st, "index.cfm", 21)

		if got := h.eval("total"); got != strings.Fields(change)[len(strings.Fields(change))-1] {
			t.Errorf("total = %s after %q", got, change)
		}
	}

	// Writes to other keys (the fixture sets several) never stopped it, and
	// once removed nothing does.
	if n := h.s.DeleteWatch(w.ID); n != 1 {
		t.Errorf("DeleteWatch = %d", n)
	}

	if len(h.s.Watches()) != 0 {
		t.Errorf("watches = %+v", h.s.Watches())
	}

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	h.noStopWithin(1500 * time.Millisecond)
}

func TestDataBreakpointHonoursConditionAndHitCount(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 20, "")
	h.waitStop()

	if _, err := h.s.SetWatch(0, 0, "variables.total", BreakpointOptions{Condition: "total gt 1"}); err != nil {
		t.Fatal(err)
	}

	h.s.DeleteBreakpoint(0)

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	// 0 to 1 does not satisfy the condition; 1 to 3 does.
	if st := h.waitStop(); st.Detail != "variables.total changed from 1 to 3" {
		t.Fatalf("stop = %+v", st)
	}

	h.s.DeleteWatch(0)

	if _, err := h.s.SetWatch(0, 0, "total", BreakpointOptions{HitCondition: "2"}); err != nil {
		t.Fatal(err)
	}

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	// Only 3 to 6 is left in this request, which is the first change since
	// the watch was set: a hit count of 2 never arrives.
	h.noStopWithin(1500 * time.Millisecond)
}

func TestDataBreakpointOnAKeyThatDoesNotExistYet(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 20, "")
	h.waitStop()

	// The include (line 23) sets variables.shout and variables.len.
	w, err := h.s.SetWatch(0, 0, "variables.shout", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if w.Value != "" {
		t.Errorf("value = %q, want none yet", w.Value)
	}

	h.s.DeleteBreakpoint(0)

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	if st.Reason != "data breakpoint" || st.Detail != `variables.shout was set to "HELLO"` {
		t.Fatalf("stop = %+v", st)
	}

	wantAt(t, st, "lib/utils.cfm", 8) // the line that sets it
}

func TestDataBreakpointRefusals(t *testing.T) {
	h := attach(t)

	if _, err := h.s.SetWatch(0, 0, "total", BreakpointOptions{}); err == nil {
		t.Error("a watch was set with no request stopped")
	}

	h.breakAt("index.cfm", 20, "")
	h.waitStop()

	for _, bad := range []string{"variables", "total + 1", "user.name.first", "", "greeting.x"} {
		if _, err := h.s.SetWatch(0, 0, bad, BreakpointOptions{}); err == nil {
			t.Errorf("watch %q was accepted", bad)
		}
	}
}
