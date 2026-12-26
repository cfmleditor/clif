package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
)

func initInstructions(t *testing.T, s *mcp.Server) string {
	t.Helper()

	replies := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if len(replies) == 0 {
		t.Fatal("no initialize reply")
	}

	result, _ := replies[0]["result"].(map[string]any)
	inst, _ := result["instructions"].(string)

	return inst
}

func fullTaskServer() *mcp.Server {
	return &mcp.Server{
		Name:          "test",
		Version:       "0",
		LiveExplore:   func(string, bool) (any, error) { return nil, nil },
		Unresolved:    func([]string, bool, int) (any, error) { return nil, nil },
		Explain:       func(string, int, string) (string, error) { return "", nil },
		FindRefs:      func(string, []string, int) (any, error) { return nil, nil },
		Outline:       func(string) (any, error) { return nil, nil },
		TypeHierarchy: func(string) (any, error) { return nil, nil },
		LookupDocs:    func(string, string, string, int) (any, error) { return nil, nil },
		Structure:     func([]string, int) (any, error) { return nil, nil },
		ResolveRoute:  func(string, string) (any, error) { return nil, nil },
		CheckFormat:   func([]string, bool, int) (any, error) { return nil, nil },
		Lint:          func([]string, int) (any, error) { return nil, nil },
		Debug:         func(json.RawMessage) (any, error) { return nil, nil },
	}
}

func TestInstructionsReflectDebugOnlyAllowlist(t *testing.T) {
	s := fullTaskServer()
	s.AllowedTools = []string{"debug"}

	inst := initInstructions(t, s)

	if !strings.Contains(inst, "debug") {
		t.Errorf("instructions should describe debug: %q", inst)
	}

	for _, forbidden := range []string{
		"Read-only",
		"find_unresolved_calls",
		"explain_call",
		"find_references",
		"get_outline",
		"lint",
		"No code map is loaded",
		"--db",
	} {
		if strings.Contains(inst, forbidden) {
			t.Errorf("debug-only instructions should not contain %q: %q", forbidden, inst)
		}
	}
}

func TestInstructionsReflectSlimAllowlistWithoutMap(t *testing.T) {
	s := fullTaskServer()
	s.AllowedTools = []string{"explore", "find_unresolved_calls", "explain_call"}

	inst := initInstructions(t, s)

	for _, want := range []string{
		"Read-only",
		"explore",
		"find_unresolved_calls",
		"explain_call",
	} {
		if !strings.Contains(inst, want) {
			t.Errorf("slim instructions missing %q: %q", want, inst)
		}
	}

	for _, forbidden := range []string{
		"find_references",
		"get_outline",
		"lint",
		"debug",
		"No code map is loaded",
		"--db",
	} {
		if strings.Contains(inst, forbidden) {
			t.Errorf("slim instructions should not contain %q: %q", forbidden, inst)
		}
	}
}

func TestInstructionsMapHintWhenMapToolsAllowedWithoutStore(t *testing.T) {
	s := fullTaskServer()
	s.AllowedTools = []string{"get_callers"}

	inst := initInstructions(t, s)

	if !strings.Contains(inst, "No code map is loaded") || !strings.Contains(inst, "get_callers") || !strings.Contains(inst, "--db") {
		t.Errorf("expected map hint naming allowed tool get_callers: %q", inst)
	}

	for _, forbidden := range []string{"search_symbols", "find_unresolved_calls", "debug"} {
		if strings.Contains(inst, forbidden) {
			t.Errorf("instructions should not mention unallowed tool %q: %q", forbidden, inst)
		}
	}
}

func TestInstructionsWithStoreAndFilteredMapTools(t *testing.T) {
	s := server(t, true)
	s.AllowedTools = []string{"search_symbols", "get_callers"}

	inst := initInstructions(t, s)

	if !strings.Contains(inst, "A structural map is loaded") {
		t.Errorf("expected structural map note: %q", inst)
	}

	if strings.Contains(inst, "get_stats") {
		t.Errorf("instructions should not reference filtered-out get_stats: %q", inst)
	}
}

func TestInstructionsWithStoreAndDebugOnlyOmitsMap(t *testing.T) {
	s := server(t, true)
	s.Debug = func(json.RawMessage) (any, error) { return nil, nil }
	s.AllowedTools = []string{"debug"}

	inst := initInstructions(t, s)

	if !strings.Contains(inst, "debug") {
		t.Errorf("expected debug description: %q", inst)
	}

	for _, forbidden := range []string{"Read-only", "structural map", "get_stats", "explore"} {
		if strings.Contains(inst, forbidden) {
			t.Errorf("debug-only instructions with store should not contain %q: %q", forbidden, inst)
		}
	}
}

func TestInstructionsWhenNoToolsMatchAllowlist(t *testing.T) {
	s := fullTaskServer()
	s.AllowedTools = []string{"nonexistent_tool"}

	inst := initInstructions(t, s)

	if !strings.Contains(inst, "No CFML tools are enabled") {
		t.Errorf("unexpected empty-allowlist instructions: %q", inst)
	}
}
