package cfdap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestRound4_ReadMessageRejectsNegativeAndDuplicateContentLength(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"Content-Length: -5\r\nContent-Length: 2\r\n\r\n{}",
		"Content-Length: -1\r\n\r\n",
		"Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}",
	} {
		if _, err := readMessage(bufio.NewReader(strings.NewReader(raw))); err == nil {
			t.Errorf("readMessage(%q) succeeded, want error", raw)
		}
	}
}

func TestRound4_ToRemoteRequiresMatchingAnchoredness(t *testing.T) {
	t.Parallel()

	s := New(&bytes.Buffer{})
	s.maps = []cfdebug.PathMap{{Local: "/workspace/app", Remote: "/remote/app"}}

	if got := s.toRemote("/workspace/app/index.cfm"); got != "/remote/app/index.cfm" {
		t.Fatalf("toRemote absolute = %q, want /remote/app/index.cfm", got)
	}

	if got := s.toRemote("workspace/app/index.cfm"); got != "workspace/app/index.cfm" {
		t.Fatalf("toRemote relative = %q, want unchanged relative path", got)
	}
}

func TestRound4_VariablesPagingAndIndexedCount(t *testing.T) {
	t.Parallel()

	s := New(&bytes.Buffer{})
	ref := s.alloc(&handle{kind: hObject, thread: 1, frame: 0, ref: 100, size: 2, path: "variables"})

	args, err := json.Marshal(map[string]int{"variablesReference": ref, "start": 1, "count": 1})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := s.variables(&fakeDbg{}, &request{Command: "variables", Arguments: args})
	if err != nil {
		t.Fatalf("variables paging failed: %v", err)
	}

	respMap, ok := resp.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", resp)
	}

	vars, ok := respMap["variables"].([]map[string]any)
	if !ok {
		t.Fatalf("expected []map[string]any, got %T", respMap["variables"])
	}

	if len(vars) != 1 || vars[0]["name"] != "s" {
		t.Fatalf("expected second variable 's', got %+v", vars)
	}

	// Array reports indexedVariables rather than namedVariables.
	arrVar := s.variable(&handle{path: "variables"}, &cfdebug.Variable{Name: "arr", Type: "array", Ref: 300, Len: 5})
	if arrVar["indexedVariables"] != 5 || arrVar["namedVariables"] != 0 {
		t.Fatalf("unexpected array variable counts: %+v", arrVar)
	}
}

func TestRound4_SuspendAllStopAndContinueEvents(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	s := New(&out)
	s.suspendAll = true

	// EventStopped with AllThreads=true must report allThreadsStopped=true.
	s.onEvent(cfdebug.Event{
		Kind: cfdebug.EventStopped,
		Stop: &cfdebug.Stop{Thread: 7, ThreadName: "req", Reason: "breakpoint", AllThreads: true},
	})

	if !strings.Contains(out.String(), `"allThreadsStopped":true`) {
		t.Fatalf("expected allThreadsStopped:true in event output, got %s", out.String())
	}

	// Continue under suspendAll=true must report allThreadsContinued=true.
	args, err := json.Marshal(map[string]int{"threadId": 7})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.resume(&fakeDbg{}, &request{Command: "continue", Arguments: args})
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}

	resMap, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", res)
	}

	allCont, _ := resMap["allThreadsContinued"].(bool)
	if !allCont {
		t.Fatalf("expected allThreadsContinued=true, got %+v", res)
	}
}
