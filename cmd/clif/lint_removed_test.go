package main

import (
	"strings"
	"testing"
)

// TestTheRemovedEnginesWarnAndStillLint: linting.engine cflint, and --engine
// hybrid, lint with clif's own rules and say once that the engine is gone; the
// default says nothing, and --compare, which has nothing to compare, is
// refused.
func TestTheRemovedEnginesWarnAndStillLint(t *testing.T) {
	const notice = "lint engine was removed"

	dir := checkProject(t, `{"workspaceName": "w", "linting": {"engine": "cflint"}}`, dumpPage)

	for _, args := range [][]string{{"check", dir}, {"lint", dir}, {"lint", "--engine", "hybrid", dir}} {
		out, code := runClif(t, dir, args...)
		if code != 1 || !strings.Contains(out, "AVOID_USING_CFDUMP_TAG") || strings.Count(out, notice) != 1 {
			t.Errorf("clif %v: exit %d, want 1, the finding and the notice once; output:\n%s", args, code, out)
		}
	}

	if out, _ := runClif(t, dir, "lint", "--engine", "native", dir); strings.Contains(out, notice) {
		t.Errorf("the native engine warned; output:\n%s", out)
	}

	if out, code := runClif(t, dir, "lint", "--compare", dir); code != exitCFLintError || !strings.Contains(out, "--compare") {
		t.Errorf("--compare: exit %d, want %d naming it; output:\n%s", code, exitCFLintError, out)
	}

	if out, code := runClif(t, dir, "lint", "--engine", "natve", dir); code != exitCFLintError {
		t.Errorf("a misspelt engine: exit %d, want %d; output:\n%s", code, exitCFLintError, out)
	}
}
