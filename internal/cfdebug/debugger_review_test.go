package cfdebug

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What a value shows is what `set` and an editor's "Set value" read back: a
// path's backslashes and a quote came back changed.
func TestAShownStringReadsBackAsItself(t *testing.T) {
	for _, text := range []string{`C:\temp\new`, `say "hi"`, "two\nlines", `\"`, "", "é"} {
		if got := unquoteCFML(QuoteCFML(text)); got != text {
			t.Errorf("%q was shown as %s and read back as %q", text, QuoteCFML(text), got)
		}

		segs, err := parsePath("form[" + QuoteCFML(text) + "]")
		if err != nil || len(segs) != 2 || segs[1].name != text {
			t.Errorf("the key %q was read as %+v, %v", text, segs, err)
		}
	}
}

func TestSettingAKeyWithABackslashOrAQuote(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 24, "")
	h.waitStop()

	for _, path := range []string{`user["C:\temp"]`, `user["say ""hi"""]`} {
		if err := h.s.SetValue(0, 0, path, `"C:\new"`); err != nil {
			t.Fatalf("set %s: %v", path, err)
		}

		if got := h.eval(path); got != `"C:\new"` {
			t.Errorf("%s = %s after setting it", path, got)
		}
	}

	// An index may be computed, as when reading.
	if err := h.s.SetValue(0, 0, "user.roles[1 + 1]", "tester"); err != nil {
		t.Fatal(err)
	}

	if got := h.eval("user.roles[2]"); got != `"tester"` {
		t.Errorf("user.roles[2] = %s", got)
	}
}

// An unscoped name that is the function's own was set in VARIABLES: the local
// one kept its value and a new variable appeared.
func TestAnUnscopedNameIsSetWhereItIs(t *testing.T) {
	h := attach(t)
	h.breakAt("models/Widget.cfc", 10, "")
	h.waitStop()

	if err := h.s.SetValue(0, 0, "count", "5"); err != nil {
		t.Fatal(err)
	}

	if got := h.eval("local.count"); got != "5" {
		t.Errorf("local.count = %s, want 5", got)
	}

	if v, err := h.s.Evaluate(0, 0, "variables.count"); err == nil {
		t.Errorf("variables.count was made: %+v", v)
	}

	// A new name still goes to VARIABLES.
	if err := h.s.SetValue(0, 0, "fresh", "1"); err != nil {
		t.Fatal(err)
	}

	if got := h.eval("variables.fresh"); got != "1" {
		t.Errorf("variables.fresh = %s, want 1", got)
	}
}

// One struct put in place of another looks the same ("struct [1 keys]"), and
// was no change; an unscoped name of the function's own was not found at all.
func TestDataBreakpointSeesAStructReplaced(t *testing.T) {
	h := attach(t)
	h.breakAt("models/Widget.cfc", 10, "")
	h.waitStop()

	w, err := h.s.SetWatch(0, 0, "box", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if w.Value != "struct [1 keys]" {
		t.Fatalf("watching %+v", w)
	}

	h.s.DeleteBreakpoint(0)

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "models/Widget.cfc", 10)

	if want := "box was replaced by another struct [1 keys]"; st.Detail != want {
		t.Errorf("detail = %q, want %q", st.Detail, want)
	}
}

// Every watch that changed is reported at the stop: the second was held back,
// and shown at the next write to its scope, on a line that did not change it.
func TestWatchesThatChangeTogetherAreReportedTogether(t *testing.T) {
	h := attach(t)
	h.breakAt("models/Widget.cfc", 10, "")
	h.waitStop()

	for _, expr := range []string{"box", "local.box"} {
		if _, err := h.s.SetWatch(0, 0, expr, BreakpointOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	want := "box was replaced by another struct [1 keys]; local.box was replaced by another struct [1 keys]"
	if st := h.waitStop(); st.Detail != want {
		t.Errorf("detail = %q, want %q", st.Detail, want)
	}
}

// A step that arrives at a breakpoint: both events come together. The
// breakpoint on a function's declaration was passed over, as a step goes on
// from that line to the first statement.
func TestAStepStopsAtABreakpointItWouldPassOver(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 19, "")
	h.breakAt("models/Widget.cfc", 9, "")
	wantAt(t, h.waitStop(), "index.cfm", 19)

	if err := h.s.Step(0, StepInto); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "models/Widget.cfc", 9)

	if st.Reason != "breakpoint" || st.Breakpoint != 2 {
		t.Errorf("stop = %+v, want breakpoint 2", st)
	}
}

// Stepping onto a logpoint's line wrote nothing.
func TestAStepOntoALogpointWritesItsMessage(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 17, "")

	if _, err := h.s.SetBreakpointWith("index.cfm", 18, BreakpointOptions{LogMessage: "hi {greeting}"}); err != nil {
		t.Fatal(err)
	}

	h.waitStop()

	if err := h.s.Step(0, StepOver); err != nil {
		t.Fatal(err)
	}

	logged := false

	for deadline := time.After(30 * time.Second); ; {
		select {
		case e := <-h.events:
			if e.Kind == EventMessage && e.Message == "hi hello" {
				logged = true
			}

			if e.Kind == EventStopped {
				wantAt(t, e.Stop, "index.cfm", 18)

				if !logged || e.Stop.Reason != "step" {
					t.Errorf("logged %v, stop %+v", logged, e.Stop)
				}

				return
			}
		case <-deadline:
			t.Fatal("no stop within 30s")
		}
	}
}

// A folder mapped on its own inside a mapped root is found by its own mapping,
// whichever is written first.
func TestTheMostSpecificPathMapWins(t *testing.T) {
	root, shared := t.TempDir(), t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, "shared"), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, f := range []string{filepath.Join(root, "shared", "a.cfc"), filepath.Join(shared, "a.cfc")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	maps := []PathMap{{Remote: "/app", Local: root}, {Remote: "/app/shared", Local: shared}}
	if got, want := ResolveLocal("/app/shared/a.cfc", maps, nil), filepath.Join(shared, "a.cfc"); got != want {
		t.Errorf("found %s, want %s", got, want)
	}
}
