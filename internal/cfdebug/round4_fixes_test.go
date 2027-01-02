package cfdebug

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRound4_LocalPathRequiresMatchingAnchoredness(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	idx := filepath.Join(dir, "index.cfm")
	if err := os.WriteFile(idx, []byte("<cfoutput>hi</cfoutput>"), 0o600); err != nil {
		t.Fatal(err)
	}

	maps := []PathMap{{Remote: "/app", Local: dir}}

	// Absolute remote path matches absolute PathMap.
	if got := ResolveLocal("/app/index.cfm", maps, nil); got != idx {
		t.Fatalf("ResolveLocal(/app/index.cfm) = %q, want %q", got, idx)
	}

	// Relative path must NOT falsely match absolute PathMap /app.
	if got := ResolveLocal("app/index.cfm", maps, nil); got != "" {
		t.Fatalf("ResolveLocal(app/index.cfm) = %q, want empty", got)
	}
}
