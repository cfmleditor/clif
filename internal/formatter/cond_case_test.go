package formatter

import (
	"strings"
	"testing"
)

// CFML's operators have no letter case, so a long condition breaks at `and` as
// it does at AND.
func TestALongConditionBreaksAtOperatorsInAnyCase(t *testing.T) {
	const src = "component {\n\tfunction f() {\n\t\tif ( structKeyExists( variables, \"annotationValue\" ) AND annotations[ variables.annotation ] eq variables.annotationValue OR somethingElse ) {\n\t\t\ta();\n\t\t}\n\t}\n}\n"

	upper := format(t, src)
	if strings.Count(upper, " AND ") != 1 || !strings.Contains(upper, "\n            AND ") || !strings.Contains(upper, "\n            OR ") {
		t.Fatalf("the condition was not broken:\n%s", upper)
	}

	lower := strings.NewReplacer(" AND ", " and ", " OR ", " Or ")
	if got, want := format(t, lower.Replace(src)), lower.Replace(upper); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
