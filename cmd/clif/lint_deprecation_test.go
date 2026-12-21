package main

import (
	"strings"
	"testing"
)

// TestTheCFLintEnginesWarnAndStillRun: linting.engine cflint, and --engine
// cflint, lint as they did and say once that the engine is going; the default
// says nothing.
func TestTheCFLintEnginesWarnAndStillRun(t *testing.T) {
	const notice = "the cflint lint engine is deprecated"

	dir, file := checkProject(t, cflintEngine, cleanPage)
	env := fakeCFLint(t, file, "FROM_CFLINT")

	for _, args := range [][]string{{"check", dir}, {"lint", dir}, {"lint", "--engine", "cflint", dir}} {
		out, _ := runClifEnv(t, dir, env, args...)
		if strings.Count(out, notice) != 1 || !strings.Contains(out, "FROM_CFLINT") {
			t.Errorf("%v: want one notice and CFLint's finding; output:\n%s", args, out)
		}
	}

	if out, _ := runClifEnv(t, dir, env, "lint", "--engine", "native", dir); strings.Contains(out, "deprecated") {
		t.Errorf("the native engine warned; output:\n%s", out)
	}
}
