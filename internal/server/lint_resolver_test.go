package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// The editor's linter answers from the session's current resolver: it was
// given the first one and kept it, so once an Application.cfc was saved, and
// the resolver rebuilt, its cross-file findings no longer followed the disk.
func TestTheLinterFollowsARebuiltResolver(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "Child.cfc")
	source := []byte("component extends=\"pkg.Base\" {\n}\n")

	if err := os.WriteFile(child, source, 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.LintEngine = "native"
	s.LintIncludes = []string{"INVALID_EXTENDS_TARGET"}
	s.Linting = true
	s.configureSession(nil)
	s.initLinter()

	missingBase := func() bool {
		t.Helper()

		scanner, ok := s.linter.(interface {
			ScanContent(context.Context, string, []byte) ([]protocol.Diagnostic, error)
		})
		if !ok {
			t.Fatalf("linter is %T", s.linter)
		}

		diags, err := scanner.ScanContent(context.Background(), child, source)
		if err != nil {
			t.Fatal(err)
		}

		return slices.ContainsFunc(diags, func(d protocol.Diagnostic) bool {
			return strings.Contains(fmt.Sprint(d.Code), "INVALID_EXTENDS_TARGET")
		})
	}

	if !missingBase() {
		t.Fatal("the missing base was not reported")
	}

	// An Application.cfc save drops the resolver; then the base appears.
	s.invalidateSourceFile(filepath.Join(dir, "Application.cfc"))

	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "pkg", "Base.cfc"), []byte("component {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s.getResolver().InvalidatePaths()

	if missingBase() {
		t.Error("the base is still reported missing: the linter kept the old resolver")
	}
}
