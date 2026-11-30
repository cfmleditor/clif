package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestAuditRunsNamedRulesEverywhereAndIgnoresSuppressions: SetAudit runs the
// named rule on a file whose .cflintrc does not enable it, leaves the rules it
// does enable out, and with noSuppress reports a finding an @CFLintIgnore
// silenced. Without noSuppress the ignore still holds.
func TestAuditRunsNamedRulesEverywhereAndIgnoresSuppressions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(`{"inheritParent":false,"includes":[{"code":"AVOID_USING_CFDUMP_TAG"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "page.cfm")
	src := "<cfdump var=\"#x#\">\n<cfset y = a>\n<!--- @CFLintIgnore IMPLICIT_SCOPE --->\n<cfset z = b>\n"

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	lint := func(noSuppress bool) []string {
		r := NewNativeRunner(DefaultRegistry, "", "test")
		r.SetAudit([]string{"implicit_scope"}, noSuppress)

		run, err := r.Lint(context.Background(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		var got []string

		for i := range run.Issues {
			for j := range run.Issues[i].Locations {
				got = append(got, run.Issues[i].ID+":"+run.Issues[i].Locations[j].Variable)
			}
		}

		slices.Sort(got)

		return got
	}

	if got, want := lint(false), []string{"IMPLICIT_SCOPE:a", "IMPLICIT_SCOPE:x"}; !slices.Equal(got, want) {
		t.Errorf("audit: got %v, want %v", got, want)
	}

	if got, want := lint(true), []string{"IMPLICIT_SCOPE:a", "IMPLICIT_SCOPE:b", "IMPLICIT_SCOPE:x"}; !slices.Equal(got, want) {
		t.Errorf("audit, no-suppress: got %v, want %v", got, want)
	}
}
