package lint

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// TestAKeyOrAnAttributeIsNoVariable: an ordered struct's keys and the
// attributes of a tag written as a statement assign nothing, also after one
// whose value is a struct and where the tag is spelled with its cf.
func TestAKeyOrAnAttributeIsNoVariable(t *testing.T) {
	src := strings.ReplaceAll(`component {
	function test() {
		var sources = [ one = 1, two = f( a = 2 ), three = [ four = 4 ] ];
		application action="update"
			cache={ query: "x" }
			datasources={ a: 1 };
		cfinvoke
			component = "x"
			argumentCollection = "#sources#";
		lock name="x" {
			written = [ 1 ];
		}
		~~~
		<cfxml variable="doc" lenient=true>
		</cfxml>
		~~~
		for ( i = 1, j = 2; i < j; i++ ) {
		}
	}
}`, "~~~", "```")

	runner := NewNativeRunner(DefaultRegistry, "", "")

	run, err := runner.LintContent(context.Background(), []report.Source{{Path: "Test.cfc", Content: []byte(src)}})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		if iss := &run.Issues[i]; iss.ID == "MISSING_VAR" || iss.ID == "IMPLICIT_SCOPE" {
			got = append(got, report.FirstLocation(&iss.Issue).Variable)
		}
	}

	slices.Sort(got)

	if want := []string{"doc", "i", "j", "written"}; !slices.Equal(got, want) {
		t.Errorf("undeclared variables %q, want %q", got, want)
	}
}
