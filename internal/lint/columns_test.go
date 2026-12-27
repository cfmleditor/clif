package lint

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// A column counts UTF-16 units, as an editor, CFLint and SARIF do: in bytes it
// was past the place on a line with a dash or an accented letter before it.
func TestColumnsCountUTF16Units(t *testing.T) {
	const before = `<cfset a = "é — 😀">`

	const line = before + `<cfdump var="#a#">`

	runner := NewNativeRunner(DefaultRegistry, "", "test")

	run, err := runner.LintContent(t.Context(), []report.Source{{Path: "a.cfm", Content: []byte("\n" + line + "\n")}})
	if err != nil {
		t.Fatal(err)
	}

	// The emoji is two units and one rune.
	want := len([]rune(before)) + 2
	found := false

	for i := range run.Issues {
		if run.Issues[i].ID != "AVOID_USING_CFDUMP_TAG" {
			continue
		}

		found = true

		if got := run.Issues[i].Locations[0].Column; got != want {
			t.Errorf("column = %d, want %d", got, want)
		}
	}

	if !found {
		t.Fatalf("no cfdump finding in %+v", run.Issues)
	}

	var b strings.Builder
	if err := report.WriteSARIF(&b, run, ""); err != nil {
		t.Fatal(err)
	}

	var log struct {
		Runs []struct {
			ColumnKind string `json:"columnKind"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(b.String()), &log); err != nil {
		t.Fatal(err)
	}

	if log.Runs[0].ColumnKind != "utf16CodeUnits" {
		t.Errorf("columnKind = %q", log.Runs[0].ColumnKind)
	}
}
