package lint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestExperimentalRulesRunOnlyWhenNamedInLintingRules: CFLint never reports a
// rule in its Experimental group (NEVER_USE_QUERY_IN_CFM,
// FILE_SHOULD_START_WITH_LOWERCASE), whatever its .cflintrc lists, so a
// project linted by CFLint in CI never sees them. clif ran them whenever an
// includes list named them: 487 findings on one project that its CI never
// reported. Now only .clif.json's linting.rules turns one on.
func TestExperimentalRulesRunOnlyWhenNamedInLintingRules(t *testing.T) {
	const rules = `{"code": "NEVER_USE_QUERY_IN_CFM"}, {"code": "FILE_SHOULD_START_WITH_LOWERCASE"}`

	lint := func(t *testing.T, rc string, overrides ConfigOverrides) int {
		t.Helper()

		dir := t.TempDir()
		if rc != "" {
			if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		file := filepath.Join(dir, "Page.cfm")
		if err := os.WriteFile(file, []byte(`<cfquery name="q" datasource="d">SELECT 1</cfquery>`), 0o600); err != nil {
			t.Fatal(err)
		}

		runner := NewNativeRunner(DefaultRegistry, "", "test")
		runner.SetConfigOverrides(overrides)

		run, err := runner.Lint(context.Background(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		n := 0

		for i := range run.Issues {
			if id := run.Issues[i].ID; id == "NEVER_USE_QUERY_IN_CFM" || id == "FILE_SHOULD_START_WITH_LOWERCASE" {
				n++
			}
		}

		return n
	}

	if n := lint(t, `{"inheritParent": false, "includes": [`+rules+`]}`, ConfigOverrides{}); n != 0 {
		t.Errorf(".cflintrc includes: got %d experimental findings, want 0", n)
	}

	if n := lint(t, "", ConfigOverrides{Includes: []string{"NEVER_USE_QUERY_IN_CFM", "FILE_SHOULD_START_WITH_LOWERCASE"}}); n != 0 {
		t.Errorf("linting.includes: got %d experimental findings, want 0", n)
	}

	on := ConfigOverrides{Rules: map[string]string{"NEVER_USE_QUERY_IN_CFM": "on", "FILE_SHOULD_START_WITH_LOWERCASE": "warning"}}
	if n := lint(t, `{"inheritParent": false, "includes": [`+rules+`]}`, on); n != 2 {
		t.Errorf("linting.rules: got %d experimental findings, want 2", n)
	}

	off := ConfigOverrides{
		Includes: []string{"NEVER_USE_QUERY_IN_CFM"},
		Rules:    map[string]string{"NEVER_USE_QUERY_IN_CFM": "off"},
	}
	if n := lint(t, "", off); n != 0 {
		t.Errorf("linting.rules off: got %d experimental findings, want 0", n)
	}
}
