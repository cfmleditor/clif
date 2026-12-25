package cfdebug

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseHitCondition(t *testing.T) {
	for text, hits := range map[string]map[int]bool{
		"3":     {3: true, 2: false, 4: false},
		"= 3":   {3: true, 4: false},
		"== 3":  {3: true},
		">= 3":  {2: false, 3: true, 9: true},
		"> 3":   {3: false, 4: true},
		"<= 2":  {1: true, 2: true, 3: false},
		"< 2":   {1: true, 2: false},
		"% 3":   {1: false, 3: true, 6: true, 7: false},
		"  5  ": {5: true},
	} {
		h, err := parseHitCondition(text)
		if err != nil || h == nil {
			t.Fatalf("%q: %v", text, err)
		}

		for count, want := range hits {
			if got := h.matches(count); got != want {
				t.Errorf("%q matches(%d) = %v, want %v", text, count, got, want)
			}
		}
	}

	if h, err := parseHitCondition(" "); h != nil || err != nil {
		t.Errorf("an empty hit condition = %v, %v", h, err)
	}

	for _, bad := range []string{"x", "0", "-1", ">=", "% 0", "5 6", "1.5"} {
		if _, err := parseHitCondition(bad); err == nil {
			t.Errorf("hit condition %q was accepted", bad)
		}
	}
}

// TestHitConditionStopsOnTheNthHit counts the requests that reach line 24:
// the fixture serves one after another, with url.id the request's number.
func TestHitConditionStopsOnTheNthHit(t *testing.T) {
	h := attach(t)

	if _, err := h.s.SetBreakpointWith("index.cfm", 24, BreakpointOptions{HitCondition: "3"}); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "index.cfm", 24)

	if got := h.eval("url.id"); got != `"3"` {
		t.Errorf("stopped on request %s, want the third", got)
	}

	bps := h.s.Breakpoints()
	if len(bps) != 1 || bps[0].HitCondition != "3" || bps[0].Hits != 3 {
		t.Errorf("breakpoints = %+v", bps)
	}

	// Every third request, counting only those the condition holds for.
	h.s.DeleteBreakpoint(0)

	opts := BreakpointOptions{Condition: "url.id gt 5", HitCondition: "% 2"}
	if _, err := h.s.SetBreakpointWith("index.cfm", 24, opts); err != nil {
		t.Fatal(err)
	}

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	h.waitStop()

	// The condition first held on request 6 (hit 1), then 7 (hit 2).
	if got := h.eval("url.id"); got != `"7"` {
		t.Errorf("stopped on request %s, want 7 (the second the condition held for)", got)
	}

	if _, err := h.s.SetBreakpointWith("index.cfm", 24, BreakpointOptions{HitCondition: "often"}); err == nil {
		t.Error("a hit condition that is no count was accepted")
	}
}

// TestLogpointWritesAndDoesNotStop writes its message for each request and
// lets every one run on.
func TestLogpointWritesAndDoesNotStop(t *testing.T) {
	h := attach(t)

	bi, err := h.s.SetBreakpointWith("index.cfm", 24, BreakpointOptions{
		LogMessage: "id={url.id} total={total + 1} who={user.name}, {user.roles[arrayLen(user.roles)]} {nosuch} {1 +}",
	})
	if err != nil {
		t.Fatal(err)
	}

	if bi.LogMessage == "" {
		t.Errorf("info = %+v", bi)
	}

	var logs []string

	deadline := time.After(30 * time.Second)

	h.serve()

	for len(logs) < 3 {
		select {
		case e := <-h.events:
			switch e.Kind {
			case EventStopped:
				t.Fatalf("a logpoint stopped the request: %+v", e.Stop)
			case EventMessage:
				logs = append(logs, e.Message)
			case EventBreakpointResolved, EventExited:
			}
		case <-deadline:
			t.Fatalf("only %d messages: %q", len(logs), logs)
		}
	}

	if !strings.HasPrefix(logs[0], "id=1 total=7 who=Ada, dev <variable nosuch is undefined> {1 +}") {
		t.Errorf("first message = %q", logs[0])
	}

	if !strings.HasPrefix(logs[2], "id=3 ") {
		t.Errorf("third message = %q, want the third request", logs[2])
	}

	if st := h.s.Stopped(); len(st) != 0 {
		t.Errorf("stopped threads: %+v", st)
	}
}

// TestLogpointHonoursItsCondition skips a request the condition fails for.
func TestLogpointHonoursItsCondition(t *testing.T) {
	h := attach(t)

	opts := BreakpointOptions{Condition: "url.id mod 2 eq 0", LogMessage: "even {url.id}"}
	if _, err := h.s.SetBreakpointWith("index.cfm", 24, opts); err != nil {
		t.Fatal(err)
	}

	var logs []string

	deadline := time.After(30 * time.Second)

	h.serve()

	for len(logs) < 2 {
		select {
		case e := <-h.events:
			if e.Kind == EventMessage {
				logs = append(logs, e.Message)
			}
		case <-deadline:
			t.Fatalf("only %d messages: %q", len(logs), logs)
		}
	}

	if logs[0] != "even 2" || logs[1] != "even 4" {
		t.Errorf("messages = %q", logs)
	}
}

func TestSetKeepsNumbersThatDoNotPrintBackAsTyped(t *testing.T) {
	for _, in := range []string{"007", "+5", "1e5", "1.50"} {
		if f, ok := cfmlNumber(in); ok && strconv.FormatFloat(f, 'f', -1, 64) == in {
			t.Errorf("%q would become a number", in)
		}
	}

	if f, ok := cfmlNumber("42"); !ok || strconv.FormatFloat(f, 'f', -1, 64) != "42" {
		t.Error("42 should be a number")
	}
}

func TestHitConditionErrorQuotesWhatWasTyped(t *testing.T) {
	_, err := parseHitCondition(">= x")
	if err == nil || !strings.Contains(err.Error(), `">= x"`) {
		t.Errorf("error = %v", err)
	}
}

func TestLogMessagesTakeBracesThatAreNotExpressions(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 24, "")
	h.waitStop()

	s := h.s

	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(0)
	if err != nil {
		t.Fatal(err)
	}

	for in, want := range map[string]string{
		`state {a: 1} total={total}`: `state {a: 1} total=6`,
		`literal {{ and {}`:          `literal { and {}`,
		`n={total + 1}`:              `n=7`,
	} {
		if got := s.interpolate(st.thread, 0, in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
