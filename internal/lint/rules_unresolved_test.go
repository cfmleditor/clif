package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// TestUnresolvedRuleIsOptIn: UNRESOLVED runs only where the lint config names
// it (an includes list, or linting.rules), never by default, since resolving
// a call reads the whole workspace; and its checker is not called at all when
// the rule is off, so no index is built. Its findings go through the lint
// suppression path like any rule's.
func TestUnresolvedRuleIsOptIn(t *testing.T) {
	const page = `<cfset svc.first() />
<!--- @CFLintIgnore UNRESOLVED --->
<cfset svc.second() />
<!--- @CFLintIgnore MISSING_VAR --->
<cfset svc.third() />
`

	type result struct {
		messages []string
		severity string
		calls    int32
	}

	lint := func(t *testing.T, rc string, overrides ConfigOverrides, checker bool) result {
		t.Helper()

		dir := t.TempDir()
		if rc != "" {
			if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		file := filepath.Join(dir, "page.cfm")
		if err := os.WriteFile(file, []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}

		var res result

		runner := NewNativeRunner(DefaultRegistry, "", "test")
		runner.SetConfigOverrides(overrides)

		if checker {
			runner.SetUnresolvedChecker(func(_ string, content []byte) []UnresolvedFinding {
				atomic.AddInt32(&res.calls, 1)

				var out []UnresolvedFinding

				for i, line := range strings.Split(string(content), "\n") {
					if at := strings.Index(line, "svc."); at >= 0 && !strings.HasPrefix(line, "<!---") {
						name := line[at:strings.Index(line, "(")]
						out = append(out, UnresolvedFinding{Line: i + 1, Column: at + 5, Message: name + " (no component ref for svc)"})
					}
				}

				return out
			})
		}

		run, err := runner.Lint(context.Background(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		for i := range run.Issues {
			if iss := &run.Issues[i]; iss.ID == UnresolvedCode {
				res.messages = append(res.messages, iss.Message)
				res.severity = iss.Severity
			}
		}

		return res
	}

	want := []string{"svc.first (no component ref for svc)", "svc.third (no component ref for svc)"}

	t.Run("off by default", func(t *testing.T) {
		if r := lint(t, "", ConfigOverrides{}, true); len(r.messages) != 0 || r.calls != 0 {
			t.Errorf("got %v (checker called %d times), want nothing and no call", r.messages, r.calls)
		}
	})

	t.Run("an includes list without it", func(t *testing.T) {
		if r := lint(t, "", ConfigOverrides{Includes: []string{"MISSING_VAR"}}, true); len(r.messages) != 0 || r.calls != 0 {
			t.Errorf("got %v (checker called %d times), want nothing and no call", r.messages, r.calls)
		}
	})

	t.Run("linting.rules", func(t *testing.T) {
		r := lint(t, "", ConfigOverrides{Rules: map[string]string{"UNRESOLVED": "warning"}}, true)
		if strings.Join(r.messages, "|") != strings.Join(want, "|") || r.severity != "WARNING" {
			t.Errorf("got %v at %s, want %v at WARNING", r.messages, r.severity, want)
		}
	})

	t.Run("linting.rules severity", func(t *testing.T) {
		if r := lint(t, "", ConfigOverrides{Rules: map[string]string{"UNRESOLVED": "error"}}, true); r.severity != "ERROR" || len(r.messages) != 2 {
			t.Errorf("got %v at %s, want 2 at ERROR", r.messages, r.severity)
		}
	})

	t.Run("linting.includes", func(t *testing.T) {
		if r := lint(t, "", ConfigOverrides{Includes: []string{"UNRESOLVED"}}, true); len(r.messages) != 2 {
			t.Errorf("got %v, want %v", r.messages, want)
		}
	})

	t.Run(".cflintrc includes", func(t *testing.T) {
		if r := lint(t, `{"inheritParent": false, "includes": [{"code": "UNRESOLVED"}]}`, ConfigOverrides{}, true); len(r.messages) != 2 {
			t.Errorf("got %v, want %v", r.messages, want)
		}
	})

	t.Run("turned off", func(t *testing.T) {
		off := ConfigOverrides{Includes: []string{"UNRESOLVED"}, Rules: map[string]string{"UNRESOLVED": "off"}}
		if r := lint(t, "", off, true); len(r.messages) != 0 || r.calls != 0 {
			t.Errorf("got %v (checker called %d times), want nothing and no call", r.messages, r.calls)
		}
	})

	t.Run("no checker", func(t *testing.T) {
		if r := lint(t, "", ConfigOverrides{Rules: map[string]string{"UNRESOLVED": "on"}}, false); len(r.messages) != 0 {
			t.Errorf("got %v, want nothing without a checker", r.messages)
		}
	})
}

func TestUnresolvedPendingAndUnusedSuppression(t *testing.T) {
	const page = "<!--- @CFLintIgnore UNRESOLVED --->\n<cfset svc.first() />\n<!--- @CFLintIgnore UNRESOLVED --->\n<cfset svc.second() />\n"

	dir := t.TempDir()
	file := filepath.Join(dir, "page.cfm")

	if err := os.WriteFile(file, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes: []string{UnresolvedCode, "UNUSED_SUPPRESSION"},
	})
	runner.SetUnresolvedChecker(func(_ string, _ []byte) []UnresolvedFinding {
		return []UnresolvedFinding{
			// Settles to unresolved: line 1's suppression IS used.
			{Line: 2, Column: 1, Message: "svc.first", Pending: func() bool { return true }},
			// Settles to accepted: line 3's suppression is UNUSED.
			{Line: 4, Column: 1, Message: "svc.second", Pending: func() bool { return false }},
		}
	})

	run, err := runner.Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "UNUSED_SUPPRESSION" || run.Issues[0].Locations[0].Line != 3 {
		t.Fatalf("got issues %+v, want 1 UNUSED_SUPPRESSION at line 3", run.Issues)
	}
}
