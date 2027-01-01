//go:build !wasip1

package mcp_test

import (
	"testing"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
)

func TestExploreUsesNodeIDAndOneBasedFunctionLine(t *testing.T) {
	s := server(t, false)

	var (
		gotFile string
		gotLine int
	)

	s.ReadSnippet = func(file string, line, _ int) (string, error) {
		gotFile, gotLine = file, line

		return "function getUser() {}", nil
	}

	// Mixed-case & ./-prefixed ID should resolve directly via Store.NodeID.
	// svc.cfc::getuser has 0-based Line: 3, so ReadSnippet must receive 1-based line 4.
	replies := exchange(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"explore","arguments":{"query":"./SVC.CFC::getUser","include_source":true}}}`)

	if len(replies) != 1 {
		t.Fatalf("expected 1 reply, got %d", len(replies))
	}

	if gotFile != "svc.cfc" || gotLine != 4 {
		t.Fatalf("ReadSnippet(%q, %d), want (%q, 4)", gotFile, gotLine, "svc.cfc")
	}

	if replies[0]["error"] != nil {
		t.Fatalf("unexpected error reply: %v", replies[0]["error"])
	}
}

func TestLookupDocsAndCheckFormatCapLimit(t *testing.T) {
	s := server(t, false)

	var docsLimit, fmtLimit int

	s.LookupDocs = func(_, _, _ string, limit int) (any, error) {
		docsLimit = limit

		return map[string]any{"ok": true}, nil
	}

	s.CheckFormat = func(_ []string, _ bool, limit int) (any, error) {
		fmtLimit = limit

		return map[string]any{"ok": true}, nil
	}

	_ = exchange(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lookup_docs","arguments":{"name":"len","limit":999999}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"check_format","arguments":{"paths":["a.cfc"],"limit":999999}}}`)

	if docsLimit != 1000 {
		t.Fatalf("lookup_docs limit = %d, want 1000 (maxTaskLimit)", docsLimit)
	}

	if fmtLimit != 1000 {
		t.Fatalf("check_format limit = %d, want 1000 (maxTaskLimit)", fmtLimit)
	}
}

// Keep mcp import used in case tests expand.
var _ *mcp.Server
