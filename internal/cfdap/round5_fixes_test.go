package cfdap

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestRound5_StepInvalidatesAllThreadHandlesUnderSuspendAll(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{"next", "stepIn", "stepOut"} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()

			s := New(&bytes.Buffer{})
			s.suspendAll = true

			h1 := s.alloc(&handle{kind: hObject, thread: 1, frame: 0, ref: 10, path: "local"})
			h2 := s.alloc(&handle{kind: hObject, thread: 2, frame: 0, ref: 20, path: "local"})

			args, err := json.Marshal(map[string]int{"threadId": 1})
			if err != nil {
				t.Fatal(err)
			}

			if _, err := s.resume(&fakeDbg{}, &request{Command: cmd, Arguments: args}); err != nil {
				t.Fatalf("%s failed: %v", cmd, err)
			}

			if _, err := s.lookup(h1); err == nil {
				t.Errorf("%s did not invalidate stepping thread handle %d", cmd, h1)
			}

			if _, err := s.lookup(h2); err == nil {
				t.Errorf("%s under suspendAll left stale handle %d for other thread", cmd, h2)
			}
		})
	}
}

func TestRound5_VariablesPagingOverflowAndMaxShownCap(t *testing.T) {
	t.Parallel()

	s := New(&bytes.Buffer{})

	// Oversized container (> MaxShown) omits indexedVariables/namedVariables so
	// DAP clients request unpaged and receive the truncation indicator.
	big := s.variable(&handle{path: "variables"}, &cfdebug.Variable{
		Name: "bigArr", Type: "array", Ref: 100, Len: cfdebug.MaxShown + 50,
	})
	if _, has := big["indexedVariables"]; has {
		t.Fatalf("oversized array should omit indexedVariables, got %+v", big)
	}

	if _, has := big["namedVariables"]; has {
		t.Fatalf("oversized array should omit namedVariables, got %+v", big)
	}

	// Overflow in start + count must not wrap negative.
	ref := s.alloc(&handle{kind: hObject, thread: 1, frame: 0, ref: 100, size: 2, path: "variables"})

	args, err := json.Marshal(map[string]int{"variablesReference": ref, "start": math.MaxInt - 1, "count": 10})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := s.variables(&fakeDbg{}, &request{Command: "variables", Arguments: args})
	if err != nil {
		t.Fatalf("variables overflow request failed: %v", err)
	}

	vars, _ := resp.(map[string]any)["variables"].([]map[string]any)
	if len(vars) != 0 {
		t.Fatalf("expected empty page past end, got %+v", vars)
	}
}
