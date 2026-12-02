package server

import (
	"context"
	"path/filepath"
	"testing"
)

func TestFindPropNameColsHandlesUnicodeCaseExpansion(t *testing.T) {
	// U+0130 ('İ') is 2 UTF-8 bytes and lowercases to 3 bytes ("i\u0307").
	// Indexing lineText with byte offsets from strings.ToLower panicked.
	line := "/* İİİ */ property string foo;"

	start, end, ok := findPropNameCols(line, "foo")
	if !ok {
		t.Fatalf("findPropNameCols(%q, %q) = !ok, want ok", line, "foo")
	}

	if end <= start {
		t.Fatalf("invalid range [%d, %d)", start, end)
	}
}

func TestWarnIncludesShadowHandlesNilMapAfterReload(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.LintIncludes = []string{"MISSING_VAR"}
	s.lintConfigPath = filepath.Join(dir, ".clif.json")

	// Should not panic even when shadowWarned is nil / cleared concurrently.
	s.warnIncludesShadow(context.Background(), filepath.Join(dir, "a.cfm"))

	s.mu.Lock()
	s.shadowChecked = nil
	s.shadowWarned = nil
	s.mu.Unlock()

	s.warnIncludesShadow(context.Background(), filepath.Join(dir, "b.cfm"))
}
