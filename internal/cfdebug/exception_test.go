package cfdebug

import (
	"strings"
	"testing"
)

func TestExceptionInfoDescribesTheThrownException(t *testing.T) {
	h := attach(t)
	h.breakAt("index.cfm", 16, "")
	h.waitStop()

	if _, err := h.s.ExceptionInfo(0); err == nil {
		t.Error("a breakpoint stop has exception info")
	}

	if err := h.s.CatchException("java.lang.IllegalStateException"); err != nil {
		t.Fatal(err)
	}

	h.s.DeleteBreakpoint(0)

	if err := h.s.Continue(0); err != nil {
		t.Fatal(err)
	}

	if st := h.waitStop(); st.Reason != "exception" {
		t.Fatalf("stop = %+v", st)
	}

	d, err := h.s.ExceptionInfo(0)
	if err != nil {
		t.Fatal(err)
	}

	if d.Type != "java.lang.IllegalStateException" || !strings.HasPrefix(d.Message, "boom ") {
		t.Errorf("details = %+v", d)
	}

	if !strings.Contains(d.Stack, "at cfutils2ecfm7654321.run(") || !strings.Contains(d.Stack, "/srv/www/lib/utils.cfm:10") {
		t.Errorf("stack = %q", d.Stack)
	}

	if len(d.Causes) != 0 {
		t.Errorf("causes = %+v", d.Causes)
	}
}
