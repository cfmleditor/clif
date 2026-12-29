package cfdebug

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExprBracketDepthBounded(t *testing.T) {
	t.Parallel()

	deep := strings.Repeat("a[", maxExprDepth+20) + "0" + strings.Repeat("]", maxExprDepth+20)

	_, err := parseExpr(deep)
	if err == nil {
		t.Fatal("expected deeply nested bracket expression to fail maxExprDepth check")
	}

	if !strings.Contains(err.Error(), "nests too deeply") {
		t.Fatalf("unexpected error for deeply nested brackets: %v", err)
	}
}

func TestLocalPathRejectsPreCleanTraversal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.cfm")

	if err := os.WriteFile(secret, []byte("<cfoutput>hi</cfoutput>"), 0o600); err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(dir, "app")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}

	traversal := filepath.Join(sub, "..", "secret.cfm")
	// Force raw ".." segment to remain in the string passed to localPath.
	raw := filepath.ToSlash(sub) + "/../secret.cfm"

	if got := localPath(raw, []PathMap{{Remote: filepath.ToSlash(dir), Local: dir}}, []string{dir}); got != "" {
		t.Fatalf("expected traversal path %q (resolving to %q) to be rejected, got %q", raw, traversal, got)
	}
}
