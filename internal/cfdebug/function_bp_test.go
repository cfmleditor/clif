package cfdebug

import "testing"

func TestParseFunctionName(t *testing.T) {
	for in, want := range map[string][2]string{
		"getName":                  {"", "getName"},
		"Widget.getName":           {"Widget.cfc", "getName"},
		"models.Widget.getName":    {"models/Widget.cfc", "getName"},
		"models/Widget.cfc:get":    {"models/Widget.cfc", "get"},
		"Widget.cfc:get":           {"Widget.cfc", "get"},
		"  models.Widget.get  ":    {"models/Widget.cfc", "get"},
		`models\Widget.cfc:get`:    {`models\Widget.cfc`, "get"},
		"C:/app/Widget.cfc:get":    {"C:/app/Widget.cfc", "get"},
		"models.Widget.getName ()": {},
	} {
		comp, fn, err := parseFunctionName(in)
		if want == ([2]string{}) {
			if err == nil {
				t.Errorf("%q was accepted as %q %q", in, comp, fn)
			}

			continue
		}

		if err != nil || comp != want[0] || fn != want[1] {
			t.Errorf("%q = %q, %q, %v; want %q, %q", in, comp, fn, err, want[0], want[1])
		}
	}

	for _, bad := range []string{"", " ", ".", "a.", "x y", "a[1]"} {
		if _, _, err := parseFunctionName(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestFunctionBreakpointStopsAtTheFirstStatement breaks on a function whose
// component has not loaded yet, by its name alone and with its component.
func TestFunctionBreakpointStopsAtTheFirstStatement(t *testing.T) {
	h := attach(t)

	other, err := h.s.SetFunctionBreakpoint("Other.getName", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	wrongName, err := h.s.SetFunctionBreakpoint("models.Widget.getTitle", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	bi, err := h.s.SetFunctionBreakpoint("models.Widget.getName", BreakpointOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if bi.Function != "models/Widget.cfc:getName" {
		t.Errorf("function = %q", bi.Function)
	}

	st := h.waitStop()
	wantAt(t, st, "models/Widget.cfc", 10) // the second line: the first is the declaration

	if st.Reason != "breakpoint" || st.Breakpoint != bi.ID || st.Location.Method != "runFunction" {
		t.Errorf("stop = %+v, want breakpoint %d", st, bi.ID)
	}

	for _, b := range h.s.Breakpoints() {
		switch b.ID {
		case other.ID, wrongName.ID:
			if len(b.Sources) != 0 {
				t.Errorf("breakpoint %d resolved in %v", b.ID, b.Sources)
			}
		case bi.ID:
			if len(b.Sources) != 1 || b.File != serverRoot+"/models/Widget.cfc" || b.Line != 10 {
				t.Errorf("function breakpoint = %+v", b)
			}
		}
	}

	// The function's own variables read from its frame: the declaration has run.
	if got := h.eval("variables.greeting"); got != `"hello"` {
		t.Errorf("greeting = %s", got)
	}
}

// TestFunctionBreakpointByNameAloneHonoursItsOptions finds the function in any
// component and applies a hit condition.
func TestFunctionBreakpointByNameAloneHonoursItsOptions(t *testing.T) {
	h := attach(t)

	if _, err := h.s.SetFunctionBreakpoint("GETNAME", BreakpointOptions{HitCondition: "2"}); err != nil {
		t.Fatal(err)
	}

	st := h.waitStop()
	wantAt(t, st, "models/Widget.cfc", 10)

	if got := h.eval("url.id"); got != `"2"` {
		t.Errorf("stopped on request %s, want the second call", got)
	}

	if _, err := h.s.SetFunctionBreakpoint("a b", BreakpointOptions{}); err == nil {
		t.Error("a function name with a space was accepted")
	}
}
