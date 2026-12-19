package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// A tool that panics answers its request with an error, and the session goes on.
func TestReviewAPanickingToolDoesNotEndTheSession(t *testing.T) {
	s := &Server{Debug: func(json.RawMessage) (any, error) { panic("boom") }}

	var out bytes.Buffer

	writer := bufio.NewWriter(&out)

	err := s.handleLine([]byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"debug","arguments":{}}}`), json.NewEncoder(writer), writer)
	if err != nil || !strings.Contains(out.String(), "-32603") || !strings.Contains(out.String(), `"id":7`) {
		t.Errorf("err %v, answered %q", err, out.String())
	}
}
