package lint

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestQueryParamSafeVarScalesWithManyQueriesAndVars(t *testing.T) {
	const count = 200

	var b strings.Builder

	b.WriteString("<cfcomponent>\n<cffunction name=\"run\">\n")

	for i := range count {
		fmt.Fprintf(&b, "<cfset var col%d = \"id_%d\">\n", i, i)
		fmt.Fprintf(&b, "<cfquery name=\"q%d\">SELECT #col%d# FROM t WHERE a = 1</cfquery>\n", i, i)
	}

	b.WriteString("</cffunction>\n</cfcomponent>\n")

	fc := &FileContext{Path: "test.cfc", Content: []byte(b.String())}
	a := newSafeVarAnalyzer(fc)

	start := time.Now()

	src := fc.Text()

	for i := range count {
		needle := fmt.Sprintf("#col%d#", i)

		off := strings.Index(src, needle)
		if off < 0 {
			t.Fatalf("missing %s", needle)
		}

		if !a.safe(fmt.Sprintf("col%d", i), off+1) {
			t.Fatalf("expected col%d to be safe", i)
		}
	}

	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("safeVarAnalyzer took %v for %d queries and vars", elapsed, count)
	}
}
