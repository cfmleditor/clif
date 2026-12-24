package lint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// A higher floor never reports more. FATAL ranks 0, which once read as no
// floor at all, so the strictest setting reported everything.
func TestASeverityFloorOnlyRemovesFindings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "X.cfc")
	if err := os.WriteFile(file, []byte("component {\n function Foo(){ var unused = 1; writeDump(1); x = 2; }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	count := func(floor string) int {
		run, err := NewNativeRunner(DefaultRegistry, floor, "test").Lint(t.Context(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		want, floored := report.MinSeverityRank(floor)
		for i := range run.Issues {
			if rank, _ := report.MinSeverityRank(run.Issues[i].Severity); floored && rank > want {
				t.Errorf("floor %s reported a %s", floor, run.Issues[i].Severity)
			}
		}

		return len(run.Issues)
	}

	if count("") == 0 {
		t.Fatal("no findings without a floor, so nothing is tested")
	}

	last := 0

	for _, floor := range []string{"FATAL", "CRITICAL", "ERROR", "WARNING", "CAUTION", "INFO", "COSMETIC", ""} {
		n := count(floor)
		if n < last {
			t.Errorf("floor %q reports %d, fewer than the stricter one's %d", floor, n, last)
		}

		last = n
	}
}
