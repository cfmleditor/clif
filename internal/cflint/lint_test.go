package cflint

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// TestSeverityFloorAppliesToEveryFormat: what is reported is what fails the
// run, so the floor removes issues before any writer sees them. The fixture is
// CFLint 1.5.17's own JSON report, kept beside the writers' tests in
// internal/lint/report.
func TestSeverityFloorAppliesToEveryFormat(t *testing.T) {
	data, err := os.ReadFile("../lint/report/testdata/cflint-1.5.17.json")
	if err != nil {
		t.Fatal(err)
	}

	var raw rawReport
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}

	rank, _ := report.MinSeverityRank("ERROR")

	run := &report.Run{}
	if err := addReport(run, &raw, rank); err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 2 {
		t.Fatalf("at ERROR and above: %d issues, want the 2 MISSING_VAR", len(run.Issues))
	}

	for i := range run.Issues {
		if run.Issues[i].ID != "MISSING_VAR" {
			t.Errorf("kept %s", run.Issues[i].ID)
		}
	}
}
